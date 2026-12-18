package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The fake cairn is this test binary re-run with RUN_FAKE=<mode>. It
// records what it saw in files under $RUN_FAKE_DIR.
func TestMain(m *testing.M) {
	if mode := os.Getenv("RUN_FAKE"); mode != "" {
		os.Exit(fake(mode))
	}
	os.Exit(m.Run())
}

func fakeRecord(name, text string) {
	if dir := os.Getenv("RUN_FAKE_DIR"); dir != "" {
		_ = os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600)
	}
}

func fake(mode string) int {
	fakeRecord("ran", strings.Join(os.Args[1:], " "))
	switch {
	case mode == "print":
		fmt.Println("args: " + strings.Join(os.Args[1:], " "))
		for _, kv := range os.Environ() {
			fmt.Println("env: " + kv)
		}
		return 0
	case mode == "sleep-until-int":
		ints := make(chan os.Signal, 1)
		signal.Notify(ints, syscall.SIGINT)
		self, _ := os.Executable()
		gc := exec.Command(self)
		gc.Env = append(os.Environ(), "RUN_FAKE=grandchild")
		gc.Stdout = os.Stdout
		if err := gc.Start(); err != nil {
			return 2
		}
		fakeRecord("grandchild.pid", strconv.Itoa(gc.Process.Pid))
		// The grandchild says when its handler is in place.
		for range 200 {
			if _, err := os.Stat(filepath.Join(os.Getenv("RUN_FAKE_DIR"), "grandchild.ready")); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		fmt.Println("ready")
		select {
		case <-ints:
			fakeRecord("child.int", "1")
		case <-time.After(20 * time.Second):
		}
		_ = gc.Wait()
		return 130
	case mode == "grandchild":
		ints := make(chan os.Signal, 1)
		signal.Notify(ints, syscall.SIGINT)
		fakeRecord("grandchild.ready", "1")
		select {
		case <-ints:
			fakeRecord("grandchild.int", "1")
		case <-time.After(20 * time.Second):
		}
		return 0
	case mode == "term-tree":
		// A handoff child that ignores SIGTERM, with a grandchild in its
		// process group that does not.
		signal.Ignore(syscall.SIGTERM)
		self, _ := os.Executable()
		gc := exec.Command(self)
		gc.Env = append(os.Environ(), "RUN_FAKE=sleep-ready")
		if err := gc.Start(); err != nil {
			return 2
		}
		// The grandchild inherits SIGTERM ignored until its Go runtime
		// installs its own handler: a SIGTERM sent before that is lost.
		// Name its pid only once it says it is ready.
		ready := filepath.Join(os.Getenv("RUN_FAKE_DIR"), "gc.ready")
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if _, err := os.Stat(ready); err == nil {
				break
			}
		}
		fakeRecord("gc.pid", strconv.Itoa(gc.Process.Pid))
		fakeRecord("child.pid", strconv.Itoa(os.Getpid()))
		_ = gc.Wait()
		fakeRecord("gc.gone", "1")
		time.Sleep(20 * time.Second)
		return 0
	case mode == "split-token":
		fmt.Println("tok=gh\x1b[0mp_" + strings.Repeat("Ab1", 12))
		return 0
	case mode == "hold-int":
		// Catches SIGINT and keeps going: only SIGKILL ends it.
		ints := make(chan os.Signal, 1)
		signal.Notify(ints, syscall.SIGINT)
		fmt.Println("ready")
		<-ints
		fakeRecord("child.int", "1")
		time.Sleep(20 * time.Second)
		return 0
	case mode == "straggler", mode == "daemon":
		// Leaves a process behind that holds the output pipe: in the
		// job's group (straggler) or in a session of its own (daemon).
		self, _ := os.Executable()
		gc := exec.Command(self)
		gc.Env = append(os.Environ(), "RUN_FAKE=sleep")
		gc.Stdout = os.Stdout
		if mode == "daemon" {
			gc.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		}
		if err := gc.Start(); err != nil {
			return 2
		}
		fakeRecord("left.pid", strconv.Itoa(gc.Process.Pid))
		fmt.Println("left one behind")
		return 0
	case mode == "sleep":
		time.Sleep(20 * time.Second)
		return 0
	case mode == "sleep-ready":
		fakeRecord("gc.ready", "1")
		time.Sleep(20 * time.Second)
		return 0
	case mode == "prompt":
		fmt.Print("Apply? [y/N] ")
		b := make([]byte, 1)
		if n, _ := os.Stdin.Read(b); n == 0 {
			fmt.Println()
			fmt.Println("no answer")
			return 1
		}
		return 0
	case mode == "token":
		fmt.Println("token=" + "gh" + "p_" + strings.Repeat("Ab1", 12))
		return 0
	case mode == "multiline":
		fmt.Println("\"api_key\": [")
		fmt.Println("  \"Zq7hunt" + "3r9\",")
		fmt.Println("  \"Kq7Lm2N" + "p9R\"")
		fmt.Println("]")
		fmt.Println("after")
		return 0
	case mode == "escapes":
		fmt.Println("\x1b[31mred\x1b[0m plain")
		fmt.Println("\x1b]52;c;aGVsbG8=\x07clip")
		return 0
	case mode == "key":
		fmt.Println("before")
		fmt.Println("-----BEGIN " + "OPENSSH PRIVATE KEY-----")
		fmt.Println("b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQ")
		fmt.Println("-----END " + "OPENSSH PRIVATE KEY-----")
		fmt.Println("after")
		return 0
	case mode == "big":
		line := strings.Repeat("output line ", 85) + "abc\n" // 1024 bytes
		for range 2048 {
			_, _ = io.WriteString(os.Stdout, line)
		}
		fakeRecord("big.done", "1")
		return 0
	case mode == "int-parent":
		_ = syscall.Kill(os.Getppid(), syscall.SIGINT)
		time.Sleep(200 * time.Millisecond)
		fmt.Println("handed off")
		return 0
	case strings.HasPrefix(mode, "exit:"):
		n, _ := strconv.Atoi(strings.TrimPrefix(mode, "exit:"))
		fmt.Println("exiting")
		return n
	}
	return 99
}

// fakeBinary is a private copy of the test binary, so a test may replace
// it without touching the binary that runs the tests.
func fakeBinary(t *testing.T) Binary {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "cairn")
	copyFile(t, self, dst)
	b, err := resolveBinary(dst)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst+".tmp", data, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dst+".tmp", dst); err != nil {
		t.Fatal(err)
	}
}

// fakeEnv is a minimal environment: never the real HOME or tmux.
func fakeEnv(t *testing.T, mode, dir string, extra ...string) []string {
	home := t.TempDir()
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
		"XDG_STATE_HOME=" + filepath.Join(home, "state"),
		"XDG_DATA_HOME=" + filepath.Join(home, "data"),
		"XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
		"XDG_RUNTIME_DIR=" + filepath.Join(home, "run"),
		"GORACE=atexit_sleep_ms=0",
		"RUN_FAKE=" + mode,
		"RUN_FAKE_DIR=" + dir,
	}
	return append(env, extra...)
}

type fixture struct {
	r   *Runner
	dir string
	bin Binary
}

func newFixture(t *testing.T, mode, surface string, extra ...string) fixture {
	t.Helper()
	dir := t.TempDir()
	b := fakeBinary(t)
	r := NewRunner(b, surface, surface, "cairn-test-sock", fakeEnv(t, mode, dir, extra...))
	return fixture{r: r, dir: dir, bin: b}
}

func (f fixture) exists(name string) bool {
	_, err := os.Stat(filepath.Join(f.dir, name))
	return err == nil
}

// wait follows the runner until job id is done and returns its final state.
func wait(t *testing.T, r *Runner, id int, within time.Duration) *Job {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if j, ok := r.Job(id); ok && j.Done {
			return j
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job %d not done within %s", id, within)
	return nil
}

func hasLine(lines []string, want string) bool {
	for _, l := range lines {
		if l == want {
			return true
		}
	}
	return false
}

func envOf(lines []string) map[string]string {
	m := map[string]string{}
	for _, l := range lines {
		if kv, ok := strings.CutPrefix(l, "env: "); ok {
			k, v, _ := strings.Cut(kv, "=")
			m[k] = v
		}
	}
	return m
}

func TestRunEnvOriginSocketNoColor(t *testing.T) {
	f := newFixture(t, "print", "ui", "CAIRN_ORIGIN=web", "CAIRN_TMUX_SOCKET=other", "NO_COLOR=0", "TMUX=/tmp/x,1,0", "TMUX_PANE=%1", "KEEP=yes")
	f.r = NewRunner(f.bin, "ui", "tui", "cairn-test-sock", f.r.environ)
	j, err := f.r.Start(context.Background(), []string{"apply", "--json"})
	if err != nil {
		t.Fatal(err)
	}
	j = wait(t, f.r, j.ID, 10*time.Second)
	env := envOf(j.Lines)
	for k, want := range map[string]string{"CAIRN_ORIGIN": "tui", "CAIRN_TMUX_SOCKET": "cairn-test-sock", "NO_COLOR": "1", "TMUX": "/tmp/x,1,0", "TMUX_PANE": "%1", "KEEP": "yes"} {
		if env[k] != want {
			t.Errorf("%s = %q, want %q", k, env[k], want)
		}
	}
	n := 0
	for _, l := range j.Lines {
		if strings.HasPrefix(l, "env: CAIRN_ORIGIN=") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("CAIRN_ORIGIN appears %d times", n)
	}
	if !hasLine(j.Lines, "args: apply --json") {
		t.Errorf("argv not passed as is: %q", j.Lines)
	}
	if j.Code != 0 || ExitWord(j.Code) != "done" {
		t.Errorf("code %d", j.Code)
	}
}

func TestWebEnvDropsTMUX(t *testing.T) {
	f := newFixture(t, "print", "web", "TMUX=/tmp/x,1,0", "TMUX_PANE=%1")
	j, err := f.r.Start(context.Background(), []string{"status"})
	if err != nil {
		t.Fatal(err)
	}
	env := envOf(wait(t, f.r, j.ID, 10*time.Second).Lines)
	if _, ok := env["TMUX"]; ok {
		t.Error("TMUX reached a web child")
	}
	if _, ok := env["TMUX_PANE"]; ok {
		t.Error("TMUX_PANE reached a web child")
	}
	if env["CAIRN_ORIGIN"] != "web" || env["CAIRN_TMUX_SOCKET"] != "cairn-test-sock" {
		t.Errorf("env %v", env)
	}
}

func TestRunModeStdinDevNullFailsFast(t *testing.T) {
	f := newFixture(t, "prompt", "ui")
	start := time.Now()
	j, err := f.r.Start(context.Background(), []string{"config", "trust", "x"})
	if err != nil {
		t.Fatal(err)
	}
	j = wait(t, f.r, j.ID, 5*time.Second)
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("prompt took %s", d)
	}
	if ExitWord(j.Code) != "failed" {
		t.Errorf("code %d word %q", j.Code, ExitWord(j.Code))
	}
}

func TestOneJobAtATime(t *testing.T) {
	f := newFixture(t, "sleep", "ui")
	j, err := f.r.Start(context.Background(), []string{"sync"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.r.Start(context.Background(), []string{"status"})
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("second start: %v", err)
	}
	if err.Error() != "busy: cairn sync" {
		t.Errorf("busy text %q", err.Error())
	}
	if err := f.r.Cancel(); err != nil {
		t.Fatal(err)
	}
	wait(t, f.r, j.ID, 10*time.Second)
	j2, err := f.r.Start(context.Background(), []string{"status"})
	if err != nil {
		t.Fatalf("after the job ended: %v", err)
	}
	if j2.ID == j.ID {
		t.Error("job ids repeat")
	}
	_ = f.r.Cancel()
	wait(t, f.r, j2.ID, 10*time.Second)
}

// TestCancelJobOnlyThatJob: CancelJob interrupts job id only while it is
// the running one; an ended or other job is left alone.
func TestCancelJobOnlyThatJob(t *testing.T) {
	f := newFixture(t, "sleep", "web")
	j, err := f.r.Start(context.Background(), []string{"apply"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.r.CancelJob(j.ID + 1); !errors.Is(err, ErrNoJob) {
		t.Fatalf("other id: %v", err)
	}
	if got, _ := f.r.Job(j.ID); got.Done {
		t.Fatal("cancelled by another id")
	}
	if err := f.r.CancelJob(j.ID); err != nil {
		t.Fatal(err)
	}
	wait(t, f.r, j.ID, 10*time.Second)
	if err := f.r.CancelJob(j.ID); !errors.Is(err, ErrNoJob) {
		t.Fatalf("ended job: %v", err)
	}
}

func TestCancelSendsSIGINTToGroup(t *testing.T) {
	f := newFixture(t, "sleep-until-int", "ui")
	events, stop := f.r.Subscribe()
	defer stop()
	j, err := f.r.Start(context.Background(), []string{"apply"})
	if err != nil {
		t.Fatal(err)
	}
	timeout := time.After(10 * time.Second)
	for ready := false; !ready; {
		select {
		case ev := <-events:
			ready = ev.Job == j.ID && ev.Line == "ready"
		case <-timeout:
			t.Fatal("child never ready")
		}
	}
	if err := f.r.Cancel(); err != nil {
		t.Fatal(err)
	}
	var done JobEvent
	for !done.Done {
		select {
		case done = <-events:
		case <-timeout:
			t.Fatal("no done event")
		}
	}
	if done.Code != 130 || ExitWord(done.Code) != "interrupted" {
		t.Errorf("code %d word %q", done.Code, ExitWord(done.Code))
	}
	if !f.exists("child.int") || !f.exists("grandchild.int") {
		t.Errorf("SIGINT seen: child %v grandchild %v", f.exists("child.int"), f.exists("grandchild.int"))
	}
	pid, _ := os.ReadFile(filepath.Join(f.dir, "grandchild.pid"))
	if p, _ := strconv.Atoi(string(pid)); p > 0 {
		if err := syscall.Kill(p, 0); err == nil {
			t.Errorf("grandchild %d still alive", p)
		}
	}
	if err := f.r.Cancel(); !errors.Is(err, ErrNoJob) {
		t.Errorf("cancel with no job: %v", err)
	}
}

func TestOutputCapped1MiB(t *testing.T) {
	f := newFixture(t, "big", "ui")
	j, err := f.r.Start(context.Background(), []string{"history"})
	if err != nil {
		t.Fatal(err)
	}
	j = wait(t, f.r, j.ID, 20*time.Second)
	if !j.Truncated {
		t.Error("not truncated")
	}
	total, marks := 0, 0
	for _, l := range j.Lines {
		if l == OutputTruncated {
			marks++
			continue
		}
		total += len(l) + 1
	}
	if marks != 1 || j.Lines[len(j.Lines)-1] != OutputTruncated {
		t.Errorf("%d truncation marks, last line %q", marks, j.Lines[len(j.Lines)-1])
	}
	if total > MaxOutput {
		t.Errorf("captured %d bytes", total)
	}
	if total < MaxOutput-1024 {
		t.Errorf("captured only %d bytes", total)
	}
	if j.Code != 0 || !f.exists("big.done") {
		t.Errorf("child not drained to the end: code %d", j.Code)
	}
}

func TestOutputRedactedAndSafe(t *testing.T) {
	for _, mode := range []string{"token", "escapes", "key", "multiline"} {
		f := newFixture(t, mode, "ui")
		j, err := f.r.Start(context.Background(), []string{"x"})
		if err != nil {
			t.Fatal(err)
		}
		j = wait(t, f.r, j.ID, 10*time.Second)
		all := strings.Join(j.Lines, "\n")
		if strings.Contains(all, "p_Ab1") || strings.Contains(all, "b3BlbnNzaC1") || strings.Contains(all, "hunt3r9") ||
			strings.Contains(all, "Lm2Np9R") {
			t.Errorf("%s: secret shown: %q", mode, j.Lines)
		}
		if strings.ContainsAny(all, "\x1b\x07") {
			t.Errorf("%s: escape shown: %q", mode, j.Lines)
		}
		switch mode {
		case "escapes":
			if !hasLine(j.Lines, "red plain") || !hasLine(j.Lines, "clip") {
				t.Errorf("escapes: %q", j.Lines)
			}
		case "key":
			if !hasLine(j.Lines, "before") || !hasLine(j.Lines, "after") {
				t.Errorf("key: %q", j.Lines)
			}
		case "multiline":
			if !hasLine(j.Lines, "after") {
				t.Errorf("multiline: %q", j.Lines)
			}
		}
		out, code, err := f.r.Output(context.Background(), []string{"x"}, 1<<20, 10*time.Second)
		if err != nil || code != 0 {
			t.Fatalf("%s: output %v code %d", mode, err, code)
		}
		if strings.Contains(string(out), "p_Ab1") || strings.Contains(string(out), "b3BlbnNzaC1") || strings.Contains(string(out), "hunt3r9") {
			t.Errorf("%s: Output not redacted: %q", mode, out)
		}
	}
}

func TestExitWords(t *testing.T) {
	for code, want := range map[int]string{0: "done", 1: "failed", 3: "differences found", 4: "partly done", 130: "interrupted", 2: "exit 2", 137: "exit 137"} {
		if got := ExitWord(code); got != want {
			t.Errorf("ExitWord(%d) = %q, want %q", code, got, want)
		}
	}
	if got := ExitLine(0); got != "exit 0: done" {
		t.Errorf("ExitLine(0) = %q", got)
	}
	if got := CommandLine([]string{"task", "finish", "a b"}); got != `$ cairn task finish "a b"` {
		t.Errorf("CommandLine = %q", got)
	}
	f := newFixture(t, "exit:4", "ui")
	j, err := f.r.Start(context.Background(), []string{"apply"})
	if err != nil {
		t.Fatal(err)
	}
	if j = wait(t, f.r, j.ID, 10*time.Second); j.Code != 4 {
		t.Errorf("code %d", j.Code)
	}
}

func TestBinaryChangedRefuses(t *testing.T) {
	f := newFixture(t, "print", "ui")
	if err := f.bin.Check("ui"); err != nil {
		t.Fatal(err)
	}
	self, _ := os.Executable()
	copyFile(t, self, f.bin.Path) // an upgrade: a new file at the same path
	_, err := f.r.Start(context.Background(), []string{"apply"})
	if !errors.Is(err, ErrBinaryChanged) || err.Error() != "cairn was updated; restart cairn ui" {
		t.Fatalf("start after upgrade: %v", err)
	}
	if _, _, err := f.r.Output(context.Background(), []string{"x"}, 100, time.Second); !errors.Is(err, ErrBinaryChanged) {
		t.Errorf("output: %v", err)
	}
	if _, err := f.r.Handoff([]string{"x"}, os.Stdin); !errors.Is(err, ErrBinaryChanged) {
		t.Errorf("handoff: %v", err)
	}
	if err := f.r.Exec([]string{"x"}); !errors.Is(err, ErrBinaryChanged) {
		t.Errorf("exec: %v", err)
	}
	if err := os.Remove(f.bin.Path); err != nil {
		t.Fatal(err)
	}
	if err := f.bin.Check("web"); err == nil || err.Error() != "cairn was updated; restart cairn web" {
		t.Errorf("gone: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if f.exists("ran") {
		t.Error("a process started")
	}
	if _, ok := f.r.Job(1); ok {
		t.Error("a job was recorded")
	}
}

func TestLogKeeps200(t *testing.T) {
	l := NewLog(200)
	for i := range 250 {
		l.Add(fmt.Sprint(i))
	}
	got := l.Lines()
	if len(got) != 200 || got[0] != "50" || got[199] != "249" {
		t.Fatalf("len %d first %q last %q", len(got), got[0], got[len(got)-1])
	}
	got[0] = "changed"
	if l.Lines()[0] != "50" {
		t.Error("Lines shares memory with the log")
	}
}

func TestOutputNotBlockedByBusyJob(t *testing.T) {
	f := newFixture(t, "sleep", "ui")
	j, err := f.r.Start(context.Background(), []string{"apply"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.r.Cancel(); wait(t, f.r, j.ID, 10*time.Second) }()
	f.r.environ = fakeEnv(t, "token", f.dir)
	out, code, err := f.r.Output(context.Background(), []string{"config", "trust", "--preview"}, 1<<20, 10*time.Second)
	if err != nil || code != 0 {
		t.Fatalf("output while busy: %v code %d", err, code)
	}
	if !strings.Contains(string(out), "token=") {
		t.Errorf("output %q", out)
	}
}

func TestOutputLimitAndTimeout(t *testing.T) {
	f := newFixture(t, "big", "ui")
	out, code, err := f.r.Output(context.Background(), []string{"x"}, 4096, 10*time.Second)
	if err != nil || code != 0 || len(out) != 4096 {
		t.Errorf("len %d code %d err %v", len(out), code, err)
	}
	f.r.environ = fakeEnv(t, "sleep", f.dir)
	start := time.Now()
	_, _, err = f.r.Output(context.Background(), []string{"x"}, 100, 200*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("timeout: %v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("timeout took %s", d)
	}
}

func TestHandoffAttachedIgnoresSIGINT(t *testing.T) {
	f := newFixture(t, "int-parent", "ui")
	tty, err := os.Create(filepath.Join(t.TempDir(), "tty"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tty.Close() }()
	code, err := f.r.Handoff([]string{"config", "trust", "x"}, tty)
	if err != nil || code != 0 {
		t.Fatalf("code %d err %v", code, err)
	}
	data, _ := os.ReadFile(tty.Name())
	if !strings.Contains(string(data), "handed off") {
		t.Errorf("tty got %q", data)
	}
	if got, _ := os.ReadFile(filepath.Join(f.dir, "ran")); string(got) != "config trust x" {
		t.Errorf("argv %q", got)
	}
}

func TestHandoffEnvHasNoNoColor(t *testing.T) {
	f := newFixture(t, "print", "ui", "NO_COLOR=1")
	tty, err := os.Create(filepath.Join(t.TempDir(), "tty"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tty.Close() }()
	if _, err := f.r.Handoff(nil, tty); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(tty.Name())
	env := envOf(strings.Split(string(data), "\n"))
	if _, ok := env["NO_COLOR"]; ok {
		t.Error("NO_COLOR in a handoff")
	}
	if env["CAIRN_ORIGIN"] != "ui" {
		t.Errorf("origin %q", env["CAIRN_ORIGIN"])
	}
}

func TestExecArgvAndEnv(t *testing.T) {
	f := newFixture(t, "print", "ui", "NO_COLOR=1")
	var gotPath string
	var gotArgv, gotEnv []string
	old := execFn
	execFn = func(p string, argv, env []string) error {
		gotPath, gotArgv, gotEnv = p, argv, env
		return errors.New("stub")
	}
	defer func() { execFn = old }()
	if err := f.r.Exec([]string{"open", "proj"}); err == nil || err.Error() != "stub" {
		t.Fatalf("exec: %v", err)
	}
	if gotPath != f.bin.Path || strings.Join(gotArgv, " ") != "cairn open proj" {
		t.Errorf("path %q argv %q", gotPath, gotArgv)
	}
	env := strings.Join(gotEnv, "\n")
	if strings.Contains(env, "NO_COLOR") || !strings.Contains(env, "CAIRN_ORIGIN=ui") {
		t.Errorf("env %q", gotEnv)
	}
}

// shortGraces makes the kill and drain grace periods short for one test.
func shortGraces(r *Runner) {
	r.killGrace, r.drainGrace = 200*time.Millisecond, 200*time.Millisecond
}

// alive reports whether pid still runs (a zombie waiting for init counts
// as gone once reaped, so it is polled for a while).
func alive(pid int) bool {
	for range 100 {
		if syscall.Kill(pid, 0) != nil {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
	return true
}

func (f fixture) leftPID(t *testing.T) int {
	t.Helper()
	data, _ := os.ReadFile(filepath.Join(f.dir, "left.pid"))
	pid, err := strconv.Atoi(string(data))
	if err != nil || pid <= 0 {
		t.Fatalf("no pid recorded: %q", data)
	}
	return pid
}

func TestSplitTokenMasked(t *testing.T) {
	f := newFixture(t, "split-token", "ui")
	j, err := f.r.Start(context.Background(), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	j = wait(t, f.r, j.ID, 10*time.Second)
	if all := strings.Join(j.Lines, "\n"); strings.Contains(all, "p_Ab1") || strings.Contains(all, "Ab1Ab1") || !strings.Contains(all, "tok=") {
		t.Errorf("lines %q", j.Lines)
	}
	out, _, err := f.r.Output(context.Background(), []string{"x"}, 1<<20, 10*time.Second)
	if err != nil || strings.Contains(string(out), "p_Ab1") || strings.Contains(string(out), "\x1b") {
		t.Errorf("output %q err %v", out, err)
	}
}

func TestContextEndInterruptsJob(t *testing.T) {
	f := newFixture(t, "sleep-until-int", "ui")
	ctx, cancel := context.WithCancel(context.Background())
	events, stop := f.r.Subscribe()
	defer stop()
	j, err := f.r.Start(ctx, []string{"apply"})
	if err != nil {
		t.Fatal(err)
	}
	for ev := range events {
		if ev.Line == "ready" {
			break
		}
	}
	cancel()
	if j = wait(t, f.r, j.ID, 10*time.Second); j.Code != 130 || !f.exists("child.int") || !f.exists("grandchild.int") {
		t.Errorf("code %d, SIGINT child %v grandchild %v", j.Code, f.exists("child.int"), f.exists("grandchild.int"))
	}
}

func TestContextEndKillsAfterGrace(t *testing.T) {
	f := newFixture(t, "hold-int", "ui")
	shortGraces(f.r)
	ctx, cancel := context.WithCancel(context.Background())
	events, stop := f.r.Subscribe()
	defer stop()
	j, err := f.r.Start(ctx, []string{"apply"})
	if err != nil {
		t.Fatal(err)
	}
	for ev := range events {
		if ev.Line == "ready" {
			break
		}
	}
	start := time.Now()
	cancel()
	j = wait(t, f.r, j.ID, 10*time.Second)
	if j.Code != 128+int(syscall.SIGKILL) || !f.exists("child.int") {
		t.Errorf("code %d, SIGINT seen %v", j.Code, f.exists("child.int"))
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("kill took %s", d)
	}
}

func TestStragglerInGroupKilled(t *testing.T) {
	f := newFixture(t, "straggler", "ui")
	shortGraces(f.r)
	j, err := f.r.Start(context.Background(), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	if j = wait(t, f.r, j.ID, 5*time.Second); j.Code != 0 || !hasLine(j.Lines, "left one behind") {
		t.Errorf("code %d lines %q", j.Code, j.Lines)
	}
	if pid := f.leftPID(t); alive(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Error("straggler in the job's group survived")
	}
}

func TestOutputStragglerKilled(t *testing.T) {
	f := newFixture(t, "straggler", "ui")
	shortGraces(f.r)
	start := time.Now()
	out, code, err := f.r.Output(context.Background(), []string{"x"}, 1<<20, 10*time.Second)
	if err != nil || code != 0 || !strings.Contains(string(out), "left one behind") {
		t.Errorf("out %q code %d err %v", out, code, err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("output took %s", d)
	}
	if pid := f.leftPID(t); alive(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Error("straggler in the preview's group survived")
	}
}

// A daemon the command starts in its own session (as tmux does for its
// server) is not the job's to kill, even while it holds the output.
func TestSetsidDaemonSurvives(t *testing.T) {
	f := newFixture(t, "daemon", "ui")
	shortGraces(f.r)
	j, err := f.r.Start(context.Background(), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	j = wait(t, f.r, j.ID, 5*time.Second)
	pid := f.leftPID(t)
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if j.Code != 0 {
		t.Errorf("code %d", j.Code)
	}
	if syscall.Kill(pid, 0) != nil {
		t.Error("the daemon was killed")
	}
	_, _, err = f.r.Output(context.Background(), []string{"x"}, 1<<20, 10*time.Second)
	if err != nil {
		t.Errorf("output: %v", err)
	}
	pid2 := f.leftPID(t)
	t.Cleanup(func() { _ = syscall.Kill(pid2, syscall.SIGKILL) })
	if syscall.Kill(pid2, 0) != nil {
		t.Error("the preview's daemon was killed")
	}
}

func readPID(t *testing.T, f fixture, name string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(filepath.Join(f.dir, name)); err == nil {
			if pid, err := strconv.Atoi(string(b)); err == nil {
				return pid
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no %s", name)
	return 0
}

// SignalHandoff reaches the handoff child and what it started in its
// group, and nothing else; SIGKILL ends what ignored the first signal.
func TestSignalHandoffReachesChildTree(t *testing.T) {
	f := newFixture(t, "term-tree", "ui")
	if err := f.r.SignalHandoff(syscall.SIGTERM); !errors.Is(err, ErrNoJob) {
		t.Fatalf("no handoff: %v", err)
	}
	tty, err := os.Create(filepath.Join(t.TempDir(), "tty"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tty.Close() }()
	type result struct {
		code int
		err  error
	}
	done := make(chan result, 1)
	go func() {
		code, err := f.r.Handoff(nil, tty)
		done <- result{code, err}
	}()
	child, gc := readPID(t, f, "child.pid"), readPID(t, f, "gc.pid")
	if err := f.r.SignalHandoff(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waitFile := func(name string) {
		deadline := time.Now().Add(10 * time.Second)
		for !f.exists(name) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if !f.exists(name) {
			t.Fatalf("no %s", name)
		}
	}
	waitFile("gc.gone") // the grandchild ended on SIGTERM
	if err := syscall.Kill(child, 0); err != nil {
		t.Fatalf("the child that ignores SIGTERM is gone: %v", err)
	}
	if err := f.r.SignalHandoff(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	select {
	case res := <-done:
		if res.err != nil || res.code != 128+int(syscall.SIGKILL) {
			t.Fatalf("handoff ended %d %v", res.code, res.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("SIGKILL did not end the handoff")
	}
	if err := syscall.Kill(gc, 0); err == nil {
		t.Fatal("grandchild left")
	}
}
