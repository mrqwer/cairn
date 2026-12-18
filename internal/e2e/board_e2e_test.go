//go:build e2e

package e2e

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestBoardCLIAndBrowser: the project board end to end. The CLI adds,
// starts, finishes and removes tasks, cairn undo brings one back; then on
// a phone-sized page the project's Board tab shows them, Done and the add
// field run cairn todo, and the notes editor saves through cairn note
// --stdin.
func TestBoardCLIAndBrowser(t *testing.T) {
	before, hadDefault := defaultSessions()
	e := newEnv(t)
	e.cairn("project", "add", "demo", "--root", e.root, "--template", "shell")
	e.cairn("todo", "add", "-p", "demo", "write the docs")
	e.cairn("todo", "add", "-p", "demo", "<b>fix</b> login")
	e.cairn("todo", "add", "-p", "demo", "drop me")
	e.cairn("todo", "start", "demo/1")
	e.cairn("todo", "rm", "demo/3")
	e.cairn("undo")
	if out := e.cairn("todo", "ls", "demo"); !strings.Contains(out, "#3    todo   drop me") || !strings.Contains(out, "#1    doing  write the docs") {
		t.Fatalf("todo ls after undo:\n%s", out)
	}
	e.cairn("todo", "rm", "demo/3")
	e.cairn("note", "demo", "--append", "# demo")
	if _, err := exec.LookPath("chromium"); err != nil {
		assertDefaultUntouched(t, before, hadDefault)
		t.Skip("chromium not installed: the browser part is skipped")
	}

	srv := exec.Command(binPath, "web", "--no-open", "--port", "0")
	srv.Env, srv.Dir = e.environ(), e.home
	stdout, err := srv.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- srv.Wait() }()
	t.Cleanup(func() {
		_ = srv.Process.Signal(os.Interrupt)
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
		}
	})
	line, _ := bufio.NewReader(stdout).ReadString('\n')
	printed := tokenURL(t, e.environ(), e.home, strings.TrimSpace(line))

	c := dialCDP(t, startChromium(t))
	c.call("Page.enable", nil)
	c.call("Emulation.setDeviceMetricsOverride", map[string]any{"width": 390, "height": 844, "deviceScaleFactor": 1, "mobile": true})
	c.call("Page.navigate", map[string]any{"url": printed})
	c.waitEval("the app", `!location.search.includes("t=") && document.readyState === "complete" && !!document.querySelector('.mbar')`)
	c.eval(`window.__errs = []; addEventListener('error', (e) => __errs.push(String(e.message))); "ok"`)
	// The home row counts the open tasks.
	c.waitEval("the open-task chip", `[...document.querySelectorAll('.pname .pill')].some((p) => p.textContent.trim() === '2')`)
	c.eval(`location.hash = '#/project/demo/board'; "ok"`)
	c.waitEval("the board", `[...document.querySelectorAll('.task .tt')].map((t) => t.textContent).join('|') === 'write the docs|<b>fix</b> login'`)
	if got := c.eval(`!!document.querySelector('.task b') || document.querySelector('pre.notes').textContent`); got != "# demo\n" {
		t.Errorf("markup rendered or notes wrong: %q", got)
	}
	// The layout audit (testdata/layout_audit.js) finds nothing, and no
	// sideways scroll at 390 px.
	var found []string
	if err := json.Unmarshal([]byte(c.eval(layoutAudit)), &found); err != nil {
		t.Fatalf("the layout audit: %v", err)
	}
	for _, f := range found {
		t.Errorf("board at 390 px: %s", f)
	}
	if got := c.eval(`document.documentElement.scrollWidth <= innerWidth`); got != "true" {
		t.Errorf("the board scrolls sideways at 390 px")
	}
	if shots := os.Getenv("CAIRN_WEB_SHOTS"); shots != "" {
		var r struct {
			Data string `json:"data"`
		}
		_ = json.Unmarshal(c.call("Page.captureScreenshot", map[string]any{"format": "png"}), &r)
		b, err := base64.StdEncoding.DecodeString(r.Data)
		if err != nil {
			t.Fatal(err)
		}
		writeShotFile(t, filepath.Join(shots, "board-390x844.png"), string(b))
	}
	// Done on the task in progress runs cairn todo done demo/1.
	c.eval(`[...document.querySelectorAll('.task.doing button')].find((b) => b.textContent.trim() === 'Done').click(); "ok"`)
	c.waitEval("the task done", `[...document.querySelectorAll('.task.done .tt')].some((t) => t.textContent === 'write the docs')`)
	// The add field runs cairn todo add demo -- <title>.
	c.eval(`(() => { const i = document.querySelector('.board input[aria-label="add a task"]'); i.value = '-ship it'; i.dispatchEvent(new Event('input')); i.form.requestSubmit(); return "ok" })()`)
	c.waitEval("the new task", `[...document.querySelectorAll('.task.todo .tt')].some((t) => t.textContent === '-ship it')`)
	// The notes editor saves through cairn note demo --stdin.
	c.eval(`[...document.querySelectorAll('.board .card button')].find((b) => b.textContent.trim() === 'Edit').click(); "ok"`)
	c.waitEval("the notes editor", `!!document.querySelector('textarea.notesed')`)
	c.eval(`(() => { const ta = document.querySelector('textarea.notesed'); ta.value = '# demo\n- pool size 8\n'; ta.dispatchEvent(new Event('input'));
		[...ta.closest('.card').querySelectorAll('button')].find((b) => b.textContent.trim() === 'Save').click(); return "ok" })()`)
	c.waitEval("the saved notes", `!document.querySelector('textarea.notesed') && document.querySelector('pre.notes').textContent === '# demo\n- pool size 8\n'`)
	if out := e.cairn("note", "demo", "--print"); out != "# demo\n- pool size 8\n" {
		t.Errorf("notes on disk: %q", out)
	}
	// Russian notes past the old 64 KiB form cap (~39 KiB of UTF-8, ~117
	// KiB URL-encoded) save from the phone.
	c.eval(`[...document.querySelectorAll('.board .card button')].find((b) => b.textContent.trim() === 'Edit').click(); "ok"`)
	c.waitEval("the notes editor again", `!!document.querySelector('textarea.notesed')`)
	ru := strings.Repeat("Заметка про пул\n", 1400)
	c.eval(`(() => { const ta = document.querySelector('textarea.notesed'); ta.value = 'Заметка про пул\n'.repeat(1400); ta.dispatchEvent(new Event('input'));
		[...ta.closest('.card').querySelectorAll('button')].find((b) => b.textContent.trim() === 'Save').click(); return "ok" })()`)
	c.waitEval("the Russian notes saved", `!document.querySelector('textarea.notesed') && document.querySelector('pre.notes').textContent.length === `+strconv.Itoa(len([]rune(ru))))
	if out := e.cairn("note", "demo", "--print"); out != ru {
		t.Errorf("Russian notes on disk: %d bytes", len(out))
	}
	// Notes changed elsewhere while the editor is open: Save overwrites
	// nothing, says so and keeps the draft.
	c.eval(`[...document.querySelectorAll('.board .card button')].find((b) => b.textContent.trim() === 'Edit').click(); "ok"`)
	c.waitEval("the notes editor a third time", `!!document.querySelector('textarea.notesed')`)
	e.cairn("note", "demo", "--append", "from the terminal")
	c.eval(`(() => { const ta = document.querySelector('textarea.notesed'); ta.value = 'my draft'; ta.dispatchEvent(new Event('input'));
		[...ta.closest('.card').querySelectorAll('button')].find((b) => b.textContent.trim() === 'Save').click(); return "ok" })()`)
	c.waitEval("the stale warning", `!!document.querySelector('.board [role=alert]') && document.querySelector('textarea.notesed').value === 'my draft'`)
	if out := e.cairn("note", "demo", "--print"); out != ru+"from the terminal\n" {
		t.Errorf("a stale save wrote: %d bytes", len(out))
	}
	c.eval(`[...document.querySelectorAll('.board .card button')].find((b) => b.textContent.trim() === 'Cancel').click(); "ok"`)
	if out := e.cairn("todo", "ls", "demo", "--all"); !strings.Contains(out, "done   write the docs") || !strings.Contains(out, "todo   -ship it") {
		t.Errorf("todo ls after the page:\n%s", out)
	}
	if errs := c.eval(`JSON.stringify(__errs)`); errs != "[]" {
		t.Errorf("page errors: %s", errs)
	}
	assertDefaultUntouched(t, before, hadDefault)
}
