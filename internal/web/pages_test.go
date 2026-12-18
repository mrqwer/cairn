package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/knowledge"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// entry is the path that enters screen id as the nav does (Doctor and
// Host run their probes on entry).
func entry(id view.ScreenID) string { return entryHref(id) }

// get is GET path with the cookie: status and body.
func (l *live) get(t *testing.T, path string) (*http.Response, string) {
	t.Helper()
	return l.do(t, http.MethodGet, path, "", l.cookie(), nil)
}

// textTmpl writes a value as html/template does in text.
var textTmpl = template.Must(template.New("t").Parse("{{.}}"))

// esc is s as html/template writes it in text.
func esc(s string) string {
	var b strings.Builder
	if err := textTmpl.Execute(&b, s); err != nil {
		panic(err)
	}
	return b.String()
}

// blockers are the source methods each screen's main load waits on.
var blockers = map[view.ScreenID]string{
	view.ScreenWorkspaces: "Workspace", view.ScreenTasks: "Tasks", view.ScreenKnowledge: "Notes", view.ScreenConfig: "Hub",
	view.ScreenHost: "HostPlan", view.ScreenHistory: "History", view.ScreenDoctor: "Doctor", view.ScreenSettings: "Settings",
}

func TestEveryScreenRendersAllStates(t *testing.T) {
	states := map[string]func() *viewtest.Fake{"data": dataFake, "empty": emptyFake, "error": errorFake, "partial": partialFake}
	for name, mk := range states {
		for _, id := range view.Screens {
			t.Run(name+"/"+string(id), func(t *testing.T) {
				src := mk()
				l := start(t, Options{}, src)
				resp, body := l.get(t, entry(id))
				checkPage(t, id, resp, body)
				// The page shows what view built: rows, problems (crit ones
				// with the error pill), the empty sentence.
				s, err := view.Load(context.Background(), mk(), id, paramsOf(id, "", mustQuery(entry(id))))
				if err != nil {
					t.Fatal(err)
				}
				for _, r := range s.Rows {
					if len(r.Cells) > 0 && !strings.Contains(body, esc(r.Cells[0])) {
						t.Errorf("row %q missing", r.Cells[0])
					}
				}
				for _, pr := range s.Problems {
					if !strings.Contains(body, esc(pr.Msg)) || pr.Fix != "" && !strings.Contains(body, esc(view.FixPrefix+pr.Fix)) {
						t.Errorf("problem %q (fix %q) missing", pr.Msg, pr.Fix)
					}
					if pr.Crit && !strings.Contains(body, `<span class="pill crit">`+view.WordError+`</span>`) {
						t.Errorf("crit problem %q without the error pill", pr.Msg)
					}
				}
				if len(s.Rows) == 0 && s.Empty != "" && !strings.Contains(body, esc(s.Empty)) {
					t.Errorf("empty sentence %q missing", s.Empty)
				}
				switch name {
				case "error":
					if !strings.Contains(body, esc(errDenied.Error())) || !strings.Contains(body, ">"+view.WordError+"<") {
						t.Errorf("error state missing:\n%s", body)
					}
				case "partial":
					if id != view.ScreenDoctor && id != view.ScreenSettings && (len(s.Rows) == 0 || len(s.Problems) == 0) {
						t.Errorf("partial state needs rows and problems: %d rows, %d problems", len(s.Rows), len(s.Problems))
					}
				case "empty":
					if len(s.Rows) != 0 || s.Empty == "" {
						t.Errorf("empty state: %d rows, empty %q", len(s.Rows), s.Empty)
					}
				}
			})
		}
	}
	// Loading: a load slower than 150 ms is sent with the loading text and
	// aria-busy; ?frag=main then waits for the data.
	for _, id := range view.Screens {
		t.Run("loading/"+string(id), func(t *testing.T) {
			release := make(chan struct{})
			src := dataFake()
			src.Block = map[string]chan struct{}{blockers[id]: release}
			l := startWith(t, Options{}, src, func(s *Server) { s.loadWait = loadingAfter })
			resp, body := l.get(t, entry(id))
			checkPage(t, id, resp, body)
			if !strings.Contains(body, `aria-busy="true"`) || !strings.Contains(body, esc(view.LoadingText(id))) {
				t.Fatalf("loading state missing:\n%s", body)
			}
			close(release)
			sep := "?"
			if strings.Contains(entry(id), "?") {
				sep = "&"
			}
			resp, frag := l.get(t, entry(id)+sep+"frag=main")
			if resp.StatusCode != http.StatusOK || !strings.HasPrefix(frag, "<main") || strings.Contains(frag, "<html") ||
				strings.Contains(frag, `aria-busy="true"`) || strings.Contains(frag, esc(view.LoadingText(id))) {
				t.Fatalf("fragment: %d\n%s", resp.StatusCode, frag)
			}
		})
	}
}

// checkPage asserts what every screen page has: 200, HTML, its title, the
// nav and the Now line.
func checkPage(t *testing.T, id view.ScreenID, resp *http.Response, body string) {
	t.Helper()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("%d %v", resp.StatusCode, resp.Header)
	}
	if !strings.Contains(body, "<title>"+view.WebPageTitle(id.Title())+"</title>") {
		t.Errorf("title missing")
	}
	if !strings.Contains(body, `<p class="now" aria-label="`+view.WebNowLabel+`">`) {
		t.Errorf("Now line missing")
	}
	if !strings.Contains(body, `href="/`+string(id)) || !strings.Contains(body, `aria-current="page"`) {
		t.Errorf("nav missing")
	}
	checkHeaders(t, string(id), resp.Header)
}

func mustQuery(path string) map[string][]string {
	_, q, _ := strings.Cut(path, "?")
	out := map[string][]string{}
	for _, kv := range strings.Split(q, "&") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			out[k] = append(out[k], v)
		}
	}
	return out
}

func TestNowLineLinksEachPart(t *testing.T) {
	src := dataFake()
	src.AgentsData = view.AgentsStatus{Counts: map[string]int{conv.StateWaiting: 2, conv.StateWorking: 1}}
	l := start(t, Options{}, src)
	_, body := l.get(t, "/settings")
	for _, want := range []string{
		`<a class="pill warn" href="/tasks">2 waiting for you</a>`,
		`<a class="pill info" href="/tasks">1 working</a>`,
		`<a class="pill warn" href="/workspaces">1 project to apply</a>`,
		`<a class="pill warn" href="/config">1 config item needs attention</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Now line lacks %s", want)
		}
	}
	// The doctor verdict and the stale count appear once their screens ran.
	l.get(t, "/doctor?fetch=1")
	l.get(t, "/knowledge")
	_, body = l.get(t, "/settings")
	for _, want := range []string{`href="/knowledge">1 stale note</a>`, `href="/doctor?fetch=1">doctor: needs attention (0 s ago)</a>`} {
		if !strings.Contains(body, want) {
			t.Errorf("Now line lacks %s:\n%s", want, body)
		}
	}
	quiet := start(t, Options{}, emptyFake())
	if _, body := quiet.get(t, "/workspaces"); !strings.Contains(body, `<span class="quiet">`+view.AllQuiet+`</span>`) {
		t.Errorf("nothing pending must read %q", view.AllQuiet)
	}
}

func TestDetailsAndParams(t *testing.T) {
	l := start(t, Options{}, dataFake())
	cases := []struct{ path, want string }{
		{"/workspaces/api", `<div class="split right">`},
		{"/workspaces/api?tab=logs", `aria-selected="true">logs</a>`},
		{"/tasks/01T1", esc("Found it: the session cookie is not set on redirect.")},
		{"/tasks?tab=Conversations", "login"},
		{"/knowledge/api%2Fpool.md", "Pool size is 2×CPU."},
		{"/knowledge?tab=runbook", "Deploy steps"},
		{"/config/mcp.srv", esc("+ [mcp_servers.srv]")},
		{"/history/000003", "trust.json"},
		{"/workspaces?q=web", "/src/web"},
	}
	for _, c := range cases {
		resp, body := l.get(t, c.path)
		if resp.StatusCode != http.StatusOK || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d, want %q", c.path, resp.StatusCode, c.want)
		}
	}
	if _, body := l.get(t, "/workspaces?q=web"); strings.Contains(body, "/src/api") {
		t.Errorf("filter kept api")
	}
	if _, body := l.get(t, "/knowledge?tab=runbook"); strings.Contains(body, "Retry budget") {
		t.Errorf("chip kept a how-to")
	}
	for _, p := range []string{"/nope", "/nope/x", "/workspaces/", "/static/cairn.css", "/static/nope.0123456789.css"} {
		resp, body := l.get(t, p)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d", p, resp.StatusCode)
		}
		checkHeaders(t, p, resp.Header)
		if strings.HasPrefix(p, "/nope") && !strings.Contains(body, view.WebNotFound) {
			t.Errorf("%s: not the 404 page:\n%s", p, body)
		}
	}
}

func TestOnDemandLoadsOnlyWhenAsked(t *testing.T) {
	src := dataFake()
	l := start(t, Options{}, src)
	l.get(t, "/doctor")
	l.get(t, "/doctor?frag=main")
	l.get(t, "/tasks?tab=Usage")
	if src.Calls("Doctor") != 0 || src.Calls("Usage") != 0 || src.Calls("HostPlan") != 0 {
		t.Fatalf("probes ran without fetch=1: doctor %d usage %d host %d", src.Calls("Doctor"), src.Calls("Usage"), src.Calls("HostPlan"))
	}
	_, body := l.get(t, "/doctor")
	if !strings.Contains(body, esc(view.DoctorNotRun)) || !strings.Contains(body, `href="/doctor?fetch=1"`) {
		t.Fatalf("doctor not run:\n%s", body)
	}
	l.get(t, "/doctor?fetch=1")
	l.get(t, "/tasks?tab=Usage&fetch=1")
	if src.Calls("Doctor") != 1 || src.Calls("Usage") != 1 {
		t.Fatalf("doctor %d usage %d", src.Calls("Doctor"), src.Calls("Usage"))
	}
}

func TestReadOnlyActionsAreCommandBlocks(t *testing.T) {
	src := dataFake()
	src.Regrant = map[string][]string{"000003": {"mcp.srv"}}
	l := start(t, Options{}, src)
	for _, path := range []string{"/workspaces", "/workspaces/api", "/tasks/01T1", "/knowledge/api%2Fpool.md", "/config/mcp.srv",
		"/history/000003", "/host?fetch=1"} {
		_, body := l.get(t, path)
		parts := strings.SplitN(strings.Split(strings.TrimPrefix(path, "/"), "?")[0], "/", 2)
		id, _ := screenOf(parts[0])
		item := ""
		if len(parts) == 2 {
			item = strings.ReplaceAll(parts[1], "%2F", "/")
		}
		s, err := view.Load(context.Background(), src, id, paramsOf(id, item, mustQuery(path)))
		if err != nil {
			t.Fatal(err)
		}
		as := append([]view.Action(nil), s.Actions...)
		if s.Detail != nil {
			as = append(as, s.Detail.Actions...)
		}
		if len(as) == 0 {
			t.Errorf("%s: no actions to check", path)
		}
		for _, a := range as {
			block := `<pre class="code"><code>` + esc(a.Command()) + `</code></pre>`
			if !strings.Contains(body, block) {
				t.Errorf("%s: no command block for %s", path, a.Command())
			}
			for _, why := range []string{a.Disabled, a.WebDisabled} {
				if why != "" && !strings.Contains(body, esc(why)) {
					t.Errorf("%s: reason %q not shown", path, why)
				}
			}
		}
		// U3 runs nothing: no form posts, no button that submits.
		if strings.Contains(body, `method="post"`) || strings.Contains(body, `type="submit" formmethod`) ||
			strings.Contains(strings.ToLower(body), "<form") && strings.Count(body, "<form") != strings.Count(body, `<form class="filter" method="get"`) {
			t.Errorf("%s: a form that is not the GET filter", path)
		}
	}
	// Trust is shown as the terminal command only; the undo that gives
	// approvals back says why it stays in a terminal.
	_, body := l.get(t, "/config/mcp.srv")
	if !strings.Contains(body, "<code>cairn config trust mcp.srv</code>") {
		t.Errorf("trust command missing")
	}
	_, body = l.get(t, "/history/000003")
	if !strings.Contains(body, esc("Undoing this gives approvals back (mcp.srv); run cairn undo 000003 in a terminal")) {
		t.Errorf("web-disabled undo reason missing:\n%s", body)
	}
	// Rows that open no detail carry their own commands.
	_, body = l.get(t, "/workspaces")
	if !strings.Contains(body, "<code>cairn project import scratch</code>") || !strings.Contains(body, "<code>cairn project import scratch --print</code>") {
		t.Errorf("unmanaged session commands missing")
	}
}

// allPages are the paths that render every screen, list and detail, of
// src's data.
var allPages = []string{"/workspaces", "/workspaces/api", "/tasks", "/tasks/01T1", "/tasks?tab=Conversations",
	"/tasks?tab=Usage&fetch=1", "/knowledge", "/knowledge/api%2Fpool.md", "/config", "/config/mcp.srv", "/host?fetch=1",
	"/history", "/history/000003", "/doctor?fetch=1", "/doctor/knowledge.root?fetch=1", "/settings", "/nope"}

var (
	scriptTag   = regexp.MustCompile(`(?is)<script\b([^>]*)>`)
	handlerAttr = regexp.MustCompile(`(?i)\son[a-z]+\s*=`)
)

func TestNoInlineScriptStyleOrHandlers(t *testing.T) {
	l := start(t, Options{}, dataFake())
	for _, p := range allPages {
		_, body := l.get(t, p)
		for _, m := range scriptTag.FindAllStringSubmatch(body, -1) {
			if !strings.Contains(m[1], `src="/static/`) {
				t.Errorf("%s: inline script %s", p, m[0])
			}
		}
		if strings.Contains(body, "style=") || strings.Contains(body, "<style") {
			t.Errorf("%s: inline style", p)
		}
		if handlerAttr.MatchString(body) {
			t.Errorf("%s: event handler attribute %q", p, handlerAttr.FindString(body))
		}
		if strings.Contains(strings.ToLower(body), "javascript:") {
			t.Errorf("%s: javascript: URL", p)
		}
	}
}

// externalURL finds an absolute or protocol-relative URL.
var externalURL = regexp.MustCompile(`(?i)(https?:)?//[a-z0-9.-]+\.[a-z]`)

func TestNoExternalURLs(t *testing.T) {
	check := func(what, s string) {
		t.Helper()
		s = strings.ReplaceAll(s, `xmlns="http://www.w3.org/2000/svg"`, "")
		s = strings.ReplaceAll(s, `const SVGNS = 'http://www.w3.org/2000/svg';`, "") // a namespace name, never fetched
		for _, m := range externalURL.FindAllString(s, -1) {
			t.Errorf("%s: external URL %q", what, m)
		}
		if strings.Contains(s, "@import") || strings.Contains(s, "url(") {
			t.Errorf("%s: @import or url()", what)
		}
	}
	for _, dir := range []string{"static", "templates"} {
		var fsys fs.FS = staticFS
		if dir == "templates" {
			fsys = templateFS
		}
		_ = fs.WalkDir(fsys, dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, _ := fs.ReadFile(fsys, p)
			check(p, string(b))
			return nil
		})
	}
	l := start(t, Options{}, dataFake())
	for _, p := range allPages {
		_, body := l.get(t, p)
		check(p, body)
	}
}

func TestStaticBudget60KiB(t *testing.T) {
	// The classic pages' files keep their 60 KiB; the app (app.css,
	// app.js and its modules in js/) has its own 200 KiB: 192, plus 8 for
	// the Needs you cards and the phone layout (WP15, +11.8 KB, crossed
	// 192). A web WP may add 8 KiB per new screen file, up to 256 KiB; the
	// rest (56 KiB) is left for the screens still to come. The phone's
	// conversation screen (chat.js and its CSS, +19.2 KB) took it to 224;
	// the Changes screen (changes.js, its CSS, the bar item, +6.9 KB) to 231; remembering the last screen and the safe-area insets (+1.2 KB) to 233;
	// the project board's tab (board.js and its CSS, +7.9 KB) to 241.
	// Neither may parse markup from data.
	total, app := 0, 0
	for name, f := range staticByHash {
		if f.ctype == "image/png" {
			continue // the two icons are binary assets, each under 20 KB (TestManifestServed)
		}
		if strings.HasPrefix(name, "app.") || strings.HasPrefix(name, "js/") {
			app += len(f.body)
		} else {
			total += len(f.body)
		}
		if f.ctype == "" {
			t.Errorf("%s: no content type", name)
		}
	}
	// cairn.css, cairn.js, cairn.svg, app.css, the modules, sw.js, the manifest
	// and the two icons.
	if total > 60<<10 || app > 241<<10 || len(staticByHash) != 4+2+2+len(appModules(t)) {
		t.Fatalf("static: %d files, %d bytes (budget 60 KiB), app %d bytes (budget 241 KiB)", len(staticByHash), total, app)
	}
	js := string(mustStatic("cairn.js"))
	if n := strings.Count(js, "\n"); n > 400 {
		t.Errorf("cairn.js has %d lines (at most 400)", n)
	}
	for _, f := range append([]string{"cairn.js"}, appModules(t)...) {
		src := strings.ReplaceAll(string(mustStatic(f)), "const SVGNS = 'http://www.w3.org/2000/svg';", "")
		for _, bad := range []string{"eval(", "Function(", "innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "setAttribute('on",
			"http://", "https://"} {
			if strings.Contains(src, bad) {
				t.Errorf("%s uses %s", f, bad)
			}
		}
	}
	css := string(mustStatic("cairn.css"))
	for _, gone := range []string{".try", ".tour", ".demo", ".tourbtn", "IBM Plex", "fonts.googleapis"} {
		if strings.Contains(css, gone) {
			t.Errorf("cairn.css keeps %s", gone)
		}
	}
	for _, want := range []string{"system-ui", "ui-monospace", "prefers-color-scheme: dark", `[data-theme="dark"]`, "prefers-reduced-motion"} {
		if !strings.Contains(css, want) {
			t.Errorf("cairn.css lacks %s", want)
		}
	}
	if p := StaticPath("cairn.css"); !regexp.MustCompile(`^/static/cairn\.[0-9a-f]{10}\.css$`).MatchString(p) {
		t.Errorf("StaticPath: %q", p)
	}
}

// appModules are the app's ES modules: app.js, then js/*.js.
func appModules(t *testing.T) []string {
	t.Helper()
	ents, err := fs.ReadDir(staticFS, "static/js")
	if err != nil {
		t.Fatal(err)
	}
	out := []string{"app.js"}
	for _, e := range ents {
		out = append(out, "js/"+e.Name())
	}
	return out
}

// appJS is the source of every app module.
func appJS(t *testing.T) string {
	var b strings.Builder
	for _, f := range appModules(t) {
		b.Write(mustStatic(f))
	}
	return b.String()
}

// TestAppModulesLinked: app.js and its modules are served under one
// content hash with every relative import pointed at a served module, and
// every module is reached from app.js.
func TestAppModulesLinked(t *testing.T) {
	l := start(t, Options{}, nil)
	served := regexp.MustCompile(`\b(?:from|import) ?['"](/static/js/[\w.-]+\.[0-9a-f]{10}\.js)['"]`)
	reached, todo := map[string]bool{}, []string{StaticPath("app.js")}
	for len(todo) > 0 {
		p := todo[0]
		todo = todo[1:]
		if reached[p] {
			continue
		}
		reached[p] = true
		resp, body := l.get(t, p)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/javascript; charset=utf-8" ||
			resp.Header.Get("Cache-Control") != staticCache {
			t.Fatalf("%s: %d %v", p, resp.StatusCode, resp.Header)
		}
		if relativeRE.MatchString(body) {
			t.Errorf("%s keeps a relative import", p)
		}
		for _, m := range served.FindAllStringSubmatch(body, -1) {
			todo = append(todo, m[1])
		}
	}
	hash := regexp.MustCompile(`\.[0-9a-f]{10}\.js$`).FindString(StaticPath("app.js"))
	for _, f := range appModules(t) {
		if p := StaticPath(f); !reached[p] || !strings.HasSuffix(p, hash) {
			t.Errorf("%s: served as %q, reached from app.js %v", f, p, reached[p])
		}
	}
	for _, p := range []string{"/static/js/core.js", "/static/js/" + strings.TrimPrefix(StaticPath("cairn.css"), "/static/")} {
		if resp, _ := l.get(t, p); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d", p, resp.StatusCode)
		}
	}
}

// TestLinkModuleRefuses: an import of a file that is not embedded, or a
// relative import the linker cannot rewrite, is an error that names it;
// double quotes link like single ones.
func TestLinkModuleRefuses(t *testing.T) {
	b, err := linkModule("js/x.js", []byte(`import { h } from "./core.js";`+"\n"+`export { default as y } from './home.js';`))
	if err != nil || !strings.Contains(string(b), `from "`+StaticPath("js/core.js")+`"`) || !strings.Contains(string(b), `from '`+StaticPath("js/home.js")+`'`) {
		t.Errorf("%s %v", b, err)
	}
	for src, want := range map[string]string{
		`import { a } from './nosuch.js';`:   "imports js/nosuch.js, which is not embedded",
		`import { a } from '../core.js';`:    `cannot link the import "from '../core.js';"`,
		"import { a } from `./core.js`;":     "cannot link the import",
		`import { a } from './core.mjs';`:    "cannot link the import",
		`import { a } from "./wip_snap.js";`: "imports js/wip_snap.js, which is not embedded",
	} {
		if _, err := linkModule("js/x.js", []byte(src)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", src, err, want)
		}
	}
}

// TestAppImportsExported: every name a module imports from another
// (import { a, b as c } from './x.js', export { default as v } from
// './x.js') is exported by that module. A missing one is a link error in
// the browser that leaves the page blank; this finds it without one.
func TestAppImportsExported(t *testing.T) {
	importRE := regexp.MustCompile(`(?s)\b(import|export) \{([^}]*)\} from ['"](\./[\w./-]+\.js)['"]`)
	exports := map[string]map[string]bool{}
	for _, f := range appModules(t) {
		exports[f] = exportedNames(string(mustStatic(f)))
	}
	n := 0
	for _, f := range appModules(t) {
		for _, m := range importRE.FindAllStringSubmatch(string(mustStatic(f)), -1) {
			target := path.Join(path.Dir(f), m[3])
			ex, ok := exports[target]
			if !ok {
				t.Errorf("%s imports %s, which is not a module", f, target)
				continue
			}
			for _, spec := range strings.Split(m[2], ",") {
				name := strings.Fields(spec)
				if len(name) == 0 {
					continue
				}
				n++
				if !ex[name[0]] {
					t.Errorf("%s imports %s from %s, which does not export it", f, name[0], target)
				}
			}
		}
	}
	if n < 100 {
		t.Errorf("only %d imported names seen: the scan is broken", n)
	}
	if ex := exportedNames("export let A = 1, B = { c: 2, d }, E = f(g, h);\nexport default {};\nexport async function F() {}\nexport { default as G } from './g.js';"); len(ex) != 6 || !ex["A"] || !ex["B"] || !ex["E"] || !ex["default"] || !ex["F"] || !ex["G"] {
		t.Errorf("exportedNames: %v", ex)
	}
}

// exportedNames are the names module src exports: its export declarations
// (each name of export let a = 1, b = 2), export default, and the
// re-exports export { default as v } from.
func exportedNames(src string) map[string]bool {
	out := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^export (?:async )?(?:function\*?|class) (\w+)|\bas (\w+) \} from|^export (default)\b`).FindAllStringSubmatch(src, -1) {
		out[m[1]+m[2]+m[3]] = true
	}
	for _, loc := range regexp.MustCompile(`(?m)^export (?:const|let|var) `).FindAllStringIndex(src, -1) {
		// The declarators up to the ; or the end of the line, split at
		// the commas outside brackets: each name is before its =.
		depth, start := 0, loc[1]
		for i := loc[1]; i < len(src); i++ {
			c := src[i]
			switch {
			case strings.IndexByte("([{", c) >= 0:
				depth++
			case strings.IndexByte(")]}", c) >= 0:
				depth--
			case depth == 0 && (c == ',' || c == ';' || c == '\n'):
				if name := strings.Fields(strings.SplitN(src[start:i], "=", 2)[0]); len(name) > 0 {
					out[name[0]] = true
				}
				start = i + 1
			}
			if depth == 0 && (c == ';' || c == '\n') {
				break
			}
		}
	}
	return out
}

// referenceFake is the reference data set of spec §9 for the page budget:
// 30 projects of 5 panes and 2 000 notes.
func referenceFake() *viewtest.Fake {
	f := dataFake()
	var ps []workspace.Project
	var snap tmux.Snapshot
	for i := range 30 {
		id := fmt.Sprintf("project-%02d", i)
		var panes []workspace.Pane
		for j := range 5 {
			p := workspace.Pane{Title: fmt.Sprintf("pane-%d", j), Run: []string{"go", "run", "./cmd/" + id}, Restart: "on-failure"}
			if j > 0 {
				p.Split = "h"
			}
			panes = append(panes, p)
		}
		ps = append(ps, project(id, workspace.Window{Key: "main", Panes: panes}))
		snap.Sessions = append(snap.Sessions, session(id))
	}
	f.WS = view.WorkspaceData{WS: &view.Workspace{Projects: ps}, Snap: snap}
	f.NoteList = nil
	for i := range 2000 {
		f.NoteList = append(f.NoteList, note(fmt.Sprintf("project-%02d/note-%04d.md", i%30, i), fmt.Sprintf("Note about part %d of the system", i),
			knowledge.TypeDecision, fmt.Sprintf("project-%02d", i%30)))
	}
	f.Stale = view.KnowledgeStatusJSON{Notes: 2000}
	return f
}

func TestPageHTMLBudget150KiB(t *testing.T) {
	l := start(t, Options{}, referenceFake())
	for _, p := range []string{"/workspaces", "/workspaces/project-07", "/knowledge"} {
		resp, body := l.get(t, p)
		if resp.StatusCode != http.StatusOK || len(body) > 150<<10 {
			t.Errorf("%s: %d, %d bytes (budget 150 KiB)", p, resp.StatusCode, len(body))
		}
	}
	if _, body := l.get(t, "/knowledge"); strings.Count(body, `class="rowlink"`) != view.KnowledgePage || !strings.Contains(body, "more=1") {
		t.Errorf("knowledge must show one page of %d with a link to more", view.KnowledgePage)
	}
}

func TestCacheHeadersStaticVsPages(t *testing.T) {
	l := start(t, Options{}, nil)
	for _, name := range []string{"cairn.css", "cairn.js", "cairn.svg"} {
		resp, body := l.get(t, StaticPath(name))
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "public, max-age=31536000, immutable" ||
			body != string(mustStatic(name)) || resp.Header.Get("Content-Security-Policy") != csp ||
			resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: %d %v", name, resp.StatusCode, resp.Header)
		}
	}
	for name, ct := range map[string]string{"cairn.css": "text/css; charset=utf-8", "cairn.js": "text/javascript; charset=utf-8", "cairn.svg": "image/svg+xml"} {
		if resp, _ := l.get(t, StaticPath(name)); resp.Header.Get("Content-Type") != ct {
			t.Errorf("%s: %q", name, resp.Header.Get("Content-Type"))
		}
	}
	for _, p := range []string{"/static/cairn.css", "/static/cairn.js", "/static/cairn.svg", "/workspaces", "/nope"} {
		resp, _ := l.get(t, p)
		checkHeaders(t, p, resp.Header) // no-store
	}
	resp, _ := l.do(t, http.MethodGet, "/api/v1/status", "", l.bearer(), nil)
	checkHeaders(t, "api", resp.Header)
	// Without the token even a hashed file is refused.
	resp, _ = l.do(t, http.MethodGet, StaticPath("cairn.css"), "", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("static without token: %d", resp.StatusCode)
	}
}

func TestAPIErrorShape(t *testing.T) {
	src := dataFake()
	l := start(t, Options{}, src)
	bad := &viewtest.Fake{WSErr: errors.New("broken <b> \x1b[31m"), TasksErr: errDenied, HubErr: errDenied, HistErr: errDenied,
		SettingsErr: errDenied, NotesErr: errDenied, FindErr: errDenied, ConvErr: errDenied, TaskRowErr: errDenied,
		UsageErr: errDenied, DoctorErr: errDenied, HostErr: errDenied}
	lb := start(t, Options{}, bad)
	cases := []struct {
		l    *live
		path string
		code int
	}{
		{l, "/api/v1/nope", 404},
		{l, "/api/v1/", 404},
		{l, "/api/v1/status/x", 404},
		{l, "/api/v1/status?x=1", 400},
		{l, "/api/v1/plan?project=a&project=b", 400},
		{l, "/api/v1/plan?project=-rf", 400},
		{l, "/api/v1/plan?project=nope", 404},
		{l, "/api/v1/usage?by=day", 400},
		{l, "/api/v1/history?limit=x", 400},
		{l, "/api/v1/history?limit=-1", 400},
		{l, "/api/v1/doctor?scope=all", 400},
		{l, "/api/v1/conversations?archived=yes", 400},
		{l, "/api/v1/knowledge?q=%20%20", 400},
		{lb, "/api/v1/status", 500},
		{lb, "/api/v1/plan", 500},
		{lb, "/api/v1/tasks", 500},
		{lb, "/api/v1/conversations", 500},
		{lb, "/api/v1/usage", 500},
		{lb, "/api/v1/knowledge", 500},
		{lb, "/api/v1/config/status", 500},
		{lb, "/api/v1/config/diff", 500},
		{lb, "/api/v1/history", 500},
		{lb, "/api/v1/doctor", 500},
		{lb, "/api/v1/host/plan", 500},
		{lb, "/api/v1/settings", 500},
	}
	for _, c := range cases {
		resp, body := c.l.do(t, http.MethodGet, c.path, "", c.l.bearer(), nil)
		if resp.StatusCode != c.code || resp.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s: %d %q, want %d", c.path, resp.StatusCode, resp.Header.Get("Content-Type"), c.code)
			continue
		}
		checkHeaders(t, c.path, resp.Header)
		var m map[string]string
		if err := json.Unmarshal([]byte(body), &m); err != nil || len(m) != 2 || m["error"] == "" || m["fix"] == "" || !strings.HasSuffix(body, "}\n") {
			t.Errorf("%s: not {error, fix}: %s", c.path, body)
		}
		if strings.ContainsAny(body, "\x1b") || strings.Contains(body, "<b>") && !strings.Contains(body, `\u003cb\u003e`) {
			t.Errorf("%s: unsafe text: %q", c.path, body)
		}
	}
	// Each name answers 200 with JSON over the fake.
	for name := range apis {
		resp, body := l.do(t, http.MethodGet, "/api/v1/"+name, "", l.bearer(), nil)
		if resp.StatusCode != http.StatusOK || !json.Valid([]byte(body)) || !strings.HasSuffix(body, "\n") || strings.HasPrefix(body, "null") {
			t.Errorf("%s: %d %s", name, resp.StatusCode, body)
		}
	}
}

func TestStatusAPICountsEveryConversation(t *testing.T) {
	src := dataFake()
	src.AgentsData = view.AgentsStatus{Counts: map[string]int{conv.StateWorking: 1}}
	src.AllData = view.AgentsStatus{Counts: map[string]int{conv.StateWorking: 1, conv.StateStopped: 4},
		Waiting: []view.WaitingConv{}, Risky: []view.RiskyConv{}}
	l := start(t, Options{}, src)
	_, body := l.do(t, http.MethodGet, "/api/v1/status", "", l.bearer(), nil)
	var st view.StatusJSON
	if err := json.Unmarshal([]byte(body), &st); err != nil || st.Agents.Counts[conv.StateStopped] != 4 {
		t.Fatalf("status must count every conversation, as status --json: %s", body)
	}
}

// hostile is the content corpus: markup, script URLs, terminal escapes
// (CSI, OSC 52, 8-bit C1), a bidi override, NUL and invalid UTF-8.
var hostile = []string{
	"<script>alert(1)</script>",
	`"><img src=x onerror=alert(1)>`,
	"javascript:alert(1)",
	"\x1b[31mred\x1b[0m",
	"\x1b]52;c;ZXZpbA==\x07",
	"\xc2\x9b31m",
	"abc\u202edef",
	"nul\x00byte",
	"bad\xff\xfeutf8",
	"' onmouseover='x",
}

func corpus(sep string) string { return "x" + strings.Join(hostile, sep) }

// hostileFake is dataFake with the corpus in every free-text field a page
// shows: names, titles, notes, transcripts, diffs, history, checks.
func hostileFake() *viewtest.Fake {
	f := dataFake()
	h := corpus(" ")
	f.WS.WS.Projects[0].Root = h
	f.WS.WS.Projects[0].Windows[0].Panes[0].Title = h
	f.WS.WS.Projects[0].Windows[0].Panes[0].Run = []string{h}
	f.WS.Unmanaged[0].Name = h
	f.Files["api"] = []byte(corpus("\n"))
	f.TasksData.Tasks[0].Title = h
	f.TasksData.Tasks[0].Repos[0].Branch = h
	f.TasksData.Convs[0].Name = h
	f.Tails["01C1"] = view.TailJSON{ID: "01C1", Lines: []view.TailLine{{Role: "user", Text: h}, {Role: h, Text: corpus("\n")}}}
	f.Changed["01T1"] = []string{h}
	f.NoteList[0].Title, f.NoteList[0].Project = h, h
	n := f.NoteByRef["api/pool.md"]
	n.Title, n.Body, n.StaleWhy = h, corpus("\n"), h
	f.NoteByRef["api/pool.md"] = n
	f.HubData.Report.Items[0].Renderings[0].Diff = corpus("\n")
	f.HubData.Report.Items[0].Renderings[0].Path = h
	f.Hist.Events[0].Summary = h
	sh := f.Shown["000003"]
	sh.Files[0].Diff, sh.Summary = corpus("\n"), h
	f.Shown["000003"] = sh
	f.DoctorRes[2].Evidence, f.DoctorRes[2].Fix, f.DoctorRes[2].Title = h, h, h
	f.SettingList[0].Value = h
	f.Host.Root[0].Content = corpus("\n")
	f.UsageData.Groups[0].Key = h
	f.TasksData.Tasks = append(f.TasksData.Tasks, task.Task{ID: "01T9", Title: h, Slug: "h", Project: h, Status: task.StatusOpen})
	f.HubData.Report.Items = append(f.HubData.Report.Items, confighub.ItemReport{ID: "mcp.x", Kind: "mcp", Renderings: []confighub.Rendering{{Tool: h, State: h, Path: h}}})
	return f
}

var (
	tagRE  = regexp.MustCompile(`<(/?)([a-zA-Z][a-zA-Z0-9-]*)([^<>]*)>`)
	attrRE = regexp.MustCompile(`\s([^\s"'=<>/]+)(?:=("[^"]*"|'[^']*'|[^\s"'=<>` + "`" + `]+))?`)
)

// allowed are the elements and attributes the templates write; a page with
// any other came from data.
var (
	allowedTags = map[string]bool{"html": true, "head": true, "meta": true, "title": true, "link": true, "script": true, "body": true,
		"div": true, "nav": true, "a": true, "span": true, "button": true, "main": true, "section": true, "header": true,
		"p": true, "h1": true, "h3": true, "form": true, "label": true, "input": true, "table": true, "thead": true, "tbody": true,
		"tr": true, "th": true, "td": true, "ul": true, "li": true, "pre": true, "code": true, "details": true, "summary": true,
		"dl": true, "dt": true, "dd": true, "small": true, "svg": true, "ellipse": true, "select": true, "option": true}
	allowedAttrs = map[string]bool{"lang": true, "charset": true, "name": true, "content": true, "rel": true, "href": true, "type": true,
		"src": true, "defer": true, "class": true, "aria-label": true, "data-key": true, "aria-current": true, "id": true, "hidden": true,
		"data-hide": true, "data-show": true, "role": true, "data-show-prefix": true, "data-placeholder": true, "data-screen": true,
		"aria-busy": true, "aria-live": true, "data-back": true, "data-refresh": true, "data-copy": true, "data-copied": true,
		"data-wait": true, "data-action-key": true, "method": true, "action": true, "for": true, "value": true, "autocomplete": true, "scope": true,
		"aria-pressed": true, "aria-selected": true, "xmlns": true, "viewbox": true, "fill": true, "aria-hidden": true,
		"focusable": true, "cx": true, "cy": true, "rx": true, "ry": true, "opacity": true,
		"autofocus": true, "data-run": true, "data-frozen": true, "data-job": true, "data-frag": true, "data-running": true}
)

func TestContentCorpusHTML(t *testing.T) {
	l := start(t, Options{}, hostileFake())
	paths := append([]string{"/tasks/01T9", "/config/mcp.x"}, allPages...)
	for _, p := range paths {
		resp, body := l.get(t, p)
		if resp.StatusCode != http.StatusOK && p != "/nope" {
			t.Errorf("%s: %d", p, resp.StatusCode)
		}
		if !utf8.ValidString(body) {
			t.Errorf("%s: invalid UTF-8", p)
		}
		// Markup from data is text: never an element or an attribute (the
		// tag scan below), and the escapes are gone.
		for _, bad := range []string{"\x1b", "\u009b", "\u202e", "\x00", "\x07", "<script>alert", "<img"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s: %q reached the page", p, bad)
			}
		}
		for _, m := range tagRE.FindAllStringSubmatch(body, -1) {
			if !allowedTags[strings.ToLower(m[2])] {
				t.Errorf("%s: element <%s> from data", p, m[2])
			}
			for _, a := range attrRE.FindAllStringSubmatch(m[3], -1) {
				name := strings.ToLower(a[1])
				if !allowedAttrs[name] {
					t.Errorf("%s: attribute %s in %s", p, name, m[0])
				}
				if (name == "href" || name == "src" || name == "action") && !sameOrigin(strings.Trim(a[2], `"'`)) {
					t.Errorf("%s: %s=%s does not stay on this origin", p, name, a[2])
				}
			}
		}
	}
	// The JSON API carries the same corpus escaped for JSON, never raw
	// escapes or markup.
	for name := range apis {
		_, body := l.do(t, http.MethodGet, "/api/v1/"+name, "", l.bearer(), nil)
		if strings.ContainsAny(body, "\x1b\x00\x07") || strings.Contains(body, "<script>") {
			t.Errorf("api %s: unsafe: %q", name, body)
		}
	}
}

// TestPagesSurviveAPanickingSource: a bug in a screen builder fails that page
// only, with the server still serving.
func TestPagesSurviveAPanickingSource(t *testing.T) {
	src := &panicSource{Fake: dataFake()}
	l := start(t, Options{}, src)
	resp, _ := l.get(t, "/settings?wait=1")
	if resp.StatusCode == http.StatusOK {
		t.Fatalf("a panicking load answered 200")
	}
	if resp, _ := l.get(t, "/history"); resp.StatusCode != http.StatusOK {
		t.Fatalf("server stopped serving: %d", resp.StatusCode)
	}
}

type panicSource struct{ *viewtest.Fake }

func (p *panicSource) Settings(context.Context) ([]view.SettingJSON, error) { panic("settings bug") }

// sameOrigin reports whether a URL of a page stays on this origin: a path
// from the root, never a scheme or a network path (//host, /\host).
func sameOrigin(u string) bool {
	return strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//") && !strings.HasPrefix(u, `/\`)
}

func TestSameOrigin(t *testing.T) {
	for u, want := range map[string]bool{"/tasks": true, "/static/x.css": true, "//evil.example/x": false, `/\evil`: false,
		"https://x": false, "javascript:x": false, "tasks": false} {
		if sameOrigin(u) != want {
			t.Errorf("%q: %v", u, !want)
		}
	}
}

// TestPageModelSanitisesItself: the page model makes every string safe on
// its own (defence in depth): a screen built outside view, with raw
// terminal escapes in each field, renders none of them.
func TestPageModelSanitisesItself(t *testing.T) {
	h := "x\x1b[31m\x1b]52;c;ZQ==\x07\u009b1m\u202e\x00y"
	sc := view.Screen{ID: view.ScreenHistory, Title: h, Subtitle: h, Empty: h, Columns: []string{h},
		Header:   &view.Pill{Label: h, State: view.State{Word: h, Tone: view.ToneWarn}},
		Problems: []view.Problem{{Msg: h, Fix: h, Crit: true}},
		Rows:     []view.Row{{ID: "1", Cells: []string{h, h}, Sub: h, State: view.State{Word: h}, Pills: []view.Pill{{Label: h}}}},
		Panels:   []view.Panel{{Title: h, Rows: []view.Row{{Cells: []string{h}}}}},
		Actions:  []view.Action{{Label: h, Key: h, Argv: []string{h}, Disabled: h}},
		Detail: &view.Detail{Title: h, Fields: []view.Field{{Label: h, Value: h}}, Actions: []view.Action{{Label: h, Argv: []string{"x", h}}},
			Sections: []view.Section{{Title: h, Lines: []string{h}}, {Title: h, Code: true, Lines: []string{h, h}}}}}
	md := mainData{W: frameWords, Screen: "history", S: screenModel(view.ScreenHistory, view.Params{ID: "1"}, sc)}
	md.S.Actions = barOf(sc)
	md.Help = helpData{Global: view.WebKeys, Screen: md.S.Actions}
	var b strings.Builder
	if err := pageTmpl.ExecuteTemplate(&b, "main", md); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"\x1b", "\x07", "\u009b", "\u202e", "\x00"} {
		if strings.Contains(b.String(), bad) {
			t.Errorf("%q reached the page", bad)
		}
	}
}

// TestDoctorKeepsItsResult: after a run, plain /doctor shows the kept
// result with its age (spec §5.6); "has not run" only before any run.
func TestDoctorKeepsItsResult(t *testing.T) {
	src := dataFake()
	l := start(t, Options{}, src)
	if _, body := l.get(t, "/doctor"); !strings.Contains(body, esc(view.DoctorNotRun)) {
		t.Fatalf("before a run:\n%s", body)
	}
	l.get(t, "/doctor?fetch=1")
	_, body := l.get(t, "/doctor")
	if strings.Contains(body, esc(view.DoctorNotRun)) || !strings.Contains(body, esc(src.DoctorRes[0].Title)) ||
		!strings.Contains(body, esc(view.WebRanAgo(src.Now(), src.Now()))) {
		t.Fatalf("kept result missing:\n%s", body)
	}
	if _, body := l.get(t, "/doctor/knowledge.root"); !strings.Contains(body, `id="detail"`) {
		t.Errorf("kept result has no detail")
	}
	if src.Calls("Doctor") != 1 {
		t.Errorf("the kept result ran the checks again: %d", src.Calls("Doctor"))
	}
}

// TestFailedRefreshKeepsData: a refresh that fails keeps the data it had,
// with the error above it and "as of HH:MM:SS" (spec §5.7); the page
// also carries that marker, hidden, for a refresh script that fails.
func TestFailedRefreshKeepsData(t *testing.T) {
	src := dataFake()
	l := start(t, Options{}, src)
	_, body := l.get(t, "/history")
	asOf := esc(view.AsOf(src.Now()))
	if !strings.Contains(body, `<span class="pill warn" id="asof" hidden>`+asOf+`</span>`) {
		t.Errorf("no hidden as-of marker for script:\n%s", body)
	}
	src.HistErr = errDenied
	_, body = l.get(t, "/history")
	if !strings.Contains(body, esc(src.Hist.Events[0].Summary)) || !strings.Contains(body, esc(errDenied.Error())) ||
		!strings.Contains(body, `<span class="pill warn" id="asof">`+asOf+`</span>`) {
		t.Fatalf("failed refresh lost the data or the marker:\n%s", body)
	}
	// Other params are other data: nothing kept for them.
	if _, body = l.get(t, "/history?q=nomatch"); strings.Contains(body, `id="asof">`) {
		t.Errorf("a different filter showed kept data")
	}
	src.HistErr = nil
	if _, body = l.get(t, "/history"); strings.Contains(body, `id="asof">`) || strings.Contains(body, esc(errDenied.Error())) {
		t.Errorf("a good refresh kept the marker")
	}
}

// TestUnknownDetailIs404: a refused or missing note ref, or any id the
// loaded list does not have, answers 404 with the screen's problem.
func TestUnknownDetailIs404(t *testing.T) {
	l := start(t, Options{}, dataFake())
	for _, p := range []string{"/knowledge/..%2F..%2Fetc%2Fpasswd", "/knowledge/nope.md", "/workspaces/nope", "/history/999999"} {
		resp, body := l.get(t, p)
		if resp.StatusCode != http.StatusNotFound || !strings.Contains(body, `<main`) {
			t.Errorf("%s: %d", p, resp.StatusCode)
		}
	}
	if resp, _ := l.get(t, "/knowledge/api%2Fpool.md"); resp.StatusCode != http.StatusOK {
		t.Errorf("a known note: %d", resp.StatusCode)
	}
}
