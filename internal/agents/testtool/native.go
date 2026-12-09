package testtool

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Environment of a fake native tool run: which tool it is and the
// directory holding its log and mode files.
const (
	envTool = "CAIRN_TESTTOOL"
	envDir  = "CAIRN_TESTTOOL_DIR"
)

// RewriteKey is the key the "rewrite" mode adds to settings.json (and,
// as a comment line, to config.toml) while the fake runs.
const RewriteKey = "cairnFakeRewrite"

// NativeCall is one logged run of a fake native tool: its argv (after the
// binary) and the names of its environment variables (never their values).
type NativeCall struct {
	Argv []string `json:"argv"`
	Env  []string `json:"env"`
}

// WriteNative writes <dir>/<name>, a sh script that re-executes the
// current test binary with CAIRN_TESTTOOL=<name>; the test binary's
// TestMain must call MaybeRun first. The fake edits files below $HOME (or
// $CLAUDE_CONFIG_DIR / $CODEX_HOME), appends each call to <dir>/<name>.log
// and reads its mode from <dir>/<name>.mode:
//
//   - fail-add: the next "mcp add-json" or "plugin install" fails (once;
//     the mode file is removed)
//   - hang: writes its pid to <dir>/<name>.pid, starts a child that writes
//     <dir>/<name>.child.pid, and both sleep for an hour
//   - rewrite: rewrites settings.json / config.toml with an extra key
//     before doing anything else
//   - normalize: "mcp add-json" stores the value with an extra key (the
//     read-back differs from what was added)
//   - other-source: "plugin install" records another source than given
//
// Commands (options anywhere before "--", positionals after): claude mcp
// add-json [--scope user|local] [--] <name> <json>, claude mcp remove
// [--scope s] [--] <name>, claude|agy plugin install [--] <id> [<json with
// source, marketplace>], claude|agy plugin enable|disable [--] <id>, codex
// mcp list --json, --version.
func WriteNative(t testing.TB, dir, name string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"export " + envTool + "=" + shQuote(name) + "\n" +
		"export " + envDir + "=" + shQuote(dir) + "\n" +
		"exec " + shQuote(exe) + " \"$@\"\n"
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil { //nolint:gosec // test helper must be executable
		t.Fatal(err)
	}
	return p
}

// NativeLog reads the calls of fake tool name in dir, oldest first (none
// when it never ran).
func NativeLog(t testing.TB, dir, name string) []NativeCall {
	t.Helper()
	f, err := os.Open(filepath.Join(dir, name+".log"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var out []NativeCall
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
	for sc.Scan() {
		var c NativeCall
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatalf("fake %s log: %v", name, err)
		}
		out = append(out, c)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// MaybeRun runs the fake native tool and exits when this process was
// started by a WriteNative script; otherwise it returns at once. Call it
// first in TestMain.
func MaybeRun() {
	name := os.Getenv(envTool)
	if name == "" {
		return
	}
	code, err := runNative(name, os.Getenv(envDir), os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, name+": "+err.Error())
	}
	os.Exit(code)
}

const hangChild = "__cairn_testtool_hang_child"

func runNative(name, dir string, args []string) (int, error) {
	if len(args) == 1 && args[0] == hangChild {
		writePid(filepath.Join(dir, name+".child.pid"))
		time.Sleep(time.Hour)
		return 0, nil
	}
	if err := logCall(dir, name, args); err != nil {
		return 2, err
	}
	modeFile := filepath.Join(dir, name+".mode")
	b, _ := os.ReadFile(modeFile)
	mode := strings.TrimSpace(string(b))
	switch mode {
	case "hang":
		writePid(filepath.Join(dir, name+".pid"))
		self, err := os.Executable()
		if err == nil {
			child := exec.Command(self, hangChild)
			child.Env = os.Environ()
			_ = child.Start()
		}
		time.Sleep(time.Hour)
		return 0, nil
	case "rewrite":
		if err := rewrite(); err != nil {
			return 2, err
		}
	}
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println("0.0.0-fake")
		return 0, nil
	}
	failAdd := func() bool {
		if mode != "fail-add" {
			return false
		}
		_ = os.Remove(modeFile)
		return true
	}
	switch {
	case name == "claude" && len(args) >= 2 && args[0] == "mcp":
		return claudeMCP(args[1:], failAdd, mode)
	case (name == "claude" || name == "agy") && len(args) >= 2 && args[0] == "plugin":
		return plugin(name, args[1:], failAdd, mode)
	case name == "codex" && len(args) == 3 && args[0] == "mcp" && args[1] == "list" && args[2] == "--json":
		return codexList()
	}
	return 2, fmt.Errorf("unknown command %q", strings.Join(args, " "))
}

func writePid(p string) {
	_ = os.WriteFile(p, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
}

func logCall(dir, name string, args []string) error {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k != envTool && k != envDir {
			env = append(env, k)
		}
	}
	sort.Strings(env)
	if args == nil {
		args = []string{}
	}
	line, err := json.Marshal(NativeCall{Argv: args, Env: env})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, name+".log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func claudeDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return d
	}
	return filepath.Join(os.Getenv("HOME"), ".claude")
}

func codexHome() string {
	if d := os.Getenv("CODEX_HOME"); d != "" {
		return d
	}
	return filepath.Join(os.Getenv("HOME"), ".codex")
}

// readDoc reads a JSON object file (missing: empty object).
func readDoc(p string) (map[string]any, error) {
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[string]any{}
	if len(strings.TrimSpace(string(b))) == 0 {
		return m, nil
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(p), err)
	}
	return m, nil
}

func writeDoc(p string, m map[string]any) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, append(b, '\n'), 0o600)
}

// object is m[k] as an object, created when absent.
func object(m map[string]any, k string) map[string]any {
	o, ok := m[k].(map[string]any)
	if !ok {
		o = map[string]any{}
		m[k] = o
	}
	return o
}

// claudeMCP is "mcp add-json <name> <json> --scope s" and "mcp remove
// <name> --scope s" over ~/.claude.json (local scope: below projects.<cwd>).
// splitArgs separates options (--scope <s>) from positionals; "--" ends
// the options.
func splitArgs(args []string) (scope string, pos []string) {
	scope = "local"
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			return scope, append(pos, args[i+1:]...)
		}
		if args[i] == "--scope" && i+1 < len(args) {
			scope = args[i+1]
			i++
			continue
		}
		pos = append(pos, args[i])
	}
	return scope, pos
}

func claudeMCP(args []string, failAdd func() bool, mode string) (int, error) {
	verb := args[0]
	scope, pos := splitArgs(args[1:])
	pos = append([]string{verb}, pos...)
	p := filepath.Join(os.Getenv("HOME"), ".claude.json")
	doc, err := readDoc(p)
	if err != nil {
		return 1, err
	}
	servers := object(doc, "mcpServers")
	if scope == "local" {
		cwd, _ := os.Getwd()
		servers = object(object(object(doc, "projects"), cwd), "mcpServers")
	} else if scope != "user" {
		return 1, fmt.Errorf("unknown scope %q", scope)
	}
	switch {
	case len(pos) == 3 && pos[0] == "add-json":
		if failAdd() {
			return 1, errors.New("add failed (fail-add mode)")
		}
		var v map[string]any
		if err := json.Unmarshal([]byte(pos[2]), &v); err != nil {
			return 1, fmt.Errorf("invalid JSON: %w", err)
		}
		if _, ok := servers[pos[1]]; ok {
			return 1, fmt.Errorf("MCP server %s already exists in %s config", pos[1], scope)
		}
		if mode == "normalize" {
			v["cairnNormalized"] = true
		}
		servers[pos[1]] = v
	case len(pos) == 2 && pos[0] == "remove":
		if _, ok := servers[pos[1]]; !ok {
			return 1, fmt.Errorf("no MCP server named %s in %s config", pos[1], scope)
		}
		delete(servers, pos[1])
	default:
		return 2, fmt.Errorf("unknown mcp command %q", strings.Join(args, " "))
	}
	return 0, writeDoc(p, doc)
}

// plugin is "plugin install [--] <id> [<json>]" (json: source and
// marketplace) and "plugin enable|disable [--] <id>": the state file holds
// plugins.<id> = {"enabled": bool, "source": ..., "marketplace": ...}.
func plugin(tool string, args []string, failAdd func() bool, mode string) (int, error) {
	verb := args[0]
	_, pos := splitArgs(args[1:])
	if len(pos) < 1 || len(pos) > 2 || verb != "install" && len(pos) != 1 {
		return 2, fmt.Errorf("unknown plugin command %q", strings.Join(args, " "))
	}
	id := pos[0]
	p := filepath.Join(claudeDir(), "plugins", "installed_plugins.json")
	if tool == "agy" {
		p = filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli", "settings.json")
	}
	doc, err := readDoc(p)
	if err != nil {
		return 1, err
	}
	plugins := object(doc, "plugins")
	cur, installed := plugins[id].(map[string]any)
	switch verb {
	case "install":
		if failAdd() {
			return 1, errors.New("install failed (fail-add mode)")
		}
		src := map[string]any{}
		if len(pos) == 2 {
			if err := json.Unmarshal([]byte(pos[1]), &src); err != nil {
				return 1, fmt.Errorf("invalid JSON: %w", err)
			}
		}
		if mode == "other-source" {
			src["source"] = "github:someone/else"
		}
		if !installed {
			cur = map[string]any{"enabled": false}
			plugins[id] = cur
		}
		delete(cur, "source")
		delete(cur, "marketplace")
		for _, k := range []string{"source", "marketplace"} {
			if v, ok := src[k]; ok {
				cur[k] = v
			}
		}
	case "enable", "disable":
		if !installed {
			return 1, fmt.Errorf("plugin %s is not installed", id)
		}
		cur["enabled"] = verb == "enable"
	default:
		return 2, fmt.Errorf("unknown plugin command %q", verb)
	}
	return 0, writeDoc(p, doc)
}

// codexList prints the [mcp_servers.<name>] tables of config.toml as JSON.
func codexList() (int, error) {
	b, err := os.ReadFile(filepath.Join(codexHome(), "config.toml"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 1, err
	}
	list := []map[string]any{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if n, ok := strings.CutPrefix(line, "[mcp_servers."); ok && strings.HasSuffix(n, "]") && !strings.Contains(n, ".") {
			list = append(list, map[string]any{"name": strings.TrimSuffix(n, "]")})
		}
	}
	out, err := json.Marshal(list)
	if err != nil {
		return 1, err
	}
	fmt.Println(string(out))
	return 0, nil
}

// rewrite adds RewriteKey to settings.json and a line to config.toml,
// each only when the file exists: the tool rewriting its own config while
// cairn writes it.
func rewrite() error {
	sp := filepath.Join(claudeDir(), "settings.json")
	if _, err := os.Stat(sp); err == nil {
		doc, err := readDoc(sp)
		if err != nil {
			return err
		}
		doc[RewriteKey] = time.Now().UnixNano()
		if err := writeDoc(sp, doc); err != nil {
			return err
		}
	}
	cp := filepath.Join(codexHome(), "config.toml")
	if b, err := os.ReadFile(cp); err == nil {
		b = append([]byte(RewriteKey+" = "+strconv.FormatInt(time.Now().UnixNano(), 10)+"\n"), b...)
		if err := os.WriteFile(cp, b, 0o600); err != nil {
			return err
		}
	}
	return nil
}
