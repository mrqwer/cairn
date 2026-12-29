//go:build e2e

package e2e

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A real browser against cairn web: headless chromium with a throwaway
// profile, driven over the DevTools protocol by a minimal WebSocket
// client (standard library only). It clicks "Run it" on a plan action
// as a user does, which is what Go clients setting Origin by hand never
// tested: the browser decides which Origin a form POST carries.

// cdp is one DevTools page session.
type cdp struct {
	t    *testing.T
	conn net.Conn
	r    *bufio.Reader
	id   int
}

func dialCDP(t *testing.T, wsURL string) *cdp {
	t.Helper()
	u, err := url.Parse(wsURL)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.DialTimeout("tcp", u.Host, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	k := make([]byte, 16)
	_, _ = rand.Read(k)
	fmt.Fprintf(conn, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"+
		"Sec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", u.RequestURI(), u.Host, base64.StdEncoding.EncodeToString(k))
	r := bufio.NewReader(conn)
	resp, err := http.ReadResponse(r, nil)
	if err != nil || resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("websocket upgrade: %v %v", resp, err)
	}
	return &cdp{t: t, conn: conn, r: r}
}

// send writes one masked text frame.
func (c *cdp) send(b []byte) {
	hdr := []byte{0x81}
	switch n := len(b); {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n < 1<<16:
		hdr = append(hdr, 0x80|126, byte(n>>8), byte(n))
	default:
		hdr = append(hdr, 0x80|127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	mask := make([]byte, 4)
	_, _ = rand.Read(mask)
	hdr = append(hdr, mask...)
	p := make([]byte, len(b))
	for i := range b {
		p[i] = b[i] ^ mask[i%4]
	}
	if _, err := c.conn.Write(append(hdr, p...)); err != nil {
		c.t.Fatal(err)
	}
}

// recv reads one whole (unmasked, possibly fragmented) message.
func (c *cdp) recv() []byte {
	var msg []byte
	for {
		h := make([]byte, 2)
		if _, err := io.ReadFull(c.r, h); err != nil {
			c.t.Fatal(err)
		}
		n := uint64(h[1] & 0x7f)
		switch n {
		case 126:
			b := make([]byte, 2)
			_, _ = io.ReadFull(c.r, b)
			n = uint64(binary.BigEndian.Uint16(b))
		case 127:
			b := make([]byte, 8)
			_, _ = io.ReadFull(c.r, b)
			n = binary.BigEndian.Uint64(b)
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(c.r, p); err != nil {
			c.t.Fatal(err)
		}
		msg = append(msg, p...)
		if h[0]&0x80 != 0 {
			return msg
		}
	}
}

// call sends a command and returns its result, skipping events.
func (c *cdp) call(method string, params map[string]any) json.RawMessage {
	c.t.Helper()
	c.id++
	b, _ := json.Marshal(map[string]any{"id": c.id, "method": method, "params": params})
	_ = c.conn.SetDeadline(time.Now().Add(30 * time.Second))
	c.send(b)
	for {
		var m struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct{ Message string }
		}
		if err := json.Unmarshal(c.recv(), &m); err != nil {
			c.t.Fatal(err)
		}
		if m.ID != c.id {
			continue
		}
		if m.Error != nil {
			c.t.Fatalf("%s: %s", method, m.Error.Message)
		}
		return m.Result
	}
}

// eval is the string value of a JavaScript expression in the page.
func (c *cdp) eval(expr string) string {
	c.t.Helper()
	var r struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
	}
	_ = json.Unmarshal(c.call("Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true}), &r)
	return fmt.Sprint(r.Result.Value)
}

// waitEval polls expr until it is "true".
func (c *cdp) waitEval(what, expr string) {
	c.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if c.eval(expr) == "true" {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	c.t.Fatalf("timed out waiting for %s; page %s:\n%s", what, c.eval("location.href"), c.eval("document.body ? document.body.innerText : ''"))
}

// startChromium runs headless chromium on a throwaway profile and
// returns the WebSocket URL of its page.
func startChromium(t *testing.T) string {
	t.Helper()
	bin, err := exec.LookPath("chromium")
	if err != nil {
		t.Skip("chromium not installed")
	}
	// Ubuntu ships chromium as a snap, whose confinement refuses a profile
	// outside ~/snap: it never writes DevToolsActivePort here.
	real, _ := filepath.EvalSymlinks(bin)
	head := make([]byte, 4096) // a wrapper script's start, not the whole binary
	if f, err := os.Open(real); err == nil {
		n, _ := f.Read(head)
		head = head[:n]
		_ = f.Close()
	}
	if strings.HasPrefix(bin, "/snap/") || strings.HasPrefix(real, "/snap/") || real == "/usr/bin/snap" ||
		(bytes.HasPrefix(head, []byte("#!")) && bytes.Contains(head, []byte("snap"))) {
		t.Skip("chromium is a snap: its confinement refuses a temporary profile")
	}
	prof := t.TempDir()
	c := exec.Command(bin, "--headless=new", "--remote-debugging-port=0", "--user-data-dir="+prof, "--no-first-run",
		"--no-default-browser-check", "--disable-extensions", "--disable-sync", "--disable-background-networking", "about:blank")
	// Its own process group, killed whole (a renderer left behind writes
	// into the profile while it is removed), and its temporary socket
	// directories inside the profile, removed with it.
	if os.Getenv("CI") != "" {
		// CI runners (Ubuntu 24.04+) forbid the unprivileged user
		// namespaces chromium's sandbox needs; the page is a local test page.
		c.Args = append(c.Args[:1], append([]string{"--no-sandbox"}, c.Args[1:]...)...)
	}
	var stderr bytes.Buffer
	c.Stderr = &stderr
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("chromium stderr:\n%s", stderr.String())
		}
	})
	c.Env = append(os.Environ(), "HOME="+prof, "TMPDIR="+prof)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = c.Wait(); close(done) }()
	t.Cleanup(func() {
		_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		<-done
		time.Sleep(100 * time.Millisecond) // the group's other processes exit
	})
	// A chromium that never opens its DevTools port did not start here
	// (a confined or sandbox-less runner): that says nothing about cairn.
	var port string
	for deadline := time.Now().Add(15 * time.Second); port == ""; time.Sleep(50 * time.Millisecond) {
		if b, err := os.ReadFile(filepath.Join(prof, "DevToolsActivePort")); err == nil {
			port = strings.SplitN(string(b), "\n", 2)[0]
		}
		if port == "" && time.Now().After(deadline) {
			t.Skipf("chromium (%s) did not open its DevTools port in 15 s; stderr: %q", bin, stderr.String())
		}
	}
	var targets []struct {
		Type string `json:"type"`
		WS   string `json:"webSocketDebuggerUrl"`
	}
	waitFor(t, "chromium's page target", func() bool {
		resp, err := http.Get("http://127.0.0.1:" + port + "/json/list")
		if err != nil {
			return false
		}
		defer func() { _ = resp.Body.Close() }()
		if json.NewDecoder(resp.Body).Decode(&targets) != nil {
			return false
		}
		for _, tg := range targets {
			if tg.Type == "page" {
				return true
			}
		}
		return false
	})
	for _, tg := range targets {
		if tg.Type == "page" {
			return tg.WS
		}
	}
	t.Fatal(errors.New("no page target"))
	return ""
}

// TestBrowserRunsAPlanAction: in a real browser, open the printed URL,
// preview "apply demo", click "Run it" and land on the finished job.
func TestBrowserRunsAPlanAction(t *testing.T) {
	if _, err := exec.LookPath("chromium"); err != nil {
		t.Skip("chromium not installed")
	}
	before, hadDefault := defaultSessions()
	e := newEnv(t)
	e.cairn("project", "add", "demo", "--root", e.root, "--template", "shell")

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
	u, err := url.Parse(printed)
	if err != nil || u.Host == "" {
		t.Fatalf("printed %q", printed)
	}
	base := "http://" + u.Host

	c := dialCDP(t, startChromium(t))
	c.call("Page.enable", nil)
	c.call("Page.navigate", map[string]any{"url": printed})
	c.waitEval("the app", `!location.search.includes("t=") && document.readyState === "complete" && document.querySelectorAll("tbody tr.row").length > 0`)
	c.call("Page.navigate", map[string]any{"url": base + "/actions/ws.apply?project=demo"})
	c.waitEval("the preview", `[...document.querySelectorAll("button")].some(b => b.textContent.trim() === "Run it")`)
	c.eval(`[...document.querySelectorAll("button")].find(b => b.textContent.trim() === "Run it").click(); "ok"`)
	c.waitEval("the job page", `/^\/jobs\/[1-9][0-9]*$/.test(location.pathname)`)
	c.waitEval("the job to finish", `document.readyState === "complete" && !document.querySelector('[data-running="1"]') && /Job [0-9]+ done/.test(document.body.innerText) && document.body.innerText.includes("ok demo")`)
	// The app: the same plan from the project's Plan button, its command
	// shown in the Commands panel (with the server's --socket, so a copied
	// line acts on the same tmux), its POST accepted from the page itself.
	c.call("Page.navigate", map[string]any{"url": base + "/#/project/demo"})
	c.waitEval("the app's project", `[...document.querySelectorAll(".head .btn")].some(b => b.textContent.startsWith("Plan"))`)
	c.eval(`[...document.querySelectorAll(".head .btn")].find(b => b.textContent.startsWith("Plan")).click(); "ok"`)
	c.waitEval("the plan in the Commands panel", `[...document.querySelectorAll(".task.done")].some(r => /\$ cairn --socket \S+ sync demo --plan/.test(r.textContent)) && document.querySelector(".dock .out").textContent.includes("exit 0")`)
	// Esc closes a dialog without an error (it used to throw after
	// closing); the rail and the g jumps come from the screens (screens.js).
	key := func(k string) {
		c.eval(`document.body.dispatchEvent(new KeyboardEvent('keydown', {key: ` + jsString(k) + `, bubbles: true})); "ok"`)
	}
	c.eval(`window.__errs = []; addEventListener('error', (e) => __errs.push(String(e.message))); "ok"`)
	key("?")
	c.waitEval("the help", `!!document.querySelector('.modal')`)
	key("Escape")
	c.waitEval("the help to close", `!document.querySelector('.modal')`)
	if errs := c.eval(`JSON.stringify(__errs)`); errs != "[]" {
		t.Errorf("Esc on a dialog: %s", errs)
	}
	if rail, want := c.eval(`[...document.querySelectorAll('.rail .ritem:not(.pj) .name')].map((n) => n.textContent).join(',')`), screenRail(t); rail != want {
		t.Errorf("rail: %s, want %s", rail, want)
	}
	key("g")
	key("u")
	c.waitEval("g u to the accounts", `location.hash === '#/accounts'`)
	// The server goes away: the page says so and keeps trying.
	_ = srv.Process.Signal(os.Interrupt)
	c.waitEval("the reconnecting part", `[...document.querySelectorAll(".top .part")].some(p => p.textContent.includes("reconnecting"))`)
	assertDefaultUntouched(t, before, hadDefault)
}

// screenRail is the rail the app draws (projects aside), from the screens
// in internal/webui/static/js/screens.js: the "top" items, then the
// "system" ones, each by its order, then the built-in Doctor and Classic
// pages. cairn web's caps turn every module on but the desk's own.
func screenRail(t *testing.T) string {
	t.Helper()
	dir := filepath.Join("..", "webui", "static", "js")
	list, err := os.ReadFile(filepath.Join(dir, "screens.js"))
	if err != nil {
		t.Fatal(err)
	}
	type item struct {
		label, section string
		order          int
	}
	var items []item
	railRE := regexp.MustCompile(`\brail: \{ label: '([^']+)', icon: '[^']*', order: (\d+), section: '(top|system)'`)
	for _, m := range regexp.MustCompile(`export \{ default as \w+ \} from '\./([\w.-]+)'`).FindAllStringSubmatch(string(list), -1) {
		src, err := os.ReadFile(filepath.Join(dir, m[1]))
		if err != nil {
			t.Fatal(err)
		}
		if r := railRE.FindStringSubmatch(string(src)); r != nil && !strings.Contains(string(src), "section: '"+r[3]+"', module: 'desk'") {
			var o int
			_, _ = fmt.Sscan(r[2], &o)
			items = append(items, item{r[1], r[3], o})
		}
	}
	if len(items) < 4 {
		t.Fatalf("screens.js: %d rail items, want at least home, conversations, accounts, history", len(items))
	}
	slices.SortStableFunc(items, func(a, b item) int {
		if a.section != b.section {
			return strings.Compare(b.section, a.section) // top before system
		}
		return a.order - b.order
	})
	var names []string
	for _, it := range items {
		names = append(names, it.label)
	}
	return strings.Join(append(names, "Doctor", "Classic pages"), ",")
}

// chattyScript is a fake tool for the chat: it writes a claude transcript
// where the history locator finds it, shows claude's input box and
// waits; the terminal echoes whatever is pasted into its pane.
const chattyScript = `#!/bin/sh
d=CHATTY_DIR
mkdir -p "$HOME/chat"
for a; do id=$a; done
cp "$d/t.jsonl" "$HOME/chat/$id.jsonl"
cat "$d/input.txt"
: > "$d/shown"
sleep 600
`

// TestBrowserChatSend: on a phone-sized page, #/c/<id> shows the
// conversation's history as bubbles; two lines typed in the composer and
// sent reach the conversation's pane. With CAIRN_WEB_SHOTS set it saves
// the chat at 390×844 and 1280×800 there.
func TestBrowserChatSend(t *testing.T) {
	if _, err := exec.LookPath("chromium"); err != nil {
		t.Skip("chromium not installed")
	}
	before, hadDefault := defaultSessions()
	e := newEnv(t)
	d := t.TempDir()
	for name, src := range map[string]string{"input.txt": filepath.Join("..", "agents", "approval", "testdata", "claude_input.txt"),
		"t.jsonl": filepath.Join("..", "agents", "index", "testdata", "history", "claude.jsonl")} {
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tool := filepath.Join(d, "chatty")
	if err := os.WriteFile(tool, []byte(strings.Replace(chattyScript, `d=CHATTY_DIR`, `d='`+d+`'`, 1)), 0o755); err != nil { //nolint:gosec // test executable
		t.Fatal(err)
	}
	claude, err := os.ReadFile(filepath.Join("..", "agents", "adapter", "builtin", "claude.toml"))
	if err != nil {
		t.Fatal(err)
	}
	approvalTable := string(claude[strings.Index(string(claude), "[approval]"):])
	approvalTable = approvalTable[:strings.Index(approvalTable, "\n# Several")]
	writeShotFile(t, filepath.Join(e.home, "config/cairn/tools/chatty.toml"), `name = "chatty"
binary = "chatty"

[capabilities]
preassign_id = true
resume_by_id = true
hooks = "settings-file"

[commands]
start = ["`+tool+`", "{id}"]
resume = ["`+tool+`", "{native_id}"]

[history]
locator = "~/chat/{native_id}.jsonl"
parser = "claude-jsonl@1"

[hooks]
flag = "--settings"
format = "claude-settings@1"

[hooks.events]
PreToolUse = "tool"
Notification = "waiting"
Stop = "idle"

`+approvalTable+"\n")
	e.cairn("project", "add", "demo", "--root", e.root)
	e.cairn("up")
	e.cairn("agents", "new", "chatty", "--project", "demo", "--name", "phone", "--now")
	waitFor(t, "the input box", func() bool { _, err := os.Stat(filepath.Join(d, "shown")); return err == nil })
	var id string
	for _, l := range strings.Split(e.cairn("agents", "ls", "--ids"), "\n") {
		if f := strings.Fields(l); len(f) > 2 && f[1] == "phone" {
			id = f[0]
		}
	}
	if id == "" {
		t.Fatal("no conversation phone")
	}
	if out, err := e.cmd("sh", "-c", `printf '{}' | "$0" event --conversation "$1" --kind idle --stdin-json`, binPath, id); err != nil {
		t.Fatalf("event: %v %s", err, out)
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
	size := func(w, h int, mobile bool) {
		c.call("Emulation.setDeviceMetricsOverride", map[string]any{"width": w, "height": h, "deviceScaleFactor": 1, "mobile": mobile})
	}
	shots := os.Getenv("CAIRN_WEB_SHOTS")
	// shot audits the layout (testdata/layout_audit.js) and saves the page.
	shot := func(name string) {
		time.Sleep(400 * time.Millisecond)
		var found []string
		if err := json.Unmarshal([]byte(c.eval(layoutAudit)), &found); err != nil {
			t.Fatalf("%s: the layout audit: %v", name, err)
		}
		for _, f := range found {
			t.Errorf("%s: %s", name, f)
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
		writeShotFile(t, filepath.Join(shots, name+".png"), string(b))
	}
	size(390, 844, true)
	c.call("Page.navigate", map[string]any{"url": printed})
	c.waitEval("the app", `!location.search.includes("t=") && document.readyState === "complete" && !!document.querySelector('.mbar')`)
	// A conversation row on a phone opens its chat.
	c.eval(`location.hash = '#/conversations/all'; "ok"`)
	c.waitEval("the conversation row", `document.querySelectorAll("tbody tr.row").length > 0`)
	// A phone row: the label in view, no sideways scroll, a 44 px target.
	if got := c.eval(`(() => { const w = document.querySelector('.listwrap'), r = document.querySelector('tbody tr.row'), l = r.querySelector('.lab').getBoundingClientRect();
		return w.scrollWidth <= w.clientWidth && document.documentElement.scrollWidth <= innerWidth && r.getBoundingClientRect().height >= 44 && l.width > 0 && l.right <= innerWidth })()`); got != "true" {
		t.Errorf("the conversations list at 390 px scrolls sideways or hides the label")
	}
	shot("conversations-390x844")
	c.eval(`document.querySelector("tbody tr.row td.strong").click(); "ok"`)
	c.waitEval("the chat", `location.hash === '#/c/' + `+jsString(id)+` && document.querySelectorAll('.chat .msg').length >= 2`)
	if got := c.eval(`[...document.querySelectorAll('.chat .msg.user')].map((m) => m.textContent).join('|')`); !strings.Contains(got, "Run the tests please") {
		t.Errorf("user bubbles: %q", got)
	}
	if got := c.eval(`[...document.querySelectorAll('.chat details.tool summary')].map((m) => m.textContent).join('|')`); !strings.Contains(got, "Bash") {
		t.Errorf("tool rows: %q", got)
	}
	if got := c.eval(`(() => { const b = document.querySelector('.composer .send').getBoundingClientRect(); return b.height >= 44 && b.width >= 44 })()`); got != "true" {
		t.Errorf("Send is smaller than 44 px")
	}
	c.eval(`document.querySelector('.chat details.tool').open = true; "ok"`)
	if got := c.eval(`document.querySelector('.chat details.tool pre.out').textContent`); !strings.Contains(got, "demo/pkg") {
		t.Errorf("the tool row's result: %q", got)
	}
	if got := c.eval(`document.querySelector('.chat details.tool pre.in').textContent`); !strings.HasPrefix(got, "go test ./...\n") || strings.Contains(got, "{") {
		t.Errorf("the tool row's input: %q", got)
	}
	shot("chat-390x844")
	// An on-screen keyboard (the visual viewport 480 px high): the
	// composer sits right above it, the bottom bar steps aside.
	c.eval(`document.documentElement.style.setProperty('--vvh', '480px'); document.body.classList.add('kb'); "ok"`)
	if got := c.eval(`(() => { const b = document.querySelector('.composer').getBoundingClientRect(); return b.bottom <= 480 && b.bottom > 440 && getComputedStyle(document.querySelector('.mbar')).display === 'none' })()`); got != "true" {
		t.Errorf("the composer with a keyboard open: %s", c.eval(`JSON.stringify(document.querySelector('.composer').getBoundingClientRect())`))
	}
	shot("chat-keyboard-390x844")
	c.eval(`document.documentElement.style.removeProperty('--vvh'); document.body.classList.remove('kb'); "ok"`)
	// ⋯ opens the conversation's actions as a sheet.
	c.eval(`document.querySelector('.chathead [aria-label="Actions"]').click(); "ok"`)
	c.waitEval("the actions sheet", `[...document.querySelectorAll('.modal.sheet .acts .btn')].map((b) => b.textContent).join('|').includes('Rename')`)
	// The essentials first (open, rename, restart, archive, delete); the
	// rest under More, folded.
	if got := c.eval(`[...document.querySelectorAll('.modal.sheet .mb > .acts .btn')].map((b) => b.textContent).join('|')`); got != "Open in its window|Rename|Restart|Archive|Delete" {
		t.Errorf("sheet essentials: %s", got)
	}
	if got := c.eval(`(() => { const d = document.querySelector('.modal.sheet details.more'); return !!d && !d.open && d.textContent.includes('Move to project') })()`); got != "true" {
		t.Errorf("sheet More: %s", got)
	}
	shot("chat-sheet-390x844")
	c.eval(`document.body.dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape', bubbles: true})); "ok"`)
	c.waitEval("the sheet to close", `!document.querySelector('.modal')`)
	c.eval(`(() => { const ta = document.querySelector('.composer textarea'); ta.value = 'first line\nsecond line'; ta.dispatchEvent(new Event('input')); document.querySelector('.composer .send').click(); return 'ok' })()`)
	c.waitEval("the optimistic bubble", `[...document.querySelectorAll('.chat .msg.user')].some((m) => m.textContent.includes('second line')) && document.querySelector('.composer textarea').value === ''`)
	var pane string
	waitFor(t, "both lines in the pane", func() bool {
		for _, p := range strings.Fields(e.tmux("list-panes", "-a", "-F", "#{pane_id}")) {
			out := e.tmux("capture-pane", "-p", "-J", "-t", p)
			if strings.Contains(out, "first line") && strings.Contains(out, "second line") {
				pane = p
				return true
			}
		}
		return false
	})
	// The transcript records the prompt: it shows once, the sent bubble gone.
	ents, err := os.ReadDir(filepath.Join(e.home, "chat"))
	if err != nil || len(ents) != 1 {
		t.Fatalf("transcript: %v %v", ents, err)
	}
	rec, _ := json.Marshal(map[string]any{"type": "user", "timestamp": time.Now().UTC().Format(time.RFC3339Nano),
		"message": map[string]any{"role": "user", "content": "first line\nsecond line"}})
	f, err := os.OpenFile(filepath.Join(e.home, "chat", ents[0].Name()), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Write(append(rec, '\n'))
	if cerr := f.Close(); err != nil || cerr != nil {
		t.Fatal(err, cerr)
	}
	if out, err := e.cmd("sh", "-c", `printf '{}' | "$0" event --conversation "$1" --kind idle --stdin-json`, binPath, id); err != nil {
		t.Fatalf("event: %v %s", err, out)
	}
	c.waitEval("the prompt once, from the transcript", `(() => { const us = [...document.querySelectorAll('.chat .msg.user')].filter((m) => m.textContent.includes('second line')); return us.length === 1 && !us[0].classList.contains('sending') && !document.querySelector('.chat .msg.user.sending') })() && document.querySelectorAll('.chat .msg.user').length === 2`)
	// The Screen tab shows the pane's text; a key button presses the key in
	// the pane (the terminal echoes it); the keys are 44 px targets.
	c.eval(`document.querySelector('.ctabs a[data-t="screen"]').click(); "ok"`)
	c.waitEval("the pane's text", `location.hash.endsWith('/screen') && document.querySelector('.scrtext').textContent.includes('first line')`)
	if got := c.eval(`(() => { const bs = [...document.querySelectorAll('.krow .btn')]; return bs.length === 16 && bs.every((b) => { const r = b.getBoundingClientRect(); return r.height >= 44 && r.width >= 44 && !b.disabled }) && document.documentElement.scrollWidth <= innerWidth })()`); got != "true" {
		t.Errorf("the key row: 16 enabled 44 px buttons, no sideways page scroll")
	}
	shot("screen-390x844")
	c.eval(`document.querySelector('.krow [data-k="7"]').click(); "ok"`)
	c.waitEval("the key in the pane text", `/first line[\s\S]*7/.test(document.querySelector('.scrtext').textContent)`)
	c.eval(`document.querySelector('.ctabs a[data-t="chat"]').click(); "ok"`)
	c.waitEval("the chat tab", `!!document.querySelector('.chat[data-tab="chat"] .composer') && getComputedStyle(document.querySelector('.chat .composer')).display !== 'none' && getComputedStyle(document.querySelector('.chat .scr')).display === 'none'`)
	// Changes: the project's root is a git work tree with a modified and
	// an untracked file. The bar's Changes opens its list, a file its
	// diff (wrapped, no sideways scroll), and Reply on a line opens this
	// chat, the only live one of the project, with the line quoted.
	gitc := func(args ...string) {
		if out, err := e.cmd("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "-C", e.root}, args...)...); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	writeShotFile(t, filepath.Join(e.root, "main.go"), "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hi\")\n}\n")
	gitc("init", "-q", "-b", "main")
	gitc("add", "main.go")
	gitc("commit", "-q", "-m", "init")
	writeShotFile(t, filepath.Join(e.root, "main.go"), "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hello from the phone, a line long enough that it has to wrap on a narrow screen\")\n\tfmt.Println(\"bye\")\n}\n")
	writeShotFile(t, filepath.Join(e.root, "NOTES.md"), "# notes\n\n- review the diff on the phone\n")
	c.eval(`location.hash = '#/project/demo'; "ok"`)
	c.waitEval("the project", `location.hash === '#/project/demo' && document.querySelector('.mbar a[href="#/changes/demo"]') !== null`)
	// The project's window and session buttons, on a phone too.
	if got := c.eval(`(() => { const t = [...document.querySelectorAll('button')].map((b) => b.textContent); return t.some((x) => x.startsWith('New window')) && t.some((x) => x.startsWith('Stop session')) && document.documentElement.scrollWidth <= innerWidth })()`); got != "true" {
		t.Errorf("the project's New window and Stop session buttons, no sideways scroll")
	}
	c.eval(`document.querySelector('.mbar a[href="#/changes/demo"]').click(); "ok"`)
	c.waitEval("the changed files", `location.hash === '#/changes/demo' && [...document.querySelectorAll('.chg .cf')].map((r) => r.textContent).join('|').includes('main.go')`)
	if got := c.eval(`(() => { const rs = [...document.querySelectorAll('.chg .cf')]; return rs.length === 2 && rs.every((r) => r.getBoundingClientRect().height >= 44) && document.documentElement.scrollWidth <= innerWidth && document.querySelectorAll('.mbar .mi').length === 5 })()`); got != "true" {
		t.Errorf("the changes list: two 44 px rows, five bar items, no sideways scroll")
	}
	shot("changes-390x844")
	c.eval(`[...document.querySelectorAll('.chg .cf')].find((r) => r.textContent.includes('main.go')).click(); "ok"`)
	c.waitEval("the diff", `!!document.querySelector('.dls .dl.add')`)
	if got := c.eval(`(() => { const d = document.querySelector('.dls'); return d.scrollWidth <= d.clientWidth && document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('.dl.add')].some((l) => l.getBoundingClientRect().height > 30) })()`); got != "true" {
		t.Errorf("the diff does not wrap at 390 px")
	}
	c.eval(`document.querySelector('.dl.add').click(); "ok"`)
	c.waitEval("Reply", `(document.querySelector('.creply .btn') || {}).textContent === 'Reply about main.go:6'`)
	shot("changes-diff-390x844")
	c.eval(`document.querySelector('.creply .btn').click(); "ok"`)
	c.waitEval("the quoted line in the composer", `location.hash === '#/c/' + `+jsString(id)+` && document.querySelector('.composer textarea').value.startsWith('main.go:6\n> +\tfmt.Println("hello from the phone')`)
	c.eval(`document.querySelector('.composer textarea').value = ''; "ok"`)
	// Its pane gone, a send is refused: the text comes back, the reason
	// shows and Send becomes Resume.
	e.tmux("kill-pane", "-t", pane)
	c.eval(`(() => { const ta = document.querySelector('.composer textarea'); ta.value = 'third'; document.querySelector('.composer .send').click(); return 'ok' })()`)
	c.waitEval("the refusal", `document.querySelector('.composer .send').textContent.includes('Resume') && document.querySelector('.composer textarea').value === 'third' && document.querySelector('.composer .cnote').textContent.length > 0`)
	size(1280, 800, false)
	c.waitEval("the desktop chat", `getComputedStyle(document.querySelector('.mbar')).display === 'none' && !!document.querySelector('.chat .composer')`)
	shot("chat-1280x800")
	// The desktop conversations list keeps its preview pane, with a way to the chat.
	c.eval(`location.hash = '#/conversations/all'; "ok"`)
	c.waitEval("the preview's Open chat", `!!document.querySelector('.preview a.openchat')`)
	assertDefaultUntouched(t, before, hadDefault)
}
