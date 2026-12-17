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
// in internal/web/static/js/screens.js: the "top" items, then the
// "system" ones, each by its order, then the built-in Doctor and Classic
// pages. /ui/state names no modules, so no module gate hides an item.
func screenRail(t *testing.T) string {
	t.Helper()
	dir := filepath.Join("..", "web", "static", "js")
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
		if r := railRE.FindStringSubmatch(string(src)); r != nil {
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
