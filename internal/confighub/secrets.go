package confighub

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// CheckLiteralSecrets refuses a literal that holds a credential:
//   - in env and headers: the key names a secret (index.SecretName, or
//     Authorization) or index.Redact would mask the value;
//   - in a reference: a prefix or a secret_cmd argument that index.Redact
//     would mask ("Bearer " alone is fine);
//   - in mcp args, command and hook argv: index.Redact would mask the value;
//   - in an mcp url: userinfo, or a query parameter named like a secret.
//
// A problem names the item, the place and the key, never the value.
func CheckLiteralSecrets(it Item) []Problem {
	var ps []Problem
	add := func(format string, a ...any) {
		ps = append(ps, Problem{File: it.File, Line: it.Line, Msg: ui.SafeLine(fmt.Sprintf(format, a...))})
	}
	for _, field := range []struct {
		name string
		m    map[string]Value
	}{{"env", it.Env}, {"headers", it.Headers}} {
		keys := make([]string, 0, len(field.m))
		for k := range field.m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := field.m[k]
			switch {
			case v.IsRef():
				if v.Prefix != "" && index.Redact(v.Prefix) != v.Prefix {
					add("%s %s %s prefix holds a literal secret; keep only the scheme (such as \"Bearer \") in prefix", it.Ref, field.name, k)
				}
				for _, a := range v.SecretCmd {
					if index.Redact(a) != a {
						add("%s %s %s secret_cmd holds a literal secret; keep credentials out of the command line", it.Ref, field.name, k)
						break
					}
				}
			case v.Literal != "" && literalIsSecret(k, v.Literal):
				add("%s %s %s holds a literal secret; use { env = %q } and export it", it.Ref, field.name, k, envName(k))
			}
		}
	}
	if it.Command != "" && index.Redact(it.Command) != it.Command {
		add("%s command holds a literal secret; pass it through env = { NAME = { env = \"NAME\" } }", it.Ref)
	}
	for _, list := range []struct {
		name string
		v    []string
	}{{"args", it.Args}, {"command", it.Argv}} {
		for i, a := range list.v {
			if index.Redact(a) != a {
				add("%s %s[%d] holds a literal secret; pass it through env = { NAME = { env = \"NAME\" } }", it.Ref, list.name, i)
			}
		}
	}
	if it.URL != "" {
		for _, msg := range urlSecrets(it.URL) {
			add("%s url %s", it.Ref, msg)
		}
	}
	return ps
}

// urlSecrets lists what in raw looks like a credential (names only).
func urlSecrets(raw string) []string {
	u, err := url.Parse(raw)
	if err != nil {
		if index.Redact(raw) != raw {
			return []string{"holds a literal secret"}
		}
		return nil
	}
	var out []string
	if u.User != nil {
		out = append(out, "has credentials in its userinfo; use headers with a reference")
	}
	q := u.Query()
	names := make([]string, 0, len(q))
	for k := range q {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		for _, v := range q[k] {
			if v != "" && (index.SecretName(k) && !countLike(k, v) || index.Redact(v) != v) {
				out = append(out, fmt.Sprintf("query parameter %s holds a literal secret; use headers with a reference", k))
				break
			}
		}
	}
	if len(out) == 0 && index.Redact(raw) != raw {
		out = append(out, "holds a literal secret")
	}
	return out
}

func literalIsSecret(key, val string) bool {
	if (index.SecretName(key) || strings.EqualFold(key, "Authorization")) && !countLike(key, val) {
		return true
	}
	return index.Redact(val) != val
}

// countLike reports whether val is a plain number under a key that counts
// something (max_tokens, retry_limit, cache_size): such a value is not a
// credential although the key contains a secret word. A number under any
// other key (API_KEY, PASSWORD) still is.
func countLike(key, val string) bool {
	if val == "" {
		return false
	}
	for _, r := range val {
		if r < '0' || r > '9' {
			return false
		}
	}
	k := strings.ToLower(key)
	if k == "max_tokens" {
		return true
	}
	for _, suf := range []string{"_tokens", "_limit", "_count", "_max", "_size", "_ttl", "_timeout"} {
		if strings.HasSuffix(k, suf) {
			return true
		}
	}
	return false
}

// envName turns a key into an environment variable name for the fix hint.
func envName(key string) string {
	b := []byte(strings.ToUpper(key))
	for i, c := range b {
		if (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' {
			b[i] = '_'
		}
	}
	if len(b) > 0 && b[0] >= '0' && b[0] <= '9' {
		return "_" + string(b)
	}
	return string(b)
}

// Limits of a secret command: its time (process group killed after it)
// and the output kept.
var secretTimeout = 10 * time.Second

const maxSecretOutput = 64 << 10

// environ is the environment a secret command and the exec'd server
// inherit (a seam for tests).
var environ = os.Environ

// ResolveRefs resolves env or header values at launch: a literal is
// itself, { env = NAME } the variable through e.Getenv (unset or empty is
// an error naming the variable), { secret_cmd = [argv] } the command's
// stdout with one trailing newline trimmed (argv, no shell, 10 s, process
// group killed on timeout, stderr discarded). A prefix is prepended to a
// reference's value. Errors name the key, the variable or the command's
// exit, never a value or the command's output.
func ResolveRefs(ctx context.Context, e Env, vals map[string]Value) (map[string]string, error) {
	out := make(map[string]string, len(vals))
	for _, k := range sortedKeys(vals) {
		v := vals[k]
		switch {
		case v.Env != "":
			s := ""
			if e.Getenv != nil {
				s = e.Getenv(v.Env)
			}
			if s == "" {
				return nil, fmt.Errorf("%s: environment variable %s is not set; export it", ui.SafeLine(k), ui.SafeLine(v.Env))
			}
			out[k] = v.Prefix + s
		case len(v.SecretCmd) > 0:
			s, err := runSecretCmd(ctx, e, v.SecretCmd)
			if err != nil {
				return nil, fmt.Errorf("%s: secret_cmd %s: %w", ui.SafeLine(k), ui.SafeLine(filepath.Base(v.SecretCmd[0])), err)
			}
			out[k] = v.Prefix + s
		default:
			out[k] = v.Literal
		}
	}
	return out, nil
}

// lookPath finds a command the way the hub's Env does, else in PATH.
func lookPath(e Env, name string) (string, error) {
	if strings.Contains(name, "/") {
		return name, nil
	}
	if e.LookPath != nil {
		return e.LookPath(name)
	}
	return exec.LookPath(name)
}

// runSecretCmd runs argv directly in its own process group and returns
// its stdout without one trailing newline. Its errors never hold output.
func runSecretCmd(ctx context.Context, e Env, argv []string) (string, error) {
	bin, err := lookPath(e, argv[0])
	if err != nil {
		return "", errors.New("command not found")
	}
	cctx, cancel := context.WithTimeout(ctx, secretTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, argv[1:]...)
	cmd.Env = environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 500 * time.Millisecond
	var stdout limitBuf
	stdout.max = maxSecretOutput
	cmd.Stdout = &stdout
	err = cmd.Run()
	switch {
	case cctx.Err() != nil && ctx.Err() == nil:
		return "", fmt.Errorf("timed out after %s", secretTimeout)
	case ctx.Err() != nil:
		return "", ctx.Err()
	case err != nil:
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return "", fmt.Errorf("failed with exit status %d", ee.ExitCode())
		}
		return "", errors.New("could not run")
	case stdout.over:
		return "", errors.New("printed more than 64 KiB")
	}
	s := stdout.String()
	if t, ok := strings.CutSuffix(s, "\r\n"); ok {
		s = t
	} else {
		s = strings.TrimSuffix(s, "\n")
	}
	if s == "" {
		return "", errors.New("printed nothing")
	}
	return s, nil
}

// limitBuf keeps at most max bytes and remembers that more came.
type limitBuf struct {
	strings.Builder
	max  int
	over bool
}

func (b *limitBuf) Write(p []byte) (int, error) {
	if room := b.max - b.Len(); room < len(p) {
		b.over = true
		if room > 0 {
			b.Builder.Write(p[:room])
		}
		return len(p), nil
	}
	return b.Builder.Write(p)
}

// CheckSettingSecrets is the literal-secret check of a setting's value,
// at every depth: a string (or number) whose key names a secret inside an
// env or headers table (the places a tool takes credentials, like a
// Claude settings env), and any string index.Redact would mask, anywhere.
// A setting cannot hold a reference, so the fix is to keep the value out
// of the hub. Problems name the item and the key path, never the value.
func CheckSettingSecrets(it Item) []Problem {
	var ps []Problem
	var walk func(path string, v any, inCreds bool, key string)
	walk = func(path string, v any, inCreds bool, key string) {
		bad := false
		switch x := v.(type) {
		case map[string]any:
			for _, k := range sortedKeys(x) {
				lk := strings.ToLower(k)
				walk(path+"."+k, x[k], inCreds || lk == "env" || lk == "headers", k)
			}
			return
		case []any:
			for i, el := range x {
				walk(fmt.Sprintf("%s[%d]", path, i), el, inCreds, key)
			}
			return
		case string:
			bad = index.Redact(x) != x || inCreds && x != "" && literalIsSecret(key, x)
		case int64, float64, int:
			bad = inCreds && literalIsSecret(key, fmt.Sprint(x))
		}
		if bad {
			ps = append(ps, Problem{File: it.File, Line: it.Line, Msg: ui.SafeLine(fmt.Sprintf(
				"%s: %s holds a literal secret; a setting cannot reference one, so keep it out of the hub (export it in your shell, or use the tool's credential helper)",
				it.Ref, path))})
		}
	}
	id := strings.ToLower(it.Ref.ID)
	walk(it.Ref.ID, it.Setting, id == "env" || id == "headers", it.Ref.ID)
	return ps
}
