//go:build e2e

package e2e

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/internal/agents/testtool"
)

// Confighub e2e: the real binary in a temp HOME/XDG with a PATH holding only
// the fake claude and codex (testtool) and sh, never tmux and never the real
// tools or their state.

// hubToken is planted where cairn reads it (the environment of every run,
// a literal secret in the Codex file); no output byte may carry it. Built by
// concatenation so no whole token literal sits in the source.
var hubToken = "ghp_" + "Qq7Lm2Zx9Vb4Nc8Kd1Hf6Js3Pt5Wy0Ru" + "Ae"

type cenv struct {
	t     *testing.T
	home  string
	bin   string
	cfg   string // XDG_CONFIG_HOME
	hub   string // <Config>/cairn/hub
	state string // XDG_STATE_HOME
	out   []string
}

func newCEnv(t *testing.T) *cenv {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := &cenv{t: t, home: home, bin: filepath.Join(home, "bin"), cfg: filepath.Join(home, "config"), state: filepath.Join(home, "state")}
	c.hub = filepath.Join(c.cfg, "cairn", "hub")
	for _, d := range []string{c.bin, filepath.Join(home, "run"), filepath.Join(home, ".claude"), filepath.Join(home, ".codex")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	p, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not installed")
	}
	if err := os.Symlink(p, filepath.Join(c.bin, "sh")); err != nil {
		t.Fatal(err)
	}
	testtool.WriteNative(t, c.bin, "claude")
	testtool.WriteNative(t, c.bin, "codex")
	t.Cleanup(func() {
		for _, o := range c.out {
			if strings.Contains(o, hubToken) || strings.Contains(o, hubToken[4:]) {
				t.Errorf("planted token reached the output:\n%s", o)
			}
		}
	})
	return c
}

func (c *cenv) environ() []string {
	return []string{
		"PATH=" + c.bin,
		"HOME=" + c.home,
		"XDG_CONFIG_HOME=" + c.cfg,
		"XDG_STATE_HOME=" + c.state,
		"XDG_DATA_HOME=" + filepath.Join(c.home, "data"),
		"XDG_CACHE_HOME=" + filepath.Join(c.home, "cache"),
		"XDG_RUNTIME_DIR=" + filepath.Join(c.home, "run"),
		"SRV_TOKEN=" + hubToken,
		"TERM=xterm",
	}
}

// syncBuf is a bytes.Buffer safe for one writer and a polling reader.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// run starts cairn with stdin from /dev/null (or the given file), records
// every output byte and returns the output and exit code.
func (c *cenv) run(stdin *os.File, args ...string) (string, int) {
	c.t.Helper()
	cmd := exec.Command(binPath, args...)
	cmd.Env = c.environ()
	cmd.Dir = c.home
	cmd.Stdin = stdin
	var buf syncBuf
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Start(); err != nil {
		c.t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(120 * time.Second):
		_ = cmd.Process.Kill()
		c.t.Fatalf("cairn %v timed out\n%s", args, buf.String())
	}
	out := buf.String()
	c.out = append(c.out, out)
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		c.t.Fatal(err)
	}
	return out, code
}

// cairn runs the binary and fails unless it exits with want.
func (c *cenv) cairnCode(want int, args ...string) string {
	c.t.Helper()
	out, code := c.run(nil, args...)
	if code != want {
		c.t.Fatalf("cairn %v: exit %d, want %d\n%s", args, code, want, out)
	}
	return out
}

func (c *cenv) cairn(args ...string) string { c.t.Helper(); return c.cairnCode(0, args...) }

func (c *cenv) write(p, body string) {
	c.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		c.t.Fatal(err)
	}
}

func (c *cenv) read(p string) string {
	c.t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		c.t.Fatal(err)
	}
	return string(b)
}

// enableClaudeUserMCP writes <Config>/cairn/hub/targets/claude.toml: the
// built-in descriptor with the (unverified) native user-MCP target enabled,
// the way a user enables a target after checking it on their install.
func (c *cenv) enableClaudeUserMCP() {
	c.t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "confighub", "targets", "claude.toml"))
	if err != nil {
		c.t.Fatal(err)
	}
	blocks := strings.Split(string(data), "[[targets]]")
	n := 0
	for i := 1; i < len(blocks); i++ {
		if strings.Contains(blocks[i], "kind = \"mcp\"\nscope = \"user\"") {
			blocks[i] = strings.Replace(blocks[i], "enabled = false", "enabled = true", 1)
			n++
		}
	}
	if n != 1 {
		c.t.Fatalf("claude user mcp target found %d times", n)
	}
	c.write(filepath.Join(c.hub, "targets", "claude.toml"), strings.Join(blocks, "[[targets]]"))
}

type statusJSON struct {
	Items []struct {
		ID         string `json:"id"`
		Renderings []struct {
			Tool  string `json:"tool"`
			State string `json:"state"`
			Path  string `json:"path"`
		} `json:"renderings"`
	} `json:"items"`
}

// states maps "item@tool" to its state.
func (c *cenv) states() map[string]string {
	c.t.Helper()
	out, code := c.run(nil, "config", "status", "--json")
	if code != 0 {
		c.t.Fatalf("status: exit %d\n%s", code, out)
	}
	var st statusJSON
	if err := json.Unmarshal([]byte(out), &st); err != nil {
		c.t.Fatalf("status json: %v\n%s", err, out)
	}
	m := map[string]string{}
	for _, it := range st.Items {
		for _, r := range it.Renderings {
			m[it.ID+"@"+r.Tool] = r.State
		}
	}
	return m
}

func (c *cenv) wantStates(want map[string]string) {
	c.t.Helper()
	got := c.states()
	for k, v := range want {
		if got[k] != v {
			c.t.Fatalf("state %s = %q, want %q (all: %v)", k, got[k], v, got)
		}
	}
}

// runOnPTY runs cairn with a pseudo-terminal as standard input and answers
// every "[y/N]" question with "y". Skipped when no pty can be opened.
func (c *cenv) runOnPTY(args ...string) (string, int, int) {
	c.t.Helper()
	ptmx, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		c.t.Skipf("no pseudo-terminal: %v", err)
	}
	defer func() { _ = ptmx.Close() }()
	if err := unix.IoctlSetPointerInt(int(ptmx.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		c.t.Skipf("pty unlock: %v", err)
	}
	n, err := unix.IoctlGetInt(int(ptmx.Fd()), unix.TIOCGPTN)
	if err != nil {
		c.t.Skipf("pty number: %v", err)
	}
	pts, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		c.t.Skipf("pty slave: %v", err)
	}
	go func() { _, _ = bytes.NewBuffer(nil).ReadFrom(ptmx) }() // drain the echo

	cmd := exec.Command(binPath, args...)
	cmd.Env = c.environ()
	cmd.Dir = c.home
	cmd.Stdin = pts
	var buf syncBuf
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Start(); err != nil {
		_ = pts.Close()
		c.t.Fatal(err)
	}
	_ = pts.Close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	answered := 0
	deadline := time.After(120 * time.Second)
	var werr error
loop:
	for {
		select {
		case werr = <-done:
			break loop
		case <-deadline:
			_ = cmd.Process.Kill()
			c.t.Fatalf("cairn %v timed out\n%s", args, buf.String())
		case <-time.After(20 * time.Millisecond):
			if q := strings.Count(buf.String(), "[y/N]"); q > answered {
				if _, err := ptmx.Write([]byte("y\n")); err != nil {
					c.t.Fatal(err)
				}
				answered++
			}
		}
	}
	out := buf.String()
	c.out = append(c.out, out)
	code := 0
	var ee *exec.ExitError
	if errors.As(werr, &ee) {
		code = ee.ExitCode()
	} else if werr != nil {
		c.t.Fatal(werr)
	}
	return out, code, answered
}

const reviewSkill = "---\nname: review\ndescription: Review a change\n---\nRead the diff first.\n"

func TestConfighubFlow(t *testing.T) {
	c := newCEnv(t)
	claudeMD := filepath.Join(c.home, ".claude", "CLAUDE.md")
	codexTOML := filepath.Join(c.home, ".codex", "config.toml")
	claudeJSON := filepath.Join(c.home, ".claude.json")

	// A fake existing setup: a hand-written CLAUDE.md, a skill, a Codex MCP
	// server and, beside it, one with a literal token that is never adopted.
	c.write(claudeMD, "# My notes\nKeep it short.\n")
	c.write(filepath.Join(c.home, ".claude", "skills", "review", "SKILL.md"), reviewSkill)
	c.write(codexTOML, "model = \"o3\"\n\n[mcp_servers.x]\nurl = \"https://mcp.example.com/mcp\"\n\n"+
		"[mcp_servers.leak]\ncommand = \"leak-mcp\"\nenv = { GITHUB_TOKEN = \""+hubToken+"\" }\n")
	toolBytes := func() map[string]string {
		return map[string]string{claudeMD: c.read(claudeMD), codexTOML: c.read(codexTOML)}
	}
	orig := toolBytes()

	c.cairn("config", "init")
	if st, err := os.Stat(c.hub); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("hub dir: %v %v", st, err)
	}
	c.enableClaudeUserMCP()

	// Adopt: the scan lists, the accept copies into the hub; no tool file changes.
	list := c.cairn("config", "adopt", "--tool", "claude", "--tool", "codex")
	for _, s := range []string{"claude:context.claude-user", "claude:skill.review", "codex:mcp.x", "codex:mcp.leak"} {
		if !strings.Contains(list, s) {
			t.Fatalf("adopt list lacks %s:\n%s", s, list)
		}
	}
	if !strings.Contains(list, "GITHUB_TOKEN") {
		t.Fatalf("literal secret not named:\n%s", list)
	}
	c.cairn("config", "adopt", "--tool", "claude", "--tool", "codex", "--yes",
		"--item", "claude:context.claude-user", "--item", "claude:skill.review", "--item", "codex:mcp.x")
	if got := toolBytes(); !maps(got, orig) {
		t.Fatalf("adopt changed a tool file")
	}
	c.cairnCode(0, "config", "diff", "--exit-code") // spec 10: adopt -> empty diff

	// An MCP server with an env reference: untrusted, so apply --yes skips it.
	hubTOML := filepath.Join(c.hub, "hub.toml")
	c.write(hubTOML, c.read(hubTOML)+"\n[mcp.srv]\ntools = [\"claude\", \"codex\"]\ncommand = \"srv-mcp\"\nargs = [\"stdio\"]\n"+
		"env = { API_TOKEN = { env = \"SRV_TOKEN\" } }\n")
	c.cairnCode(4, "config", "apply", "--yes")
	c.wantStates(map[string]string{"mcp.srv@claude": "untrusted", "mcp.srv@codex": "untrusted"})
	if len(testtool.NativeLog(t, c.bin, "claude")) != 0 {
		t.Fatalf("an untrusted server ran claude: %+v", testtool.NativeLog(t, c.bin, "claude"))
	}

	// --yes never approves; a terminal answer does.
	out, code, answered := c.runOnPTY("config", "trust", "mcp.srv")
	if code != 0 || answered == 0 {
		t.Fatalf("trust: exit %d, %d answers\n%s", code, answered, out)
	}
	c.cairn("config", "apply", "--yes")
	toml := c.read(codexTOML)
	if !strings.Contains(toml, "[mcp_servers.srv]") || !strings.Contains(toml, "env_vars") || !strings.Contains(toml, "'config', 'exec'") {
		t.Fatalf("codex table not written:\n%s", strings.ReplaceAll(toml, hubToken, "<token>"))
	}
	calls := testtool.NativeLog(t, c.bin, "claude")
	if len(calls) != 1 || !slices.Equal(calls[0].Argv[:6], []string{"mcp", "add-json", "--scope", "user", "--", "srv"}) {
		t.Fatalf("claude calls %+v", calls)
	}
	if strings.Contains(c.read(claudeJSON), hubToken) || slices.Contains(calls[0].Env, "SRV_TOKEN") {
		t.Fatal("the secret reached the claude file or the claude process")
	}
	for k, v := range c.states() {
		if v != "in-sync" {
			t.Fatalf("after apply %s is %s", k, v)
		}
	}

	// A hand edit of the managed CLAUDE.md: edited, then captured back.
	beforeCapture := map[string]string{}
	_ = filepath.Walk(c.hub, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			beforeCapture[p] = c.read(p)
		}
		return nil
	})
	c.write(claudeMD, strings.Replace(c.read(claudeMD), "Keep it short.", "Keep it short and kind.", 1))
	c.wantStates(map[string]string{"context.claude-user@claude": "edited"})
	c.cairnCode(3, "config", "status", "--exit-code")
	c.cairn("config", "adopt", "--from", claudeMD, "--yes")
	for k, v := range c.states() {
		if v != "in-sync" {
			t.Fatalf("after capture back %s is %s", k, v)
		}
	}
	edited := c.read(claudeMD)

	// Undo takes the capture back: the hub returns to its pre-capture bytes,
	// the tool file keeps the hand edit, which is edited again.
	c.cairn("undo")
	afterUndo := map[string]string{}
	_ = filepath.Walk(c.hub, func(p string, fi os.FileInfo, err error) error {
		if err == nil && fi.Mode().IsRegular() {
			afterUndo[p] = c.read(p)
		}
		return nil
	})
	if !maps(afterUndo, beforeCapture) {
		t.Fatalf("undo did not restore the hub:\nbefore %v\nafter  %v", keys(beforeCapture), keys(afterUndo))
	}
	if c.read(claudeMD) != edited {
		t.Fatal("undo of the capture changed the tool file")
	}
	c.wantStates(map[string]string{"context.claude-user@claude": "edited"})

	// Every file of the hub and the state is private.
	for _, root := range []string{c.hub, filepath.Join(c.state, "cairn", "confighub")} {
		_ = filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
			if err != nil {
				return nil
			}
			if fi.Mode().Perm()&0o077 != 0 {
				t.Errorf("%s has mode %v", p, fi.Mode().Perm())
			}
			return nil
		})
	}
}

func maps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// TestConfighubLarge runs the CLI over a hub of 200 skills rendered into
// claude, codex and agy (600 renderings; 20 without CAIRN_PERF=1). The
// limits are the spec targets (status 300 ms, no-op apply 500 ms) times 3
// plus about 100 ms of process start; the numbers are logged.
func TestConfighubLarge(t *testing.T) {
	perf := os.Getenv("CAIRN_PERF") == "1"
	n := 20
	if perf {
		n = 200
	}
	c := newCEnv(t)
	for _, d := range []string{".gemini/config", ".gemini/antigravity-cli"} {
		if err := os.MkdirAll(filepath.Join(c.home, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	testtool.WriteNative(t, c.bin, "agy")
	c.cairn("config", "init")
	var hub strings.Builder
	hub.WriteString("version = 1\n")
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("s%03d", i)
		fmt.Fprintf(&hub, "[skill.%s]\ntools = [\"claude\", \"codex\", \"agy\"]\n", id)
		c.write(filepath.Join(c.hub, "skills", id, "SKILL.md"),
			"---\nname: "+id+"\ndescription: skill "+id+"\n---\n"+strings.Repeat("Body line.\n", 40))
	}
	c.write(filepath.Join(c.hub, "hub.toml"), hub.String())
	timed := func(what string, limit time.Duration, args ...string) {
		start := time.Now()
		c.cairn(args...)
		d := time.Since(start)
		t.Logf("PERF %-24s %8s (limit %s)", what, d.Round(time.Millisecond), limit)
		if perf && limit > 0 && d > limit {
			t.Errorf("%s took %s, limit %s", what, d, limit)
		}
	}
	timed("first apply", 0, "config", "apply", "--yes")
	timed("status", 1000*time.Millisecond, "config", "status", "--exit-code")
	timed("no-op apply", 1600*time.Millisecond, "config", "apply", "--yes")
	st := c.states()
	if len(st) != 3*n {
		t.Fatalf("%d renderings, want %d", len(st), 3*n)
	}
	for k, v := range st {
		if v != "in-sync" {
			t.Fatalf("%s is %s", k, v)
		}
	}
	for _, f := range []string{"claude", "codex", "agy"} {
		if calls := testtool.NativeLog(t, c.bin, f); len(calls) != 0 {
			t.Fatalf("%s ran: %+v", f, calls)
		}
	}
}
