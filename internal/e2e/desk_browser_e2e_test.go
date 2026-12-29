//go:build e2e

package e2e

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// fakeClaudeDesk speaks claude's stream-json for cairn-desk: each prompt
// gets an init, one text answer and the turn's result. It is the only
// "claude" on the desk's PATH.
const fakeClaudeDesk = `#!/bin/sh
while IFS= read -r line; do
  printf '%s\n' '{"type":"system","subtype":"init","session_id":"e2e-desk-1"}'
  printf '%s\n' '{"type":"assistant","session_id":"e2e-desk-1","message":{"content":[{"type":"text","text":"hello from the fake agent"}]}}'
  printf '%s\n' '{"type":"result","subtype":"success","result":"ok","session_id":"e2e-desk-1"}'
done
`

// TestBrowserDesk: cairn-desk serves the same app as cairn web. In a real
// browser at 1280×800 and 390×844: no tmux parts (no Screen tab, doctor or
// classic pages), a folder added as a project, a conversation started
// from the project and a message answered by a fake claude, the hub join
// form and the settings; every screen audited (testdata/layout_audit.js)
// and none scrolls sideways. CAIRN_WEB_SHOTS=<dir> keeps the screenshots.
func TestBrowserDesk(t *testing.T) {
	if _, err := exec.LookPath("chromium"); err != nil {
		t.Skip("chromium not installed")
	}
	d := startDesk(t, fakeClaudeDesk)
	proj, printed := d.proj, d.url
	c := dialCDP(t, startChromium(t))
	c.call("Page.enable", nil)
	size := func(w, h int, mobile bool) {
		c.call("Emulation.setDeviceMetricsOverride", map[string]any{"width": w, "height": h, "deviceScaleFactor": 1, "mobile": mobile})
	}
	shots := os.Getenv("CAIRN_WEB_SHOTS")
	shot := func(name string) {
		t.Helper()
		time.Sleep(400 * time.Millisecond)
		var found []string
		if err := json.Unmarshal([]byte(c.eval(layoutAudit)), &found); err != nil {
			t.Fatalf("%s: the layout audit: %v", name, err)
		}
		for _, f := range found {
			t.Errorf("%s: %s", name, f)
		}
		if got := c.eval(`document.documentElement.scrollWidth <= innerWidth`); got != "true" {
			t.Errorf("%s: the page scrolls sideways", name)
		}
		if shots == "" {
			return
		}
		var r struct {
			Data string `json:"data"`
		}
		_ = json.Unmarshal(c.call("Page.captureScreenshot", map[string]any{"format": "png"}), &r)
		b, err := base64.StdEncoding.DecodeString(r.Data)
		if err != nil {
			t.Fatal(err)
		}
		writeShotFile(t, filepath.Join(shots, "desk-"+name+".png"), string(b))
	}
	go1 := func(hash, what, ready string) {
		t.Helper()
		c.eval(`location.hash = ` + strconvQuote(hash) + `; "ok"`)
		c.waitEval(what, ready)
	}

	size(1280, 800, false)
	c.call("Page.navigate", map[string]any{"url": printed})
	c.waitEval("the app", `!location.search.includes("t=") && document.readyState === "complete" && !!document.querySelector('.rail .ritem:not(.skelr)')`)
	// The desk's own parts are on, cairn's tmux parts off.
	if got := c.eval(`(() => { const t = document.querySelector('.rail').textContent; return !t.includes('Doctor') && !t.includes('Classic pages') && !t.includes('History') && t.includes('Settings') && t.includes('Hub') })()`); got != "true" {
		t.Errorf("the rail: %s", c.eval(`document.querySelector('.rail').textContent`))
	}
	c.waitEval("the empty home", `[...document.querySelectorAll('button')].some((b) => b.textContent.includes('Add project'))`)
	shot("home-empty-1280x800")

	// Add the folder (the page's own form post), then start claude from the project.
	if got := c.awaitEval(`(async () => { const r = await fetch('/ui/action/project.add', { method: 'POST', body: new URLSearchParams({ csrf: document.querySelector('meta[name="cairn-csrf"]').content, path: ` + strconvQuote(proj) + ` }) }); return String((await r.json()).code) })()`); got != "0" {
		t.Fatalf("project.add = %s", got)
	}
	c.waitEval("the project in the rail", `document.querySelector('.rail').textContent.includes('shop-api')`)
	go1("#/project/shop-api", "the project", `!!document.querySelector('.head') && document.querySelector('.head').textContent.includes('shop-api') && [...document.querySelectorAll('.head button')].some((b) => b.textContent.includes('claude'))`)
	if got := c.eval(`(() => { const t = document.querySelector('.head').textContent; return !t.includes('Plan') && !t.includes('New window') && !t.includes('windows live') })()`); got != "true" {
		t.Errorf("the project head shows tmux parts: %s", c.eval(`document.querySelector('.head').textContent`))
	}
	shot("project-1280x800")
	c.eval(`[...document.querySelectorAll('.head button')].find((b) => b.textContent.includes('claude')).click(); "ok"`)
	c.waitEval("the new conversation's chat", `location.hash.startsWith('#/c/s') && !!document.querySelector('.chat textarea')`)
	if got := c.eval(`!!document.querySelector('.ctabs a[data-t="screen"]')`); got != "false" {
		t.Error("the desk's chat has a Screen tab")
	}
	c.eval(`(() => { const ta = document.querySelector('.chat textarea'); ta.value = 'hi from the browser'; ta.dispatchEvent(new Event('input')); document.querySelector('.composer button[type=submit]').click(); return 'ok' })()`)
	c.waitEval("the fake's answer", `[...document.querySelectorAll('.msg.asst')].some((m) => m.textContent.includes('hello from the fake agent')) && [...document.querySelectorAll('.msg.user')].some((m) => m.textContent.includes('hi from the browser'))`)
	shot("chat-1280x800")
	go1("#/hub", "the hub join form", `[...document.querySelectorAll('button')].some((b) => b.textContent === 'Join')`)
	shot("hub-1280x800")
	go1("#/settings", "the settings", `!!document.querySelector('input[aria-label="Quiet hours"]')`)
	shot("settings-1280x800")
	// Accounts without plan usage (no source) and without cairn's login flow.
	go1("#/accounts", "the accounts", `document.querySelectorAll('tbody tr.row').length >= 2`)
	if got := c.eval(`(() => { const t = document.querySelector('.main').textContent; return !t.includes('Limits') && !t.includes('Add account') && !document.querySelector('.uchip a') })()`); got != "true" {
		t.Errorf("accounts on the desk show usage or cairn's account actions: %s", c.eval(`document.querySelector('.main').textContent`))
	}
	shot("accounts-1280x800")
	go1("#/", "home with the project", `document.querySelector('.main').textContent.includes('shop-api')`)
	shot("home-1280x800")

	size(390, 844, true)
	c.call("Page.reload", nil)
	c.waitEval("the app on a phone", `document.readyState === "complete" && !!document.querySelector('.mbar') && document.querySelector('.main').textContent.includes('shop-api')`)
	shot("home-390x844")
	go1("#/project/shop-api", "the project on a phone", `!!document.querySelector('.head') && document.querySelector('.head').textContent.includes('shop-api')`)
	shot("project-390x844")
	c.eval(`location.hash = '#/conversations/all'; "ok"`)
	c.waitEval("the conversation row", `document.querySelectorAll("tbody tr.row").length > 0`)
	shot("conversations-390x844")
	c.eval(`document.querySelector('tbody tr.row').click(); "ok"`)
	key := ""
	waitFor(t, "a chat", func() bool { key = c.eval(`location.hash.startsWith('#/c/') ? location.hash : ''`); return key != "" })
	c.waitEval("the chat on a phone", `[...document.querySelectorAll('.msg.asst')].some((m) => m.textContent.includes('hello from the fake agent'))`)
	shot("chat-390x844")
	go1("#/hub", "the hub on a phone", `[...document.querySelectorAll('button')].some((b) => b.textContent === 'Join')`)
	shot("hub-390x844")
	go1("#/settings", "the settings on a phone", `!!document.querySelector('input[aria-label="Quiet hours"]')`)
	shot("settings-390x844")
	if strings.Contains(c.eval(`document.body.textContent`), "cairn did not load") {
		t.Error("the app did not boot")
	}
}

func strconvQuote(s string) string { b, _ := json.Marshal(s); return string(b) }

// awaitEval is eval of an expression whose value is a promise: its result.
func (c *cdp) awaitEval(expr string) string {
	c.t.Helper()
	var r struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
	}
	_ = json.Unmarshal(c.call("Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true, "awaitPromise": true}), &r)
	return fmt.Sprint(r.Result.Value)
}

// desk is a cairn-desk run by a test: its temp home, a project folder
// (not yet added), the printed URL and the environment its commands share.
type desk struct {
	home, proj, url string
	env             []string
}

// startDesk runs the built cairn-desk on a free port with a temp HOME and
// XDG dirs; claude on its PATH is the given fake (a script, or a binary
// when it starts with "/").
func startDesk(t *testing.T, claude string) desk {
	t.Helper()
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	proj := filepath.Join(home, "work", "shop-api")
	for _, d := range []string{bin, proj} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if strings.HasPrefix(claude, "/") {
		if err := os.Symlink(claude, filepath.Join(bin, "claude")); err != nil {
			t.Fatal(err)
		}
	} else if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(claude), 0o755); err != nil { //nolint:gosec // a fake command must be executable
		t.Fatal(err)
	}
	// Only the fake tools and the system's own commands: never a real claude.
	env := []string{"PATH=" + bin + string(os.PathListSeparator) + "/usr/bin:/bin", "HOME=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "XDG_STATE_HOME=" + filepath.Join(home, "state"),
		"XDG_DATA_HOME=" + filepath.Join(home, "data"), "XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
		"XDG_RUNTIME_DIR=" + filepath.Join(home, "run")}
	srv := exec.Command(deskPath, "--no-browser", "--port", "0")
	srv.Env, srv.Dir = env, home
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
			_ = srv.Process.Kill()
		}
	})
	line, _ := bufio.NewReader(stdout).ReadString('\n')
	printed := regexp.MustCompile(`http://127\.0\.0\.1:\d+/\?t=[0-9a-f]+`).FindString(line)
	if printed == "" {
		t.Fatalf("cairn-desk printed %q", line)
	}
	return desk{home: home, proj: proj, url: printed, env: env}
}
