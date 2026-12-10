package web

import (
	"bufio"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/view"
)

// startJob previews and confirms ws.up (whose run the fake does as its
// run file says) and returns the job page's path.
func startJob(t *testing.T, l *live) string {
	t.Helper()
	form, _ := l.preview(t, "ws.up", "")
	resp, body := l.post(t, "/actions/ws.up", form)
	return jobOf(t, resp, body)
}

// TestJobPageShowsOutputAndWord: the job page shows the exact command,
// its output and the exit word; ?frag=job is its live fragment.
func TestJobPageShowsOutputAndWord(t *testing.T) {
	f := newFakeCLI(t)
	l := startActions(t, Options{}, dataFake(), f)
	job := startJob(t, l)
	body := l.waitJob(t, job)
	for _, want := range []string{esc("cairn up"), "ran: up", ">done<"} {
		if !strings.Contains(body, want) {
			t.Errorf("job page lacks %q:\n%s", want, body)
		}
	}
	resp, frag := l.get(t, job+"?frag=job")
	if resp.StatusCode != http.StatusOK || strings.Contains(frag, "<html") || !strings.Contains(frag, `id="main"`) || !strings.Contains(frag, "ran: up") {
		t.Fatalf("fragment: %d\n%s", resp.StatusCode, frag)
	}
	for _, p := range []string{"/jobs/99", "/jobs/0", "/jobs/01", "/jobs/x", "/jobs/-1", "/jobs/1/x", "/jobs/99999999999999999999"} {
		if resp, _ := l.get(t, p); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d", p, resp.StatusCode)
		}
	}
	// GET never cancels.
	if resp, _ := l.get(t, job+"/cancel"); resp.StatusCode == http.StatusSeeOther || resp.StatusCode == http.StatusOK {
		t.Errorf("GET cancel: %d", resp.StatusCode)
	}
}

// TestJobOutputRedacted: a secret or an escape in a job's output never
// reaches the job page.
func TestJobOutputRedacted(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "run", "token")
	l := startActions(t, Options{}, dataFake(), f)
	body := l.waitJob(t, startJob(t, l))
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	if strings.Contains(body, tok) || strings.Contains(body, "Ab1Ab1Ab1") || strings.Contains(body, "\x1b") || !strings.Contains(body, "token=") ||
		!strings.Contains(body, "red plain") {
		t.Fatalf("job output:\n%s", body)
	}
}

// TestJobCancelSIGINT: cancel sends SIGINT to the job's process group; the
// CLI finishes its step and the job ends interrupted.
func TestJobCancelSIGINT(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "run", "wait-int")
	l := startActions(t, Options{}, dataFake(), f)
	job := startJob(t, l)
	f.waitFile(t, "ready")
	_, body := l.get(t, job)
	if !strings.Contains(body, `action="`+job+`/cancel"`) || !strings.Contains(body, view.WebJobCancel) || !strings.Contains(body, view.WebJobRunning) {
		t.Fatalf("running job page:\n%s", body)
	}
	resp, rb := l.post(t, job+"/cancel", nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != job {
		t.Fatalf("cancel: %d %q\n%s", resp.StatusCode, resp.Header.Get("Location"), rb)
	}
	body = l.waitJob(t, job)
	if _, err := os.Stat(filepath.Join(f.dir, "int")); err != nil || !strings.Contains(body, ">interrupted<") ||
		!strings.Contains(body, "stopped after this step") || strings.Contains(body, view.WebJobCancel) {
		t.Fatalf("after cancel (%v):\n%s", err, body)
	}
	// Cancelling an ended job changes nothing.
	if resp, _ := l.post(t, job+"/cancel", nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("second cancel: %d", resp.StatusCode)
	}
	if resp, _ := l.post(t, "/jobs/99/cancel", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cancel of no job: %d", resp.StatusCode)
	}
}

// TestTwoActionsBusy (Review Focus 3): one job at a time per server: a
// second confirmation while one runs is refused with "busy: <command>";
// previews still work (they are reads).
func TestTwoActionsBusy(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "run", "wait-int")
	f.write(t, "preview", planPreview)
	l := startActions(t, Options{}, dataFake(), f)
	job := startJob(t, l)
	f.waitFile(t, "ready")
	form, _ := l.preview(t, "ws.apply", "project=api")
	resp, body := l.post(t, "/actions/ws.apply", form)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, esc("busy: cairn up")) {
		t.Fatalf("second action: %d\n%s", resp.StatusCode, body)
	}
	if runs := f.runs(); len(runs) != 1 || runs[0] != "up" {
		t.Fatalf("ran %q", runs)
	}
	if resp, _ := l.post(t, job+"/cancel", nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("cancel: %d", resp.StatusCode)
	}
	l.waitJob(t, job)
	// Once it ended, the next one runs (after a new preview).
	form, _ = l.preview(t, "ws.apply", "project=api")
	f.write(t, "run", "ok")
	l.waitJob(t, l.confirm(t, "ws.apply", form))
}

// TestJobEventsOnSSE: a job's progress is announced on /events as
// "event: job" with its number only; the page fetches the rest.
func TestJobEventsOnSSE(t *testing.T) {
	f := newFakeCLI(t)
	l := startActions(t, Options{}, dataFake(), f)
	req, err := http.NewRequest(http.MethodGet, "http://"+l.addr+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range l.cookie() {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	lines := make(chan string, 64)
	go func() {
		r := bufio.NewReader(resp.Body)
		for {
			s, err := r.ReadString('\n')
			if err != nil {
				close(lines)
				return
			}
			lines <- s
		}
	}()
	job := startJob(t, l)
	n := strings.TrimPrefix(job, "/jobs/")
	deadline := time.After(10 * time.Second)
	for prev := ""; ; {
		select {
		case s, ok := <-lines:
			if !ok {
				t.Fatal("stream ended")
			}
			if prev == "event: job\n" {
				if s != "data: "+n+"\n" {
					t.Fatalf("job event data %q", s)
				}
				return
			}
			prev = s
		case <-deadline:
			t.Fatal("no job event")
		}
	}
}

// hubFixture is a temp home with a hub whose hook for claude runs code: it
// is untrusted, so config apply --yes skips it and exits 4.
func hubFixture(t *testing.T, home string) {
	t.Helper()
	hub := filepath.Join(home, "config", "cairn", "hub")
	for _, d := range []string{hub, filepath.Join(home, ".claude")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const toml = "version = 1\n[hook.claude.notify]\nevent = \"Notification\"\ncommand = [\"notify-send\", \"claude needs you\"]\n\n" +
		"[setting.claude]\nmodel = \"opus\"\n"
	if err := os.WriteFile(filepath.Join(hub, "hub.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestConfigApplyYesPartlyDone: the real CLI behind the web: --yes never
// approves an executable item, so the job ends "partly done" and its
// output names the trust command.
func TestConfigApplyYesPartlyDone(t *testing.T) {
	f := newChildCLI(t, "cli", nil)
	home := f.dir
	hubFixture(t, home)
	l := startActions(t, Options{}, dataFake(), f)
	form, body := l.preview(t, "config.apply", "")
	if !strings.Contains(body, "notify-send") {
		t.Fatalf("preview lacks the hook:\n%s", body)
	}
	body = l.waitJob(t, l.confirm(t, "config.apply", form))
	if !strings.Contains(body, ">partly done<") || !strings.Contains(body, "cairn config trust") {
		t.Fatalf("job:\n%s", body)
	}
	settings, _ := os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
	if strings.Contains(string(settings), "notify-send") || !strings.Contains(string(settings), "opus") {
		t.Fatalf("settings.json:\n%s", settings)
	}
	if _, err := os.Stat(filepath.Join(home, "state", "cairn", "confighub", "trust.json")); err == nil {
		t.Fatal("trust.json written from the web")
	}
	// History records the web as the origin.
	hist, _ := os.ReadFile(filepath.Join(home, "state", "cairn", "history.jsonl"))
	if !strings.Contains(string(hist), `"origin":"web"`) {
		t.Fatalf("history:\n%s", hist)
	}
}

// TestConcurrentWebAndCLIApplyLocks (Review Focus 3): a CLI writer holds
// the confighub lock (in another process) while the web applies: the
// CLI's lock decides, and the web job fails with the CLI's busy sentence.
func TestConcurrentWebAndCLIApplyLocks(t *testing.T) {
	f := newChildCLI(t, "cli", []string{"WEB_CLI_LOCKWAIT=300ms"})
	home := f.dir
	hubFixture(t, home)
	l := startActions(t, Options{}, dataFake(), f)
	form, _ := l.preview(t, "config.apply", "")

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	holder := exec.Command(self)
	holder.Env = append(childEnv(t, home), "CAIRN_WEB_CHILD=flock",
		"WEB_FAKE_LOCK="+filepath.Join(home, "state", "cairn", "confighub", "lock"))
	stdin, err := holder.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := holder.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = holder.Wait() })
	if l, _ := bufio.NewReader(out).ReadString('\n'); l != "locked\n" {
		t.Fatalf("holder: %q", l)
	}
	go func() { _, _ = io.Copy(io.Discard, out) }()

	body := l.waitJob(t, l.confirm(t, "config.apply", form))
	if !strings.Contains(body, ">failed<") || !strings.Contains(body, esc("busy: another cairn config command is writing; try again")) {
		t.Fatalf("job:\n%s", body)
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".claude", "settings.json")); strings.Contains(string(b), "opus") {
		t.Fatal("written while the lock was held")
	}
	// The lock released, the same apply goes through.
	_ = stdin.Close()
	_ = holder.Wait()
	form, _ = l.preview(t, "config.apply", "")
	body = l.waitJob(t, l.confirm(t, "config.apply", form))
	if !strings.Contains(body, ">partly done<") {
		t.Fatalf("after release:\n%s", body)
	}
}
