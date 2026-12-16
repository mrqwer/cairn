package confighub_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/confighub/mdblock"
)

// checkHome is a fake home whose temporary directory (TMPDIR of the fake
// environment) lies inside it, so every file a check creates is visible.
func checkHome(t *testing.T) (confighub.Env, *fakeHome, string) {
	t.Helper()
	e, fh := newFakeHome(t)
	// Short, so the check's socket fits (macOS temp dirs are long; the
	// check skips a socket path longer than about 100 bytes).
	tmp, err := os.MkdirTemp("/tmp", "cairn-oc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	fh.setenv("TMPDIR", tmp)
	return e, fh, tmp
}

// linkReal puts the real binary name into the fake bin directory, or skips.
func linkReal(t *testing.T, fh *fakeHome, name string) {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Skip(name + " not installed")
	}
	if err := os.Symlink(p, filepath.Join(fh.Bin, name)); err != nil {
		t.Fatal(err)
	}
}

func emptyDir(t *testing.T, dir string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 0 {
		t.Fatalf("check left %d entries in %s (first %s)", len(ents), dir, ents[0].Name())
	}
}

func TestCheckOutputJSONAndTOML(t *testing.T) {
	e, _, _ := checkHome(t)
	ctx := context.Background()
	for _, c := range []struct {
		format, body string
		ok           bool
	}{
		{"json", `{"a": [1, {"b": null}]}`, true},
		{"json", `{"a": 1,}`, false},
		{"json", `{"a": 1, "a": 2}`, false},
		{"json", `{"a": 1} {}`, false},
		{"toml", "a = 1\n[t]\nb = \"x\"\n", true},
		{"toml", "a = \n", false},
		{"toml", "[t]\n[t]\n", false},
		{"markdown", "anything\x00", true},
	} {
		warn, err := confighub.CheckOutput(ctx, e, c.format, []byte(c.body))
		if (err == nil) != c.ok || warn != "" {
			t.Errorf("%s %q: warn %q err %v", c.format, c.body, warn, err)
		}
	}
	big := bytes.Repeat([]byte("x"), 1<<20+1)
	if _, err := confighub.CheckOutput(ctx, e, "markdown", big); err == nil || err.Error() != "rendered file larger than 1 MiB" {
		t.Fatalf("size: %v", err)
	}
	if _, err := confighub.CheckOutput(ctx, e, "json", bytes.Repeat([]byte(" "), 1<<20)); err == nil {
		t.Fatal("blank JSON accepted")
	}
}

func TestCheckOutputMissingBinaryWarns(t *testing.T) {
	e, _, tmp := checkHome(t)
	for format, tool := range map[string]string{"tmux": "tmux", "lua": "nvim"} {
		warn, err := confighub.CheckOutput(context.Background(), e, format, []byte("garbage ((\n"))
		if err != nil {
			t.Fatalf("%s: absent checker refused: %v", format, err)
		}
		if want := tool + " not found: snippet not validated"; warn != want {
			t.Fatalf("%s: warn %q, want %q", format, warn, want)
		}
	}
	emptyDir(t, tmp)
}

// TestCheckOutputTmuxAlwaysPrivateSocket runs a fake tmux that records its
// argv and environment: every call names a socket with -S inside the
// check's temporary directory, and TMUX_TMPDIR points there too, so the
// default server is never reached.
func TestCheckOutputTmuxAlwaysPrivateSocket(t *testing.T) {
	e, fh, tmp := checkHome(t)
	log := filepath.Join(fh.Root, "tmux.log")
	script := "#!/bin/sh\nprintf '%s|' \"$TMUX_TMPDIR\" \"$TMUX\" \"$@\" >> '" + log + "'\necho >> '" + log + "'\n"
	if err := os.WriteFile(filepath.Join(fh.Bin, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	fh.setenv("TMUX", "/tmp/tmux-0/default,1,0") // the caller's own server
	if warn, err := confighub.CheckOutput(context.Background(), e, "tmux", []byte("set -g mouse on\n")); err != nil || warn != "" {
		t.Fatalf("warn %q err %v", warn, err)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("calls: %q", lines)
	}
	for _, l := range lines {
		f := strings.Split(l, "|")
		if !strings.HasPrefix(f[0], tmp+string(filepath.Separator)) || f[1] != "" {
			t.Fatalf("TMUX_TMPDIR %q / TMUX %q not private", f[0], f[1])
		}
		if f[2] != "-S" || !strings.HasPrefix(f[3], f[0]+string(filepath.Separator)) || f[4] != "-f" || f[5] != "/dev/null" {
			t.Fatalf("call without a private socket: %q", l)
		}
	}
	if !strings.Contains(lines[0], "|start-server|;|source-file|-n|") || !strings.Contains(lines[1], "|kill-server|") {
		t.Fatalf("calls: %q", lines)
	}
	emptyDir(t, tmp)
}

func TestCheckOutputTmuxPrivateSocket(t *testing.T) {
	e, fh, tmp := checkHome(t)
	linkReal(t, fh, "tmux")
	ctx := context.Background()
	// A default server for this test's own TMUX_TMPDIR must not appear.
	t.Setenv("TMUX_TMPDIR", filepath.Join(fh.Root, "deflt"))
	t.Setenv("TMUX", "")
	if err := os.MkdirAll(filepath.Join(fh.Root, "deflt"), 0o700); err != nil {
		t.Fatal(err)
	}
	ran := filepath.Join(fh.Root, "ran")
	good := "set -g mouse on\nbind-key x kill-pane\nrun-shell 'touch " + ran + "'\n"
	if warn, err := confighub.CheckOutput(ctx, e, "tmux", []byte(good)); err != nil || warn != "" {
		t.Fatalf("good: warn %q err %v", warn, err)
	}
	_, err := confighub.CheckOutput(ctx, e, "tmux", []byte("set -g mouse on\nbogus-command foo\n"))
	if err == nil || !strings.Contains(err.Error(), "line 2") || !strings.Contains(err.Error(), "bogus-command") {
		t.Fatalf("bad: %v", err)
	}
	if strings.Contains(err.Error(), tmp) {
		t.Fatalf("error names the temporary file: %v", err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("source-file -n ran a command")
	}
	emptyDir(t, tmp)
	if ents, _ := os.ReadDir(filepath.Join(fh.Root, "deflt")); len(ents) != 0 {
		t.Fatalf("a default tmux socket appeared: %v", ents)
	}
}

func TestCheckOutputLuaCompilesNeverRuns(t *testing.T) {
	e, fh, tmp := checkHome(t)
	linkReal(t, fh, "nvim")
	ctx := context.Background()
	ran := filepath.Join(fh.Root, "ran")
	good := "local f = io.open('" + ran + "', 'w')\nf:write('x')\nf:close()\nos.exit(3)\n"
	if warn, err := confighub.CheckOutput(ctx, e, "lua", []byte(good)); err != nil || warn != "" {
		t.Fatalf("good: warn %q err %v", warn, err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("the snippet ran")
	}
	_, err := confighub.CheckOutput(ctx, e, "lua", []byte("local ok = 1\nlocal x = = 1\n"))
	if err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatalf("bad: %v", err)
	}
	emptyDir(t, tmp)
	// nvim's own files went to the check's temporary XDG dirs, not the fake home.
	for _, d := range []string{"cfg/nvim", "state/nvim", "data/nvim", "cache/nvim"} {
		if _, err := os.Stat(filepath.Join(fh.Root, d)); err == nil {
			t.Fatalf("nvim wrote %s", d)
		}
	}
}

func TestCheckOutputHungCheckerWarnsAndIsKilled(t *testing.T) {
	e, fh, tmp := checkHome(t)
	pidFile := filepath.Join(fh.Root, "child.pid")
	script := "#!/bin/sh\nsleep 60 &\necho $! > '" + pidFile + "'\nwait\n"
	if err := os.WriteFile(filepath.Join(fh.Bin, "nvim"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	old := confighub.CheckTimeout
	confighub.CheckTimeout = 300 * time.Millisecond
	t.Cleanup(func() { confighub.CheckTimeout = old })
	start := time.Now()
	warn, err := confighub.CheckOutput(context.Background(), e, "lua", []byte("return 1\n"))
	if err != nil || !strings.Contains(warn, "timed out") {
		t.Fatalf("warn %q err %v", warn, err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("took %s", d)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid := strings.TrimSpace(string(raw))
	deadline := time.Now().Add(5 * time.Second)
	for {
		n, err := strconv.Atoi(pid)
		if err != nil {
			t.Fatalf("pid file %q", pid)
		}
		if errors.Is(syscall.Kill(n, 0), syscall.ESRCH) {
			break
		}
		if st, _ := os.ReadFile("/proc/" + pid + "/stat"); bytes.Contains(st, []byte(") Z ")) {
			break // killed, waiting to be reaped by init
		}
		if out, _ := exec.Command("ps", "-o", "stat=", "-p", pid).Output(); strings.HasPrefix(strings.TrimSpace(string(out)), "Z") {
			break // the same without /proc (macOS)
		}
		if time.Now().After(deadline) {
			t.Fatalf("grandchild %s survived the timeout", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
	emptyDir(t, tmp)
}

// TestPutBlockReproducesRenderedBlock is the hand-off to the writer: a
// rendered block written with PutBlock is exactly the rendered bytes, and
// a non-block Desired is refused.
func TestPutBlockReproducesRenderedBlock(t *testing.T) {
	e, _ := newFakeHome(t)
	h := loadHubT(t, e, "version = 1\n[context.base]\ntools = [\"claude\"]\n[context.more]\ntools = [\"claude\"]\n",
		map[string]string{"context/base.md": "Base v1\n", "context/more.md": "More\r\ntext"})
	s := oneStep(t, buildPlan(t, h, confighub.Filter{}), "context.base", "claude")
	d := s.Desired
	if !d.Block || len(d.Inner) == 0 {
		t.Fatalf("block desired without inner: %+v", d)
	}
	out, sep, err := confighub.PutBlock(nil, d)
	if err != nil || !bytes.Equal(out, d.Bytes) || sep != (mdblock.Sep{}) {
		t.Fatalf("PutBlock into empty file: %q %v %v\nwant %q", out, sep, err, d.Bytes)
	}
	out, sep, err = confighub.PutBlock([]byte("Mine.\n"), d)
	if err != nil || string(out) != "Mine.\n\n"+string(d.Bytes) || sep.Lead != "\n" {
		t.Fatalf("PutBlock append: %q %v %v", out, sep, err)
	}
	if back, err := mdblock.Remove(out, sep); err != nil || string(back) != "Mine.\n" {
		t.Fatalf("Remove: %q %v", back, err)
	}
	if _, _, err := confighub.PutBlock(nil, confighub.Desired{Bytes: d.Bytes, Exists: true}); err == nil {
		t.Fatal("non-block Desired written as a block")
	}
}

// TestCheckOutputLuaRefusesBytecode: loadfile runs in text mode, so a
// precompiled (binary) chunk is refused, never loaded.
func TestCheckOutputLuaRefusesBytecode(t *testing.T) {
	e, fh, _ := checkHome(t)
	linkReal(t, fh, "nvim")
	chunk := filepath.Join(fh.Root, "chunk.bin")
	cmd := exec.Command(filepath.Join(fh.Bin, "nvim"), "--clean", "--headless", "-u", "NONE", "-n", "-i", "NONE",
		"-c", "lua local h = io.open(vim.env.CHUNK, 'wb') h:write(string.dump(function() return 1 end)) h:close()", "-c", "qa!")
	cmd.Env = []string{"HOME=" + fh.Root, "XDG_CONFIG_HOME=" + filepath.Join(fh.Root, "x", "c"), "XDG_DATA_HOME=" + filepath.Join(fh.Root, "x", "d"),
		"XDG_STATE_HOME=" + filepath.Join(fh.Root, "x", "s"), "XDG_CACHE_HOME=" + filepath.Join(fh.Root, "x", "k"), "CHUNK=" + chunk}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("dump: %v %s", err, out)
	}
	b, err := os.ReadFile(chunk)
	if err != nil || len(b) == 0 || b[0] != 0x1b {
		t.Fatalf("no bytecode chunk: %v %q", err, b)
	}
	if _, err := confighub.CheckOutput(context.Background(), e, "lua", b); err == nil {
		t.Fatal("binary chunk accepted")
	}
}

// TestCheckOutputTmuxNeverExecutes: source-file -n parses only. Shell
// commands in %if formats, if-shell, run-shell, #() in options and a
// nested source-file must not run during the check.
func TestCheckOutputTmuxNeverExecutes(t *testing.T) {
	e, fh, tmp := checkHome(t)
	linkReal(t, fh, "tmux")
	marker := filepath.Join(fh.Root, "marker")
	nested := filepath.Join(fh.Root, "nested.conf")
	if err := os.WriteFile(nested, []byte("run-shell 'touch "+marker+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, snippet := range map[string]string{
		"if format":       "%if \"#(touch " + marker + ")\"\nset -g mouse on\n%endif\n",
		"if-shell":        "if-shell 'touch " + marker + "' 'set -g mouse on'\n",
		"run-shell":       "run-shell 'touch " + marker + "'\n",
		"#() in option":   "set -g status-left '#(touch " + marker + ")'\n",
		"nested source":   "source-file " + nested + "\n",
		"display #()":     "display-message -p '#(touch " + marker + ")'\n",
		"run-shell -b":    "run-shell -b 'touch " + marker + "'\n",
		"if-shell -b fmt": "if-shell -bF '#(touch " + marker + ")' 'set -g mouse on'\n",
	} {
		if _, err := confighub.CheckOutput(context.Background(), e, "tmux", []byte(snippet)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		time.Sleep(50 * time.Millisecond) // a background job would have run by now
		if _, err := os.Stat(marker); err == nil {
			t.Fatalf("%s: the check executed a command", name)
		}
	}
	emptyDir(t, tmp)
}
