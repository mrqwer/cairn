//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Knowledge e2e: the real binary in a temp HOME/XDG, an isolated git config
// and a PATH that holds no tmux, so nothing here can reach a tmux server.

const planted = "ghp_Abcdefghijklmnopqrstuvwxyz0123456789"

type kenv struct {
	t     *testing.T
	home  string
	bin   string // PATH: git and a few coreutils, no tmux
	repo  string // the demo project's checkout
	notes string // knowledge root
}

func newKEnv(t *testing.T) *kenv {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	k := &kenv{t: t, home: home, bin: filepath.Join(home, "bin"), repo: filepath.Join(home, "demo")}
	k.notes = filepath.Join(home, "data", "cairn", "knowledge")
	for _, d := range []string{k.bin, k.repo, k.notes, filepath.Join(home, "run")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, tool := range []string{"git", "sh", "env", "cat", "sleep"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("%s not installed", tool)
		}
		if err := os.Symlink(p, filepath.Join(k.bin, tool)); err != nil {
			t.Fatal(err)
		}
	}
	return k
}

func (k *kenv) environ() []string {
	return []string{
		"PATH=" + k.bin,
		"HOME=" + k.home,
		"XDG_CONFIG_HOME=" + filepath.Join(k.home, "config"),
		"XDG_STATE_HOME=" + filepath.Join(k.home, "state"),
		"XDG_DATA_HOME=" + filepath.Join(k.home, "data"),
		"XDG_CACHE_HOME=" + filepath.Join(k.home, "cache"),
		"XDG_RUNTIME_DIR=" + filepath.Join(k.home, "run"),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@example.com",
		"TERM=xterm",
	}
}

func (k *kenv) run(dir string, name string, args ...string) (string, error) {
	c := exec.Command(name, args...)
	c.Env = k.environ()
	c.Dir = dir
	var buf bytes.Buffer
	c.Stdout, c.Stderr = &buf, &buf
	if err := c.Start(); err != nil {
		k.t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case err := <-done:
		return buf.String(), err
	case <-time.After(120 * time.Second):
		_ = c.Process.Kill()
		k.t.Fatalf("%s %v timed out", name, args)
		return "", nil
	}
}

func (k *kenv) git(args ...string) string {
	k.t.Helper()
	out, err := k.run(k.repo, "git", args...)
	if err != nil {
		k.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(out)
}

func (k *kenv) cairn(args ...string) string {
	k.t.Helper()
	out, err := k.run(k.repo, binPath, args...)
	if err != nil {
		k.t.Fatalf("cairn %v: %v\n%s", args, err, out)
	}
	return out
}

func (k *kenv) write(rel, body string) {
	k.t.Helper()
	p := filepath.Join(k.repo, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		k.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		k.t.Fatal(err)
	}
}

func lines(prefix string, from, to int) string {
	var b strings.Builder
	for i := from; i <= to; i++ {
		fmt.Fprintf(&b, "%s %d\n", prefix, i)
	}
	return b.String()
}

// project makes a git repository with one commit and registers it as "demo".
func (k *kenv) project() {
	k.t.Helper()
	k.git("init", "-q", "-b", "main")
	k.write("src/login.go", lines("line", 1, 60))
	k.git("add", "-A")
	k.git("commit", "-q", "-m", "init")
	k.cairn("project", "add", "demo", "--root", k.repo, "--template", "dev")
}

func (k *kenv) readFile(p string) []byte {
	k.t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		k.t.Fatal(err)
	}
	return b
}

func TestKnowledgeFlow(t *testing.T) {
	k := newKEnv(t)
	k.project()

	// task finish -> record
	// without tmux `task new` records the task and the branch, then fails to
	// open the window; the flow below needs only the record
	if out, _ := k.run(k.repo, binPath, "task", "new", "Fix login", "--here"); !strings.Contains(out, "task fix-login is recorded") {
		t.Fatalf("task new:\n%s", out)
	}
	k.write("src/login.go", lines("line", 1, 60)+"retry()\n")
	k.git("commit", "-q", "-am", "retry login in src/login.go")
	out := k.cairn("task", "finish", "fix-login", "--merge", "--yes")
	contains(t, out, "task fix-login is done")
	rec := filepath.Join(k.home, "record.txt")
	if err := os.WriteFile(rec, []byte("Login now retries once in src/login.go; verified with go test ./...\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out = k.cairn("task", "record", "fix-login", "--text-file", rec)
	contains(t, out, "record saved", "(finish commit)")
	note := filepath.Join(k.notes, "demo", "fix-login.md")
	if !bytes.Contains(k.readFile(note), []byte("src/login.go at=")) {
		t.Fatalf("record has no baselined anchor:\n%s", k.readFile(note))
	}

	// find
	contains(t, k.cairn("knowledge", "find", "retries", "login"), "demo/fix-login.md")
	contains(t, k.cairn("knowledge", "status"), "stale 0")

	// the anchored file changes by 20 lines
	k.write("src/login.go", lines("line", 1, 30)+lines("rewritten", 1, 20)+lines("line", 51, 60))
	k.git("commit", "-q", "-am", "rewrite login")
	out = k.cairn("knowledge", "status")
	contains(t, out, "demo/fix-login.md", "changed", "src/login.go")

	// confirm -> fresh
	before := k.readFile(note)
	contains(t, k.cairn("knowledge", "confirm", "demo/fix-login.md"), "fix-login")
	after := k.readFile(note)
	if bytes.Equal(before, after) {
		t.Fatal("confirm did not rebase the anchor")
	}
	contains(t, k.cairn("knowledge", "status"), "stale 0")

	// undo restores the pre-confirm bytes
	contains(t, k.cairn("undo"), "confirm")
	if got := k.readFile(note); !bytes.Equal(got, before) {
		t.Fatalf("undo did not restore the note\nwant:\n%s\ngot:\n%s", before, got)
	}
	contains(t, k.cairn("knowledge", "status"), "changed")
}

func TestKnowledgeAddEditArchiveRmUndo(t *testing.T) {
	k := newKEnv(t)
	k.project()

	body := filepath.Join(k.home, "body.md")
	if err := os.WriteFile(body, []byte("Pool size is 20, see src/login.go.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	k.cairn("knowledge", "add", "Pool size", "--type", "decision", "--project", "demo", "--text-file", body, "--anchor", "demo:src/login.go#L1-10")
	note := filepath.Join(k.notes, "demo", "pool-size.md")
	first := k.readFile(note)
	contains(t, string(first), "type: decision", "src/login.go#L1-10 at=")
	contains(t, k.cairn("knowledge", "find", "pool"), "demo/pool-size.md")

	// edit through a scripted editor
	ed := filepath.Join(k.home, "ed.sh")
	if err := os.WriteFile(ed, []byte("#!/bin/sh\nprintf 'Pool size is 40.\\n' >> \"$1\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	k.cmdEditor(ed, "knowledge", "edit", "demo/pool-size.md")
	edited := k.readFile(note)
	if bytes.Equal(first, edited) || !bytes.Contains(edited, []byte("Pool size is 40.")) {
		t.Fatalf("edit not applied:\n%s", edited)
	}

	k.cairn("knowledge", "archive", "demo/pool-size.md")
	if out := k.cairn("knowledge", "find", "pool"); strings.Contains(out, "pool-size") {
		t.Fatalf("archived note still found:\n%s", out)
	}
	k.cairn("knowledge", "unarchive", "demo/pool-size.md")
	contains(t, k.cairn("knowledge", "find", "pool"), "demo/pool-size.md")

	k.cairn("knowledge", "rm", "--yes", "demo/pool-size.md")
	if _, err := os.Stat(note); !os.IsNotExist(err) {
		t.Fatalf("note not removed: %v", err)
	}
	// undo walks back: rm, unarchive, archive, edit, add
	k.cairn("undo")
	if got := k.readFile(note); !bytes.Equal(got, edited) {
		t.Fatalf("undo rm did not restore the edited note:\n%s", got)
	}
	k.cairn("undo") // unarchive
	k.cairn("undo") // archive
	k.cairn("undo") // edit
	if got := k.readFile(note); !bytes.Equal(got, first) {
		t.Fatalf("undo edit did not restore the first version:\n%s", got)
	}
	k.cairn("undo") // add
	if _, err := os.Stat(note); !os.IsNotExist(err) {
		t.Fatalf("undo add left the note: %v", err)
	}
}

func (k *kenv) cmdEditor(editor string, args ...string) {
	k.t.Helper()
	c := exec.Command(binPath, args...)
	c.Env = append(k.environ(), "VISUAL="+editor, "EDITOR="+editor)
	c.Dir = k.repo
	if out, err := c.CombinedOutput(); err != nil {
		k.t.Fatalf("cairn %v: %v\n%s", args, err, out)
	}
}

// mcpClient talks newline-delimited JSON-RPC to a running `knowledge mcp`.
type mcpClient struct {
	t      *testing.T
	cmd    *exec.Cmd
	in     *json.Encoder
	out    *bufio.Reader
	stderr *bytes.Buffer
	seen   bytes.Buffer // every byte read from stdout
	id     int
}

func (k *kenv) startMCP(args ...string) *mcpClient {
	k.t.Helper()
	c := exec.Command(binPath, append([]string{"knowledge", "mcp"}, args...)...)
	c.Env = k.environ()
	c.Dir = k.repo
	stdin, err := c.StdinPipe()
	if err != nil {
		k.t.Fatal(err)
	}
	stdout, err := c.StdoutPipe()
	if err != nil {
		k.t.Fatal(err)
	}
	m := &mcpClient{t: k.t, cmd: c, in: json.NewEncoder(stdin), out: bufio.NewReaderSize(stdout, 1<<20), stderr: &bytes.Buffer{}}
	c.Stderr = m.stderr
	if err := c.Start(); err != nil {
		k.t.Fatal(err)
	}
	k.t.Cleanup(func() {
		_ = stdin.Close()
		done := make(chan struct{})
		go func() { _ = c.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = c.Process.Kill()
			<-done
		}
	})
	return m
}

func (m *mcpClient) call(method string, params any) map[string]any {
	m.t.Helper()
	m.id++
	msg := map[string]any{"jsonrpc": "2.0", "id": m.id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if err := m.in.Encode(msg); err != nil {
		m.t.Fatal(err)
	}
	line, err := m.out.ReadBytes('\n')
	if err != nil {
		m.t.Fatalf("read: %v (stderr %s)", err, m.stderr)
	}
	m.seen.Write(line)
	var resp map[string]any
	if err := json.Unmarshal(line, &resp); err != nil {
		m.t.Fatalf("stdout line is not JSON: %q", line)
	}
	if resp["error"] != nil {
		m.t.Fatalf("%s: %v", method, resp["error"])
	}
	return resp
}

func (m *mcpClient) search(q string) string {
	m.t.Helper()
	r := m.call("tools/call", map[string]any{"name": "knowledge_search", "arguments": map[string]any{"query": q}})
	b, _ := json.Marshal(r)
	return string(b)
}

func TestKnowledgeMCPRoundTrip(t *testing.T) {
	k := newKEnv(t)
	leak := "---\ncairn: 1\nid: leak\ntitle: deploy credentials\ntype: note\ncreated: 2026-11-01T10:00:00Z\nupdated: 2026-11-01T10:00:00Z\n---\n" +
		"Deploy uses token " + planted + " and\npassword=hunter2Secret!\nremember the rollout checklist.\n"
	if err := os.WriteFile(filepath.Join(k.notes, "leak.md"), []byte(leak), 0o644); err != nil {
		t.Fatal(err)
	}

	m := k.startMCP("--all")
	init := m.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	contains(t, fmt.Sprint(init["result"]), "cairn-knowledge")
	if err := m.in.Encode(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}); err != nil {
		t.Fatal(err)
	}
	tools, _ := json.Marshal(m.call("tools/list", nil))
	contains(t, string(tools), "knowledge_search", "knowledge_get", "knowledge_list_stale", "knowledge_notes_for_path")

	got := m.search("rollout checklist")
	contains(t, got, "deploy credentials")
	got += m.search("deploy token")
	r, _ := json.Marshal(m.call("tools/call", map[string]any{"name": "knowledge_get", "arguments": map[string]any{"note": "leak.md"}}))
	got += string(r)
	for _, s := range []string{planted, "hunter2Secret", "Abcdefghijklmnopqrstuvwxyz0123456789"} {
		if strings.Contains(got, s) || strings.Contains(m.seen.String(), s) || strings.Contains(m.stderr.String(), s) {
			t.Fatalf("planted secret %q reached the output", s)
		}
	}
	// stdout carried only protocol lines
	sc := bufio.NewScanner(bytes.NewReader(m.seen.Bytes()))
	sc.Buffer(nil, 1<<24)
	for sc.Scan() {
		var v map[string]any
		if json.Unmarshal(sc.Bytes(), &v) != nil || v["jsonrpc"] != "2.0" {
			t.Fatalf("non-protocol stdout line: %q", sc.Text())
		}
	}
}

// TestKnowledgeGeneratedVault5000 runs the CLI over a generated 5 000-note
// vault. The limits are the spec targets times 3 plus about 100 ms of
// process start; the numbers are logged.
func TestKnowledgeGeneratedVault5000(t *testing.T) {
	perf := os.Getenv("CAIRN_PERF") == "1"
	n := 300 // functional check; the 5 000-note timing needs CAIRN_PERF=1
	if perf {
		n = 5000
	}
	k := newKEnv(t)
	k.project()
	filler := strings.Repeat("lorem ipsum dolor sit amet consectetur ", 50)
	for i := 0; i < n; i++ {
		dir := filepath.Join(k.notes, "demo", fmt.Sprintf("d%02d", i%50))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		anchor := ""
		if i%25 == 0 {
			anchor = "anchors:\n  - src/login.go\n"
		}
		n := fmt.Sprintf("---\ncairn: 1\nid: g%05d\ntitle: generated %d marker%d\ntype: note\nproject: demo\n%screated: 2026-11-01T10:00:00Z\nupdated: 2026-11-02T10:00:00Z\n---\n%s\n", i, i, i%89, anchor, filler)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("g%05d.md", i)), []byte(n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	timed := func(what string, limit time.Duration, args ...string) string {
		start := time.Now()
		out := k.cairn(args...)
		d := time.Since(start)
		t.Logf("PERF %-28s %8s (limit %s)", what, d.Round(time.Millisecond), limit)
		if perf && limit > 0 && d > limit {
			t.Errorf("%s took %s, limit %s", what, d, limit)
		}
		return out
	}
	timed("cold refresh + find", 0, "knowledge", "find", "marker7")
	timed("find (warm)", 1600*time.Millisecond, "knowledge", "find", "lorem", "marker7")
	timed("status (warm)", 400*time.Millisecond, "knowledge", "status")
	timed("reindex + find", 0, "knowledge", "reindex")

	m := k.startMCP("--all")
	m.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	m.search("marker7")                 // first call refreshes
	time.Sleep(2200 * time.Millisecond) // past the server's 2 s refresh throttle
	start := time.Now()
	m.search("lorem marker7")
	d := time.Since(start)
	t.Logf("PERF %-28s %8s (limit %s)", "mcp knowledge_search call", d.Round(time.Millisecond), 900*time.Millisecond)
	if perf && d > 900*time.Millisecond {
		t.Errorf("mcp call took %s", d)
	}
}
