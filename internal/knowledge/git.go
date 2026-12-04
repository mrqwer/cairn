package knowledge

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mrqwer/cairn/internal/execx"
)

// Git runs read-only git commands: no pager, no prompts, no optional locks
// (so a status never rewrites the index), no fsmonitor hook, a minimal
// environment and a bounded runtime. Callers pass only read commands.
type Git struct {
	// Timeout per call; 0 means 10 s.
	Timeout time.Duration
	// hook observes every call's args and may fail it (tests only).
	hook func(args []string) error
}

// envKeep lists the inherited variables a read-only git needs. Every other
// GIT_* variable (GIT_DIR, GIT_INDEX_FILE, GIT_PAGER, ...) is dropped.
func keepEnv(kv string) bool {
	k, _, _ := strings.Cut(kv, "=")
	switch k {
	case "PATH", "HOME", "LANG", "TMPDIR", "USER", "LOGNAME",
		"GIT_CONFIG_GLOBAL", "GIT_CONFIG_NOSYSTEM":
		return true
	}
	return strings.HasPrefix(k, "XDG_") || strings.HasPrefix(k, "LC_")
}

func (g Git) env() []string {
	var env []string
	for _, kv := range os.Environ() {
		if keepEnv(kv) {
			env = append(env, kv)
		}
	}
	return append(env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat", "GIT_ASKPASS=true")
}

// ErrNotRepo is wrapped by Run errors when git reports that dir is not inside
// a repository. Every other git failure is a real error.
var ErrNotRepo = errors.New("not a git repository")

// cleanMsg makes git's stderr one short printable line, cut on a rune boundary.
func cleanMsg(b []byte) string {
	s := strings.ToValidUTF8(string(b), "?")
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	const max = 300
	if len(s) > max {
		s = s[:max]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	return s
}

// Run runs `git --no-pager -C dir args...` and returns its stdout. Stderr is
// kept apart (a warning never corrupts the output) and only appears, cleaned
// and truncated, in the error. The error text may embed a directory name, so
// callers print it through ui.SafeLine.
//
// Any future diff call must also pass --no-ext-diff --no-textconv: repo
// config can name external programs for both.
func (g Git) Run(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, error) {
	if g.hook != nil {
		if err := g.hook(args); err != nil {
			return nil, err
		}
	}
	to := g.Timeout
	if to <= 0 {
		to = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, to)
	defer cancel()
	var stdout, stderr bytes.Buffer
	r := execx.OSRunner{Env: g.env(), Stdout: &stdout, Stderr: &stderr}
	if stdin != nil {
		r.Stdin = bytes.NewReader(stdin)
	}
	full := append([]string{"--no-pager", "-c", "core.fsmonitor=false", "-C", dir}, args...)
	if _, err := r.Run(ctx, "git", full...); err != nil {
		msg := cleanMsg(stderr.Bytes())
		if strings.Contains(msg, "not a git repository") {
			err = fmt.Errorf("%w: %w", ErrNotRepo, err)
		}
		if msg == "" {
			return nil, fmt.Errorf("git %s: %w", args[0], err)
		}
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, msg)
	}
	return stdout.Bytes(), nil
}
