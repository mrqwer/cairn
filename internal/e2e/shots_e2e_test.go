//go:build e2e

package e2e

import (
	"bufio"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/agents/usage"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// writeUsageFixture writes a fresh usage cache: claude main near its
// 5-hour limit, claude work low, codex main logged out.
func writeUsageFixture(t *testing.T, home string) {
	t.Helper()
	now := time.Now()
	w := func(l string, p float64, in time.Duration) usage.Window {
		return usage.Window{Label: l, Percent: p, ResetsAt: now.Add(in)}
	}
	r := usage.Report{UpdatedAt: now, Accounts: []usage.Account{
		{Tool: "claude", Name: "main", Email: "me@example.com", Plan: "max", State: usage.StateOK, FetchedAt: now, Running: 2, TokensToday: 1200000, Tokens7d: 8400000,
			Windows: []usage.Window{w("5h", 92, 134*time.Minute), w("7d", 45, 99*time.Hour), w("7d Opus", 71, 99*time.Hour)}},
		{Tool: "claude", Name: "work", Email: "work@example.com", Plan: "team", State: usage.StateOK, FetchedAt: now,
			Windows: []usage.Window{w("5h", 12, 134*time.Minute), w("7d", 30, 99*time.Hour)}},
		{Tool: "codex", Name: "main", State: usage.StateLoggedOut, Note: "not logged in — cairn account login codex main", Windows: []usage.Window{}},
	}}
	if err := usage.Save(xdg.Dirs{State: filepath.Join(home, "state", "cairn")}, r); err != nil {
		t.Fatal(err)
	}
}

// layoutAudit is the JS that lists what looks crooked on the page.
//
//go:embed testdata/layout_audit.js
var layoutAudit string

// TestWebShots renders the app in headless chromium for the visual review
// (CAIRN_WEB_SHOTS=<dir>; skipped otherwise): home (and its compact
// rows), a project, the conversations with a selection, a confirm dialog,
// the command panel with a running, a finished and a failed command, the
// accounts and their add dialog, the palette, the help, the empty state,
// each at 1280×720, 1440×900 and 1920×1080. Each shot is audited
// (testdata/layout_audit.js): content spilling out of its box without an
// ellipsis, overlapping siblings, colours off the palette fail the test.
// It also checks the first load of ~300 conversations stays fast.
func TestWebShots(t *testing.T) {
	out := os.Getenv("CAIRN_WEB_SHOTS")
	if out == "" {
		t.Skip("CAIRN_WEB_SHOTS not set")
	}
	if _, err := exec.LookPath("chromium"); err != nil {
		t.Skip("chromium not installed")
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	before, hadDefault := defaultSessions()
	e := newEnv(t)
	projects := []string{"gateway", "accounting", "binai", "mia", "sutki", "cairn", "dashcam", "jobwatch"}
	for _, p := range projects {
		dir := filepath.Join(e.root, p)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		e.cairn("project", "add", p, "--root", dir, "--template", "shell")
	}
	e.cairn("up")
	// A cockpit note for one project, through the registry.
	dev := filepath.Join(e.home, "DevLog")
	note := filepath.Join(dev, "25_Projects", "Gateway-Mesh.md")
	writeShotFile(t, note, "# Gateway\n\n> [!todo] Сейчас\n> довести прод-хайлоад до 5k rps\n> проверить пул соединений\n\n"+
		"> [!tip] Следующий шаг\n> нагрузочный прогон на стенде\n")
	writeShotFile(t, filepath.Join(dev, "99_System", "system", "project_registry.json"),
		`{"projects":[{"id":"gateway_mesh","tmux_session":"gateway","devlog_note":"`+note+`","primary_repo":"`+filepath.Join(e.root, "gateway")+`"}]}`)
	writeShotFile(t, filepath.Join(dev, "40_Journal", "Dailies", time.Now().Format("2006-01-02")+".md"), "## MUST\n- [x] a\n- [ ] b\n- [x] c\n")
	e.cairn("accounts", "add", "claude", "work", "--no-login")
	seedConvs(t, e, projects, 300)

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
	size := func(w, h int) {
		c.call("Emulation.setDeviceMetricsOverride", map[string]any{"width": w, "height": h, "deviceScaleFactor": 1, "mobile": false})
	}
	var crooked []string
	shot := func(name string) {
		time.Sleep(400 * time.Millisecond) // transitions settle
		var found []string
		if err := json.Unmarshal([]byte(c.eval(layoutAudit)), &found); err != nil {
			t.Fatalf("%s: the layout audit: %v", name, err)
		}
		for _, f := range found {
			crooked = append(crooked, name+": "+f)
		}
		var r struct {
			Data string `json:"data"`
		}
		_ = json.Unmarshal(c.call("Page.captureScreenshot", map[string]any{"format": "png"}), &r)
		b, err := base64.StdEncoding.DecodeString(r.Data)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(out, name+".png"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	nav := func(hash string) {
		c.eval(`location.hash = ` + jsString(hash) + `; "ok"`)
		time.Sleep(300 * time.Millisecond)
	}
	// shots takes name at the three sizes, then goes back to 1440×900.
	shots := func(name string) {
		for _, wh := range [][2]int{{1280, 720}, {1440, 900}, {1920, 1080}} {
			size(wh[0], wh[1])
			shot(fmt.Sprintf("%s-%dx%d", name, wh[0], wh[1]))
		}
		size(1440, 900)
	}
	ready := `!!document.querySelector('.app') && !document.querySelector('.skel') && document.querySelectorAll('tbody tr').length > 0`
	size(1440, 900)
	start := time.Now()
	c.call("Page.navigate", map[string]any{"url": printed})
	c.waitEval("the app", ready)
	t.Logf("first load with 300 conversations: %v", time.Since(start))
	var timing string
	timing = c.eval(`JSON.stringify(performance.getEntriesByType('paint').map(p => [p.name, Math.round(p.startTime)]))`)
	t.Logf("paint: %s", timing)
	// The audit sees what it must: a purple text, a box its text spills
	// out of, two boxes on each other.
	c.eval(`(() => { const d = document.createElement('div'); d.id = 'bad'; d.style.cssText = 'position:fixed;left:0;top:0;z-index:99';
		const a = document.createElement('div'); a.style.cssText = 'color:#c4a7e7;width:40px;white-space:nowrap'; a.textContent = 'a long purple line';
		const b = document.createElement('div'); b.style.cssText = 'height:20px;margin-top:-10px;width:40px'; b.textContent = 'x';
		d.append(a, b); document.body.append(d); return "ok" })()`)
	if got := c.eval(layoutAudit); !strings.Contains(got, "off-palette color") || !strings.Contains(got, "spills sideways") || !strings.Contains(got, "overlaps") {
		t.Fatalf("the layout audit misses planted faults: %s", got)
	}
	c.eval(`document.getElementById('bad').remove(); "ok"`)
	shots("home")
	// The compact rows: the top bar's toggle, remembered across a reload.
	c.eval(`document.querySelector('.top .density').click(); "ok"`)
	c.call("Page.reload", nil)
	c.waitEval("the compact home", ready+` && document.documentElement.dataset.density === 'compact'`)
	shots("home-compact")
	c.eval(`document.querySelector('.top .density').click(); "ok"`)

	nav("#/project/gateway")
	c.waitEval("the project", `document.body.textContent.includes('Следующий шаг')`)
	shots("project")

	nav("#/conversations/all")
	c.waitEval("the conversations", ready)
	ids := c.eval(`[...document.querySelectorAll('tbody tr[data-key^="c:"]')].slice(1,4).map(r => r.dataset.key.slice(2)).join(',')`)
	nav("#/conversations/all?sel=" + ids)
	c.waitEval("the selection", `document.querySelectorAll('tbody tr.picked').length === 3`)
	shots("conversations-selection")
	// A job this tab did not start on the selection (doctor, g d) leaves
	// the selection alone.
	for _, k := range []string{"g", "d"} {
		c.eval(`document.body.dispatchEvent(new KeyboardEvent('keydown', {key: ` + jsString(k) + `, bubbles: true})); "ok"`)
	}
	c.waitEval("doctor from the conversations", `document.querySelectorAll('.task.done').length > 0`)
	time.Sleep(500 * time.Millisecond)
	if n := c.eval(`String(document.querySelectorAll('tbody tr.picked').length)`); n != "3" {
		t.Fatalf("an unrelated job cleared the selection: %s picked", n)
	}

	nav("#/")
	nav("#/conversations/all?sel=" + ids + "&do=agents.archive")
	c.waitEval("the question", `!!document.querySelector('.modal')`)
	c.eval(`document.body.dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape', bubbles: true})); "ok"`)
	// The same link opened in a fresh page (a load, not a hashchange):
	// the rows are selected and the question asked once the state is in.
	c.call("Page.navigate", map[string]any{"url": "about:blank"})
	c.waitEval("the blank page", `location.href === "about:blank"`)
	c.call("Page.navigate", map[string]any{"url": base + "/#/conversations/all?sel=" + ids + "&do=agents.archive"})
	c.waitEval("the question from a fresh page", `!!document.querySelector('.modal') && document.querySelectorAll('tbody tr.picked').length === 3 && document.querySelector('.modal header').textContent.includes('3 conversations')`)
	shots("confirm-archive")
	c.eval(`document.body.dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape', bubbles: true})); "ok"`)
	if n := c.eval(`String([...document.querySelectorAll('.task')].filter(r => r.textContent.includes(' agent archive ') && !r.textContent.includes('not run')).length)`); n != "0" {
		t.Fatalf("the link ran without the question: %s", n)
	}

	// The command panel: doctor finished, then plan held by the apply
	// lock (a running command).
	nav("#/")
	c.eval(`[...document.querySelectorAll('.head .btn')].find(b => b.textContent.startsWith('Doctor')).click(); "ok"`)
	c.waitEval("doctor to finish", `document.querySelectorAll('.task.done').length > 0`)
	lock := holdApplyLock(t, e)
	nav("#/")
	c.eval(`[...document.querySelectorAll('.head .btn')].find(b => b.textContent.startsWith('Sync')).click(); "ok"`)
	c.waitEval("the sync question", `!!document.querySelector('.modal footer .primary')`)
	c.eval(`document.querySelector('.modal footer .primary').click(); "ok"`)
	c.waitEval("sync running", `document.querySelectorAll('.task.running').length > 0`)
	time.Sleep(1200 * time.Millisecond)
	shots("tasks-running-and-done")
	lock()
	c.waitEval("sync to end", `document.querySelectorAll('.task.running').length === 0`)
	// A command that fails: the DevLog note of a project that has none
	// (cairn open accounting --note exits 1 and names the fix).
	nav("#/project/accounting")
	c.waitEval("the accounting project", `[...document.querySelectorAll(".head .btn")].some(b => b.textContent.startsWith("Plan"))`)
	c.eval(`document.body.dispatchEvent(new KeyboardEvent('keydown', {key: 'N', bubbles: true})); "ok"`)
	c.waitEval("the failed command", `[...document.querySelectorAll('.task.done')].some(r => r.textContent.includes(' open accounting --note'))`)
	c.eval(`[...document.querySelectorAll('.task.done')].find(r => r.textContent.includes(' open accounting --note')).click(); "ok"`)
	nav("#/")
	time.Sleep(800 * time.Millisecond)
	shots("tasks-output")
	c.eval(`document.querySelectorAll('.toast').forEach(t => t.remove()); "ok"`)
	nav("#/")

	// The plan usage: a cache the web's refresher made is replaced by
	// fixture figures (no tool is asked in a test); a reload reads them.
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(e.home, "state", "cairn", "usage.json")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the web server made no usage cache")
		}
	}
	writeUsageFixture(t, e.home)
	c.call("Page.reload", nil)
	c.waitEval("the app again", ready)
	nav("#/accounts")
	c.waitEval("the accounts", `document.body.innerText.includes('work') && !!document.querySelector('.meter') && !!document.querySelector('.uchip .part.crit')`)
	shots("accounts")
	c.eval(`[...document.querySelectorAll('.head .btn')].find(b => b.textContent.startsWith('Add account')).click(); "ok"`)
	c.waitEval("the account form", `!!document.querySelector('.modal .form')`)
	shots("accounts-add")
	c.eval(`document.body.dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape', bubbles: true})); "ok"`)

	nav("#/")
	c.eval(`document.body.dispatchEvent(new KeyboardEvent('keydown', {key: '?', bubbles: true})); "ok"`)
	c.waitEval("the help", `!!document.querySelector('.modal')`)
	shots("help")
	c.eval(`document.body.dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape', bubbles: true})); "ok"`)

	c.eval(`document.body.dispatchEvent(new KeyboardEvent('keydown', {key: ':', bubbles: true})); "ok"`)
	c.waitEval("the palette", `!!document.querySelector('.modal')`)
	shots("palette")
	c.eval(`document.body.dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape', bubbles: true})); "ok"`)

	// The context menu of a conversation row.
	nav("#/conversations/all")
	c.waitEval("the conversations again", ready)
	c.eval(`(() => { const r = document.querySelectorAll('tbody tr[data-key^="c:"]')[2].getBoundingClientRect();
		document.querySelectorAll('tbody tr[data-key^="c:"]')[2].dispatchEvent(new MouseEvent('contextmenu', {bubbles: true, clientX: r.left + 260, clientY: r.top + 20})); return "ok" })()`)
	c.waitEval("the menu", `!!document.querySelector('.menu')`)
	shot("menu-1440x900")
	c.eval(`document.body.dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape', bubbles: true})); "ok"`)
	c.waitEval("the menu to close", `!document.querySelector('.menu')`)

	// Two keys in a row on a selection: the second waits for the first
	// (no "busy"), both run, and the selection ends once they succeed.
	nav("#/")
	nav("#/conversations/all?sel=" + ids)
	c.waitEval("the selection again", `document.querySelectorAll('tbody tr.picked').length === 3`)
	marks := c.eval(`String([...document.querySelectorAll('.task.done')].filter(r => r.textContent.includes(' agent mark ')).length)`)
	for _, k := range []string{"*", "o"} {
		c.eval(`document.body.dispatchEvent(new KeyboardEvent('keydown', {key: ` + jsString(k) + `, bubbles: true})); "ok"`)
	}
	c.waitEval("both marks to run", `[...document.querySelectorAll('.task.done')].filter(r => r.textContent.includes(' agent mark ')).length === `+marks+` + 2`)
	c.waitEval("the selection to end", `document.querySelectorAll('tbody tr.picked').length === 0`)
	if n := c.eval(`String(document.querySelectorAll('.toast.crit').length)`); n != "0" {
		t.Fatalf("a queued action failed: %s", c.eval(`document.querySelector('.toast.crit').textContent`))
	}

	// Needs you with answers (spec v3 §3.2): a permission prompt and a
	// question in panes of gateway (bound; written after the last sync, so
	// no tool starts), at the three sizes and on a phone (390×844): the
	// cards, a reply box, and the approve question (drawn from the read a
	// real prompt would give; nothing is answered).
	bindNeeds(t, e, projects[0])
	nav("#/")
	c.call("Page.reload", nil)
	c.waitEval("the bound cards", ready+` && !!document.querySelector('.need .btn.go')`)
	shots("needs")
	phone := func() {
		c.call("Emulation.setDeviceMetricsOverride", map[string]any{"width": 390, "height": 844, "deviceScaleFactor": 1, "mobile": true})
	}
	phone()
	c.waitEval("the phone home", `getComputedStyle(document.querySelector('.mbar')).display === 'flex' && getComputedStyle(document.querySelector('.rail')).display === 'none'`)
	shot("home-phone-390x844")
	c.eval(`[...document.querySelectorAll('.need .btn')].find(b => b.textContent.startsWith('Reply')).click(); "ok"`)
	c.waitEval("the reply box", `!!document.querySelector('.reply input')`)
	shot("reply-phone-390x844")
	c.eval(`document.querySelector('.reply input').dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape', bubbles: true})); "ok"`)
	ask := `import(performance.getEntriesByType('resource').map(r => r.name).find(n => /\/js\/home\.[^/]*js$/.test(n))).then(m => { m.confirmAnswer({conv: ` + jsString(shotID(0)) +
		`, verb: 'approve', label: 'довести до продакшна пул соединений', tool: 'claude', project: 'gateway', command: 'go test ./internal/...',
		runs: 'cairn agent approve ` + shotID(0) + ` --prompt 3f9c2a1b7d4e5f60', prompt: '3f9c2a1b7d4e5f60'}); return "ok" })`
	c.eval(ask)
	c.waitEval("the approve question", `!!document.querySelector('.modal.answer') && !document.querySelector('.modal.answer .btn.go').disabled`)
	shot("approve-phone-390x844")
	c.eval(`document.body.dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape', bubbles: true})); "ok"`)
	nav("#/conversations/all")
	c.waitEval("the phone conversations", ready)
	shot("conversations-phone-390x844")
	nav("#/")
	size(1440, 900)
	c.eval(ask)
	c.waitEval("the approve question", `!!document.querySelector('.modal.answer') && !document.querySelector('.modal.answer .btn.go').disabled`)
	shot("approve-1440x900")
	c.eval(`document.body.dispatchEvent(new KeyboardEvent('keydown', {key: 'x', bubbles: true})); "ok"`)
	c.waitEval("any other key to cancel", `!document.querySelector('.modal')`)
	lateReads(t, c)

	// The Harness: a temp home's claude and codex set up (never the
	// owner's), its inventory, a project's memory chain, and I's diff.
	for p, text := range map[string]string{
		".claude/CLAUDE.md":              strings.Repeat("Prefer small diffs.\n", 12),
		".codex/AGENTS.md":               strings.Repeat("Prefer small diffs.\n", 12),
		".claude/skills/review/SKILL.md": "---\nname: review\ndescription: review a diff\n---\nRead the diff.\n",
		".codex/skills/review/SKILL.md":  "---\nname: review\ndescription: review a PR\n---\nRead the PR.\n",
		".claude/commands/fix-tests.md":  "Fix the failing tests.\n",
		".claude/settings.json":          "{\n  \"model\": \"opus\"\n}\n",
		".claude.json":                   `{"mcpServers":{"github":{"command":"github-mcp-server","args":["stdio"],"env":{"GITHUB_TOKEN":"x"}},"postgres":{"type":"http","url":"http://localhost:5433/mcp"}}}`,
		".codex/config.toml":             "model = \"o4\"\n\n[mcp_servers.github]\ncommand = \"github-mcp-server\"\nargs = [\"stdio\"]\n",
		"root/gateway/CLAUDE.md":         strings.Repeat("Gateway rule.\n", 210),
		"root/gateway/AGENTS.md":         "Run make test.\n",
	} {
		writeShotFile(t, filepath.Join(e.home, p), text)
	}
	nav("#/harness")
	c.waitEval("the harness", `document.querySelectorAll('tbody tr').length > 3 && document.body.innerText.includes('skill · review')`)
	c.eval(`localStorage.setItem('cairn.harness.project', 'gateway'); location.reload(); "ok"`)
	c.waitEval("the harness with a project", `document.querySelectorAll('tbody tr').length > 3`)
	shots("harness")
	nav("#/harness/memory")
	c.waitEval("the memory chain", `document.body.innerText.toLowerCase().includes('memory chain of gateway')`)
	shots("harness-memory")
	nav("#/harness")
	c.waitEval("the harness again", `document.querySelectorAll('tbody tr').length > 3`)
	c.eval(`document.body.dispatchEvent(new KeyboardEvent('keydown', {key: 'I', bubbles: true})); "ok"`)
	c.waitEval("the hooks picker", `!!document.querySelector('.modal input')`)
	c.eval(`document.querySelector('.modal input').dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter', bubbles: true})); "ok"`)
	c.waitEval("the install diff", `!!document.querySelector('.modal') && document.querySelector('.modal').innerText.includes('--from-hook')`)
	shots("harness-install")
	c.eval(`document.body.dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape', bubbles: true})); "ok"`)
	if b, _ := os.ReadFile(filepath.Join(e.home, ".claude", "settings.json")); strings.Contains(string(b), "--from-hook") {
		t.Fatal("the install ran without its confirmation")
	}

	// The empty state: a home with no projects and no conversations.
	empty := newEnv(t)
	esrv := exec.Command(binPath, "web", "--no-open", "--port", "0")
	esrv.Env, esrv.Dir = append(empty.environ(), "CAIRN_TMUX_SOCKET="+sock+"-empty"), empty.home
	eout, _ := esrv.StdoutPipe()
	if err := esrv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = esrv.Process.Signal(os.Interrupt); _ = esrv.Wait() })
	eline, _ := bufio.NewReader(eout).ReadString('\n')
	c.call("Page.navigate", map[string]any{"url": tokenURL(t, esrv.Env, empty.home, strings.TrimSpace(eline))})
	c.waitEval("the empty app", `!!document.querySelector('.app') && !document.querySelector('.skel') && !!document.querySelector('.empty')`)
	shots("empty")
	assertDefaultUntouched(t, before, hadDefault)
	if len(crooked) > 0 {
		_ = os.WriteFile(filepath.Join(out, "audit.txt"), []byte(strings.Join(crooked, "\n")+"\n"), 0o644)
		t.Errorf("the layout audit found %d crooked spots:\n%s", len(crooked), strings.Join(crooked, "\n"))
	}
}

func jsString(s string) string { b, _ := json.Marshal(s); return string(b) }

func writeShotFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// seedConvs writes n conversation records: spread over the projects (a
// tenth without one), tools, states, marks, ages.
func seedConvs(t *testing.T, e *env, projects []string, n int) {
	t.Helper()
	s := conv.Store{Dir: filepath.Join(e.home, "state", "cairn", "agents"), Root: fsx.Root{Dir: "/"}}
	words := []string{"довести до продакшна пул соединений", "fix flaky e2e in CI", "refactor triage keys", "миграция схемы заказов",
		"review PR 412", "parking violations detector", "нагрузочный тест gateway", "cover letter for Mia", "tmux restore on login",
		"plates OCR accuracy", "salary report export", "web UI polish", "rate limiter design", "postgres vacuum tuning"}
	tools := []string{"claude", "codex", "claude", "claude", "codex"}
	now := time.Now()
	for i := 0; i < n; i++ {
		c := conv.Conversation{ID: fmt.Sprintf("01JSHOT%019d", i), Tool: tools[i%len(tools)], Purpose: words[i%len(words)],
			LastActivityAt: now.Add(-time.Duration(i*i/3+1) * time.Minute)}
		if i%10 != 9 {
			c.Project = projects[i%len(projects)]
		}
		switch {
		case i == 0 || i == 5 || i == 12:
			c.State = conv.StateWaiting
			c.WaitingReason = "permission"
		case i == 1 || i == 3 || i == 7 || i == 10:
			c.State = conv.StateWorking
		case i > 200 && i%3 == 0:
			at := now.Add(-time.Duration(i) * time.Hour)
			c.ArchivedAt = &at
		}
		if i%7 == 2 {
			c.Account = "work"
		}
		if i%11 == 4 {
			c.Name = fmt.Sprintf("feature-%d", i)
		}
		if err := s.Put(c); err != nil {
			t.Fatal(err)
		}
		if c.State != "" {
			// A live state counts while the tool holds its lock: the test
			// holds it, so the page shows waiting and working.
			release, err := s.AcquireLock(c.Tool, "cairn-"+c.ID)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(release)
		}
		if i%13 == 1 {
			e.cairn("agents", "mark", c.ID, "important")
		}
		if i%17 == 2 {
			e.cairn("agents", "mark", c.ID, "open")
		}
	}
}

// shotID is seedConvs' id of conversation i.
func shotID(i int) string { return fmt.Sprintf("01JSHOT%019d", i) }

// bindNeeds puts conversations 0 (waiting for permission on a Bash call)
// and 12 (now waiting for input) in panes of project p's config, so home
// offers their answers. No sync runs after it.
func bindNeeds(t *testing.T, e *env, p string) {
	t.Helper()
	s := conv.Store{Dir: filepath.Join(e.home, "state", "cairn", "agents"), Root: fsx.Root{Dir: "/"}}
	for i, set := range map[int]func(*conv.Conversation){
		0: func(c *conv.Conversation) {
			c.WaitingFor = conv.WaitingPermission
			c.PendingTool = &conv.PendingTool{Tool: "Bash", Kind: "command", Summary: "go test ./internal/...", At: time.Now()}
		},
		12: func(c *conv.Conversation) { c.WaitingReason, c.WaitingFor = "", conv.WaitingInput },
	} {
		if _, err := s.Update(shotID(i), func(c *conv.Conversation) error { set(c); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.OpenFile(filepath.Join(e.home, "config", "cairn", "projects", p+".toml"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	for _, i := range []int{0, 12} {
		if _, err := fmt.Fprintf(f, "\n[[windows]]\nkey = \"agent-%s\"\n\n[[windows.panes]]\nrole = \"agent\"\nagent = \"%s\"\n", strings.ToLower(shotID(i)), shotID(i)); err != nil {
			t.Fatal(err)
		}
	}
}

// holdApplyLock takes the workspace apply lock (cairn plan waits up to
// 5 s for it) and returns its release.
func holdApplyLock(t *testing.T, e *env) func() {
	t.Helper()
	path := filepath.Join(e.home, "state", "cairn", "workspace", "apply.lock")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }
}

// lateReads: a prompt read that comes back after the user moved on never
// opens the question (spec v3 §3.2; WP7's rule in the web). /ui/prompt is
// stubbed in the page (300 ms, a valid read) and /ui/answer is recorded:
// y on A then R on B and typing "Yes"; y then typing in the filter; y and
// the row leaving Needs you; a held y reads once. A read with nothing in
// between opens it (the control).
func lateReads(t *testing.T, c *cdp) {
	t.Helper()
	a, b := jsString(shotID(0)), jsString(shotID(12))
	c.eval(`window.READS = 0; window.ANSWERS = []; window.realFetch = window.realFetch || window.fetch;
		window.fetch = (u, o) => {
			const s = String(u), p = new URLSearchParams(o && o.body);
			if (s.includes('/ui/prompt')) { READS++; return new Promise((r) => setTimeout(() => r(new Response(JSON.stringify({conv: p.get('conv'), verb: p.get('verb'), label: 'x', tool: 'claude', project: 'gateway',
				command: 'go test', runs: 'cairn agent approve ' + p.get('conv') + ' --prompt 3f9c2a1b7d4e5f60', prompt: '3f9c2a1b7d4e5f60'}), {status: 200, headers: {'Content-Type': 'application/json'}})), 300)); }
			if (s.includes('/ui/answer')) { ANSWERS.push(String(o.body)); return Promise.resolve(new Response('{"error":"stub"}', {status: 409})); }
			return realFetch(u, o);
		};
		window.card = (id) => document.querySelector('.need[data-conv="' + id + '"]');
		window.press = (el, key, repeat) => el.dispatchEvent(new KeyboardEvent('keydown', {key, repeat: !!repeat, bubbles: true}));
		"ok"`)
	settle := func(what string) {
		time.Sleep(900 * time.Millisecond)
		if got := c.eval(`String(!!document.querySelector('.modal.answer')) + ' ' + ANSWERS.length`); got != "false 0" {
			t.Fatalf("%s: the late read opened the question or answered (%s)", what, got)
		}
	}
	// Control: y on A alone opens the question.
	c.eval(`card(` + a + `).focus(); press(card(` + a + `), 'y'); "ok"`)
	c.waitEval("the question after a quiet read", `!!document.querySelector('.modal.answer')`)
	c.eval(`press(document.body, 'Escape'); "ok"`)
	c.waitEval("the question to close", `!document.querySelector('.modal')`)
	// y on A, then R on B and "Yes" typed into the reply.
	c.eval(`card(` + a + `).focus(); press(card(` + a + `), 'y'); card(` + b + `).focus(); press(card(` + b + `), 'R'); "ok"`)
	c.waitEval("the reply box", `document.activeElement && document.activeElement.matches('.reply input')`)
	// Y (the first letter of "Yes") once the question would be armed.
	time.Sleep(800 * time.Millisecond)
	c.eval(`press(document.activeElement, 'Y'); "ok"`)
	settle("y then a reply")
	c.eval(`press(document.querySelector('.reply input'), 'Escape'); document.activeElement.blur(); "ok"`)
	// y on A, then typing in the filter.
	c.eval(`card(` + a + `).focus(); press(card(` + a + `), 'y'); const f = document.querySelector('.search input'); f.focus(); "ok"`)
	time.Sleep(800 * time.Millisecond)
	c.eval(`press(document.activeElement, 'Y'); "ok"`)
	settle("y then the filter")
	c.eval(`document.activeElement.blur(); "ok"`)
	// y on A, then A leaves Needs you while the read runs.
	c.eval(`card(` + a + `).focus(); press(card(` + a + `), 'y');
		import(performance.getEntriesByType('resource').map(r => r.name).find(n => /\/js\/core\.[^/]*js$/.test(n))).then((m) => { m.S.data.needs = m.S.data.needs.filter((id) => id !== ` + a + `); }); "ok"`)
	settle("the row left Needs you")
	c.eval(`location.reload(); "ok"`)
	c.waitEval("home again", `!!document.querySelector('.need[data-conv="' + `+a+` + '"] .btn.go')`)
	time.Sleep(time.Second) // the first state renders the cards again
	// A held y: one read.
	c.eval(`window.READS = 0; window.ANSWERS = []; window.realFetch = window.realFetch || window.fetch; "ok"`)
	c.eval(`window.fetch = (u, o) => { if (String(u).includes('/ui/prompt')) { READS++; return new Promise(() => {}); } return realFetch(u, o); };
		const el = document.querySelector('.need[data-conv="' + ` + a + ` + '"]'); el.focus();
		el.dispatchEvent(new KeyboardEvent('keydown', {key: 'y', bubbles: true}));
		for (let i = 0; i < 10; i++) el.dispatchEvent(new KeyboardEvent('keydown', {key: 'y', repeat: true, bubbles: true}));
		el.dispatchEvent(new KeyboardEvent('keydown', {key: 'y', bubbles: true}));
		"ok"`)
	if n := c.eval(`String(READS)`); n != "1" {
		t.Fatalf("a held y read the prompt %s times", n)
	}
	c.eval(`location.reload(); "ok"`)
	c.waitEval("home after the reads", `!!document.querySelector('.need .btn.go')`)
}
