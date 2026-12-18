package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/knowledge"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/run"
)

// fakeCLI is the cairn web actions run in these tests: this test binary
// re-run as the scripted fake of child_test.go, with its records and
// script in dir and a temp home (nothing real is read).
type fakeCLI struct {
	dir string
	r   *run.Runner
}

func newFakeCLI(t *testing.T) *fakeCLI {
	t.Helper()
	return newChildCLI(t, "fake", nil)
}

// newChildCLI is a runner whose cairn is this test binary in child mode
// mode (child_test.go) with a temp HOME and XDG dirs, and extra env.
func newChildCLI(t *testing.T, mode string, extra []string) *fakeCLI {
	t.Helper()
	bin, err := run.ResolveBinary()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	env := append(childEnv(t, dir), "CAIRN_WEB_CHILD="+mode, "WEB_FAKE_DIR="+dir)
	return &fakeCLI{dir: dir, r: run.NewRunner(bin, "web", "web", "", append(env, extra...))}
}

// childEnv is a child's whole environment: HOME and the XDG dirs under
// home, PATH, and nothing else (no TMUX, no tool homes).
func childEnv(t *testing.T, home string) []string {
	t.Helper()
	env := []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}
	for k, sub := range map[string]string{"XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "XDG_DATA_HOME": "data",
		"XDG_CACHE_HOME": "cache", "XDG_RUNTIME_DIR": "run"} {
		env = append(env, k+"="+filepath.Join(home, sub))
	}
	return env
}

func (f *fakeCLI) write(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// ran is every argv the fake ran, one per line.
func (f *fakeCLI) ran() []string {
	b, _ := os.ReadFile(filepath.Join(f.dir, "ran"))
	return strings.Split(strings.TrimRight(string(b), "\n"), "\n")
}

// runs are the argvs that were not previews (no --json).
func (f *fakeCLI) runs() []string {
	var out []string
	for _, l := range f.ran() {
		if l != "" && !slices.Contains(strings.Fields(l), "--json") {
			out = append(out, l)
		}
	}
	return out
}

func (f *fakeCLI) waitFile(t *testing.T, name string) {
	t.Helper()
	for range 1000 {
		if _, err := os.Stat(filepath.Join(f.dir, name)); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s never appeared", name)
}

// testTools are the agent tools a new task may start in these tests.
var testTools = []string{"claude", "codex"}

// startActions serves src with f as the runner. At the end every job is
// stopped and waited for.
func startActions(t *testing.T, o Options, src view.Source, f *fakeCLI) *live {
	t.Helper()
	l := startWith(t, o, src, func(s *Server) { s.d.Runner, s.d.Tools = f.r, testTools })
	t.Cleanup(func() {
		l.s.stopJobs()
		for range 1000 {
			if errors.Is(f.r.Cancel(), run.ErrNoJob) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Error("a job outlived the test")
	})
	return l
}

const formType = "application/x-www-form-urlencoded"

// post is POST path with form, the cookie, this server's Origin and the
// CSRF field: everything a page of this server sends.
func (l *live) post(t *testing.T, path string, form url.Values) (*http.Response, string) {
	t.Helper()
	v := url.Values{}
	for k, vs := range form {
		v[k] = slices.Clone(vs)
	}
	v.Set("csrf", CSRF(l.s.token))
	hdr := merge(l.cookie(), map[string]string{"Origin": "http://" + l.addr, "Content-Type": formType})
	return l.do(t, http.MethodPost, path, "", hdr, strings.NewReader(v.Encode()))
}

var hiddenRE = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)

// preview is GET /actions/id?q, which must answer 200, and the hidden
// fields of its confirm form.
func (l *live) preview(t *testing.T, id, q string) (url.Values, string) {
	t.Helper()
	resp, body := l.get(t, "/actions/"+id+"?"+q)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("preview %s?%s: %d\n%s", id, q, resp.StatusCode, body)
	}
	form := url.Values{}
	for _, m := range hiddenRE.FindAllStringSubmatch(body, -1) {
		form.Add(html.UnescapeString(m[1]), html.UnescapeString(m[2]))
	}
	return form, body
}

// jobOf is the job a 303 after a run leads to.
func jobOf(t *testing.T, resp *http.Response, body string) string {
	t.Helper()
	loc := resp.Header.Get("Location")
	if resp.StatusCode != http.StatusSeeOther || !regexp.MustCompile(`^/jobs/[1-9][0-9]*$`).MatchString(loc) {
		t.Fatalf("run: %d %q\n%s", resp.StatusCode, loc, body)
	}
	return loc
}

// confirm posts the confirmation form of action id and returns the job
// page it leads to.
func (l *live) confirm(t *testing.T, id string, form url.Values) string {
	t.Helper()
	resp, body := l.post(t, "/actions/"+id, form)
	return jobOf(t, resp, body)
}

// waitJob is the job page once its exit word is shown.
func (l *live) waitJob(t *testing.T, path string) string {
	t.Helper()
	for range 1000 {
		_, body := l.get(t, path)
		if !strings.Contains(body, `data-running="1"`) {
			return body
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s never ended", path)
	return ""
}

func digestOf(b string) string {
	s := sha256.Sum256([]byte(b))
	return hex.EncodeToString(s[:])
}

const planPreview = `{"ops":[{"project":"api","kind":"create-window","target":"","window":"logs","pane":"","detail":"api/logs","destructive":false,"note":false}],"load_errors":[],"notes":[]}` + "\n"

func finishPreview(notUndoable, loss bool) string {
	l := `[]`
	if loss {
		l = `["uncommitted notes.md"]`
	}
	return `{"task":"01T1","slug":"fix-login","mode":"merge","steps":[{"text":"merge task/fix-login into main","not_undoable":` +
		strconv.FormatBool(notUndoable) + `},{"text":"delete branch task/fix-login","not_undoable":false}],"loss":` + l +
		`,"blocked":[],"unmerged":[],"unpushed":[],"changed_files":["login.go"],"needs_force":` + strconv.FormatBool(loss) + "}\n"
}

// TestAllowlistIsTheConfirmActions: the web runs exactly the actions whose
// web mode is confirm (spec §5), each built by view.WebAction; never a
// trust, adopt, prune, force, sudo or restore.
func TestAllowlistIsTheConfirmActions(t *testing.T) {
	want := []string{"accounts.add", "accounts.default", "accounts.login", "agents.archive", "agents.clean", "agents.mark.important", "agents.mark.open", "agents.move", "agents.name",
		"agents.new", "agents.resume", "agents.send", "agents.switch", "agents.unarchive", "config.apply", "config.untrust", "doctor", "harness.install", "history.undo", "knowledge.archive",
		"knowledge.confirm", "note.open", "project.archive", "project.rename", "project.stop", "project.window.add", "project.window.rename", "project.window.rm",
		"task.finish", "task.new", "ws.apply", "ws.edit", "ws.keep", "ws.open", "ws.plan", "ws.up"}
	want = append(want, "agents.purge", "agents.restart", "agents.rm")
	sort.Strings(want)
	var got []string
	for id, spec := range Allowlist {
		got = append(got, id)
		if spec.ID != id {
			t.Errorf("%s: spec id %q", id, spec.ID)
		}
	}
	sort.Strings(got)
	if !slices.Equal(got, want) {
		t.Fatalf("allowlist %v, want %v", got, want)
	}
	for _, id := range got {
		for _, bad := range []string{"trust", "adopt", "prune", "force", "sudo", "restore"} {
			if strings.Contains(id, bad) && id != "config.untrust" {
				t.Errorf("%s allowlisted", id)
			}
		}
	}
	// Every screen action whose web mode is confirm is in the list, and no
	// other: the screens of the data fixture offer them.
	src := dataFake()
	for _, id := range view.Screens {
		for _, p := range []view.Params{{}, {ID: "api"}, {ID: "01T1"}, {ID: "api/pool.md"}, {ID: "mcp.srv"}, {ID: "000003"}} {
			sc, err := view.Load(t.Context(), src, id, p)
			if err != nil {
				continue
			}
			as := slices.Clone(sc.Actions)
			for _, r := range sc.Rows {
				as = append(as, r.Actions...)
			}
			if sc.Detail != nil {
				as = append(as, sc.Detail.Actions...)
			}
			for _, a := range as {
				_, listed := Allowlist[a.ID]
				// The app's own actions (the terminal UI's keys) are shown
				// as commands on the classic screens and run from the app.
				app := slices.Contains([]string{view.ActionRename, "ws.open", "ws.plan", view.ActionMove, view.ActionImportant,
					view.ActionOpen, view.ActionUnarchive, view.ActionSwitch, "ws.edit", view.ActionReply}, a.ID)
				if listed != (a.Web == view.ModeConfirm) && (!listed || !app) {
					t.Errorf("%s: web %s, allowlisted %v", a.ID, a.Web, listed)
				}
			}
		}
	}
}

// TestUnknownActionAndExtraParam400: an id the web does not run, a key the
// action does not take, a repeated or missing key: 400, nothing runs.
func TestUnknownActionAndExtraParam400(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "preview", planPreview)
	l := startActions(t, Options{}, dataFake(), f)
	for _, q := range []string{"/actions/nope", "/actions/config.trust?item=mcp.srv", "/actions/history.restore?event=000003",
		"/actions/ws.prune", "/actions/WS.UP", "/actions/ws.up%20", "/actions/ws.up?x=1", "/actions/ws.apply?project=api&project=web",
		"/actions/ws.apply?project=api&extra=1", "/actions/ws.apply?project=api&yes=1", "/actions/ws.apply?project=api&force=1",
		"/actions/ws.up?csrf=x", "/actions/ws.apply?project=api&digest=" + strings.Repeat("0", 64)} {
		resp, body := l.get(t, q)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("GET %s: %d\n%s", q, resp.StatusCode, body)
		}
	}
	form, _ := l.preview(t, "ws.apply", "project=api")
	for name, mut := range map[string]func(url.Values){
		"extra":    func(v url.Values) { v.Set("extra", "1") },
		"repeated": func(v url.Values) { v.Add("project", "api") },
		"missing":  func(v url.Values) { v.Del("project") },
		"yes":      func(v url.Values) { v.Set("yes", "1") },
		"two digests": func(v url.Values) {
			v.Add("digest", v.Get("digest"))
		},
	} {
		v := url.Values{}
		for k, vs := range form {
			v[k] = slices.Clone(vs)
		}
		mut(v)
		resp, body := l.post(t, "/actions/ws.apply", v)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("POST %s: %d\n%s", name, resp.StatusCode, body)
		}
	}
	for _, id := range []string{"nope", "config.trust", "history.restore"} {
		if resp, body := l.post(t, "/actions/"+id, url.Values{"item": {"mcp.srv"}}); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("POST %s: %d\n%s", id, resp.StatusCode, body)
		}
	}
	// A query on the POST itself is refused (the form is the only input).
	if resp, body := l.post(t, "/actions/ws.apply?project=api", form); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("POST with a query: %d\n%s", resp.StatusCode, body)
	}
	if runs := f.runs(); len(runs) != 0 {
		t.Fatalf("ran %v", runs)
	}
}

// TestIDLeadingDashOrSlash400: every kind of parameter refuses a value
// that could be read as a flag, a path or a second line.
func TestIDLeadingDashOrSlash400(t *testing.T) {
	f := newFakeCLI(t)
	l := startActions(t, Options{}, dataFake(), f)
	bad := map[string][]string{
		"ws.apply":          {"-api", "--yes", "a/b", "../api", "/api", "api\n", "api\r", "a\x00", "api\x1b[0m", "", " api", "api\u202e", "nope"},
		"agents.resume":     {"-01C1", "01C", "01C1/", "01C1\n", "login", "01c1", ""},
		"task.finish":       {"-fix-login", "fix-login/x", "fix-login\n", "01T1", "fix"},
		"knowledge.confirm": {"-x.md", "../x.md", "/etc/passwd", "api/pool.md\n", "api/none.md"},
		"config.untrust":    {"-mcp.srv", "mcp/srv", "mcp.srv\n", "nokind.x", "mcp"},
		"history.undo":      {"-000003", "00003", "0000033", "00000a", "000003\n", "../000003"},
	}
	key := map[string]string{"ws.apply": "project", "agents.resume": "conv", "task.finish": "task", "knowledge.confirm": "note",
		"config.untrust": "item", "history.undo": "event"}
	for id, vals := range bad {
		for _, v := range vals {
			q := url.Values{key[id]: {v}}
			if id == "task.finish" {
				q.Set("mode", "merge")
			}
			resp, body := l.get(t, "/actions/"+id+"?"+q.Encode())
			if resp.StatusCode != http.StatusBadRequest {
				t.Errorf("GET %s %s=%q: %d\n%s", id, key[id], v, resp.StatusCode, body)
			}
			resp, body = l.post(t, "/actions/"+id, url.Values{key[id]: {v}, "digest": {strings.Repeat("a", 64)}})
			if resp.StatusCode != http.StatusBadRequest {
				t.Errorf("POST %s %s=%q: %d\n%s", id, key[id], v, resp.StatusCode, body)
			}
		}
	}
	// Choices come from their list; a title is one line of 1–200 runes.
	newTask := url.Values{"project": {"api"}, "tool": {"claude"}, "checkout": {"worktree"}, "title": {"Fix it"}}
	for name, mut := range map[string]func(url.Values){
		"tool":         func(v url.Values) { v.Set("tool", "sh") },
		"tool flag":    func(v url.Values) { v.Set("tool", "--claude") },
		"checkout":     func(v url.Values) { v.Set("checkout", "--worktree") },
		"mode":         func(v url.Values) { v.Set("checkout", "merge") },
		"title empty":  func(v url.Values) { v.Set("title", " ") },
		"title long":   func(v url.Values) { v.Set("title", strings.Repeat("é", 201)) },
		"title line":   func(v url.Values) { v.Set("title", "Fix\nrm -rf") },
		"title escape": func(v url.Values) { v.Set("title", "Fix \x1b]52;c;aGk=\x07") },
		"project":      func(v url.Values) { v.Set("project", "-x") },
	} {
		v := url.Values{}
		for k, vs := range newTask {
			v[k] = slices.Clone(vs)
		}
		mut(v)
		if resp, body := l.get(t, "/actions/task.new?"+v.Encode()); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("task.new %s: %d\n%s", name, resp.StatusCode, body)
		}
	}
	for _, m := range []string{"force", "--merge", "squash", ""} {
		if resp, _ := l.get(t, "/actions/task.finish?task=fix-login&mode="+url.QueryEscape(m)); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("finish mode %q: %d", m, resp.StatusCode)
		}
	}
	// A title may start with "-" and hold "/": it follows "--".
	f.write(t, "preview", "{}\n")
	newTask.Set("title", "-rf / fix")
	form, body := l.preview(t, "task.new", newTask.Encode())
	if !strings.Contains(body, esc(`cairn task new --project api --tool claude --worktree -- "-rf / fix"`)) {
		t.Fatalf("task.new preview lacks the command:\n%s", body)
	}
	_ = form
	if runs := f.runs(); len(runs) != 0 {
		t.Fatalf("ran %v", runs)
	}
}

// TestArgvNeverFromRequest: a field naming the argv, flags or the command
// is refused, and what runs is exactly the action's WebArgv.
func TestArgvNeverFromRequest(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "preview", planPreview)
	l := startActions(t, Options{}, dataFake(), f)
	form, _ := l.preview(t, "ws.apply", "project=api")
	for _, k := range []string{"argv", "args", "cmd", "flags", "--prune", "command"} {
		v := url.Values{}
		for kk, vs := range form {
			v[kk] = slices.Clone(vs)
		}
		v.Set(k, "apply --prune api")
		if resp, body := l.post(t, "/actions/ws.apply", v); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("field %s: %d\n%s", k, resp.StatusCode, body)
		}
		if resp, _ := l.get(t, "/actions/ws.apply?project=api&"+url.QueryEscape(k)+"=x"); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("query %s: %d", k, resp.StatusCode)
		}
	}
	job := l.confirm(t, "ws.apply", form)
	l.waitJob(t, job)
	if runs := f.runs(); !slices.Equal(runs, []string{"sync api --yes"}) {
		t.Fatalf("ran %q", runs)
	}
	// The preview ran the action's Preview argv, and the child's history
	// origin is web.
	if ran := f.ran(); !slices.Contains(ran, "sync api --plan --json") {
		t.Fatalf("previews %q", ran)
	}
	b, _ := os.ReadFile(filepath.Join(f.dir, "origin"))
	for _, o := range strings.Fields(string(b)) {
		if o != "web" {
			t.Fatalf("CAIRN_ORIGIN %q", b)
		}
	}
}

// TestActionPOSTNeedsOriginSameSiteCSRF (Review Focus 5) on each route
// that writes: POST /actions/{id} and POST /jobs/{n}/cancel refuse a
// missing or foreign Origin, a cross-site fetch and a missing or wrong
// CSRF field with 403 before anything runs; everything right runs.
func TestActionPOSTNeedsOriginSameSiteCSRF(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "preview", planPreview)
	f.write(t, "run", "wait-int")
	l := startActions(t, Options{}, dataFake(), f)
	own := "http://" + l.addr
	form, _ := l.preview(t, "ws.up", "")
	csrf := CSRF(l.s.token)
	body := func(csrfVal string, extra url.Values) *strings.Reader {
		v := url.Values{}
		for k, vs := range extra {
			v[k] = slices.Clone(vs)
		}
		v.Del("csrf")
		if csrfVal != "" {
			v.Set("csrf", csrfVal)
		}
		return strings.NewReader(v.Encode())
	}
	cases := []struct {
		name string
		hdr  map[string]string
		csrf string
	}{
		{"no origin", map[string]string{"Content-Type": formType}, csrf},
		{"evil origin", map[string]string{"Origin": "https://evil.example", "Content-Type": formType}, csrf},
		{"other port", map[string]string{"Origin": "http://127.0.0.1:" + strconv.Itoa(l.port%60000+1), "Content-Type": formType}, csrf},
		{"cross-site", map[string]string{"Origin": own, "Sec-Fetch-Site": "cross-site", "Content-Type": formType}, csrf},
		{"same-site", map[string]string{"Origin": own, "Sec-Fetch-Site": "same-site", "Content-Type": formType}, csrf},
		{"no csrf", map[string]string{"Origin": own, "Content-Type": formType}, ""},
		{"wrong csrf", map[string]string{"Origin": own, "Content-Type": formType}, CSRF("other")},
		{"token as csrf", map[string]string{"Origin": own, "Content-Type": formType}, l.s.token},
	}
	check := func(path string, form url.Values) {
		t.Helper()
		for _, c := range cases {
			resp, rb := l.do(t, http.MethodPost, path, "", merge(l.cookie(), c.hdr), body(c.csrf, form))
			if resp.StatusCode != http.StatusForbidden || !strings.Contains(rb, view.WebForbidden) {
				t.Errorf("%s %s: %d\n%s", path, c.name, resp.StatusCode, rb)
			}
		}
	}
	check("/actions/ws.up", form)
	if runs := f.runs(); len(runs) != 0 {
		t.Fatalf("a refused POST ran %v", runs)
	}
	resp, rb := l.do(t, http.MethodPost, "/actions/ws.up", "", merge(l.cookie(),
		map[string]string{"Origin": own, "Sec-Fetch-Site": "same-origin", "Content-Type": formType}), body(csrf, form))
	job := jobOf(t, resp, rb)
	f.waitFile(t, "ready")
	check(job+"/cancel", nil)
	if _, err := os.Stat(filepath.Join(f.dir, "int")); err == nil {
		t.Fatal("a refused cancel interrupted the job")
	}
	resp, rb = l.do(t, http.MethodPost, job+"/cancel", "", merge(l.cookie(),
		map[string]string{"Origin": own, "Content-Type": formType}), body(csrf, nil))
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != job {
		t.Fatalf("cancel: %d %q\n%s", resp.StatusCode, resp.Header.Get("Location"), rb)
	}
	f.waitFile(t, "int")
}

// TestDigestMismatch409: the plan changes between the preview and the
// confirmation: 409 "The plan changed; review it again", nothing runs; a
// new preview runs.
func TestDigestMismatch409(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "preview", planPreview)
	l := startActions(t, Options{}, dataFake(), f)
	form, body := l.preview(t, "ws.apply", "project=api")
	if form.Get("digest") != digestOf(planPreview) || form.Get("project") != "api" || form.Get("csrf") != CSRF(l.s.token) {
		t.Fatalf("form %v", form)
	}
	if !strings.Contains(body, esc("cairn sync api --yes")) || !strings.Contains(body, "api/logs") {
		t.Fatalf("preview page:\n%s", body)
	}
	f.write(t, "preview", strings.Replace(planPreview, "api/logs", "api/logs2", 1))
	resp, rb := l.post(t, "/actions/ws.apply", form)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(rb, view.WebPlanChanged) {
		t.Fatalf("changed plan: %d\n%s", resp.StatusCode, rb)
	}
	if runs := f.runs(); len(runs) != 0 {
		t.Fatalf("ran %v", runs)
	}
	form, _ = l.preview(t, "ws.apply", "project=api")
	l.waitJob(t, l.confirm(t, "ws.apply", form))
	if runs := f.runs(); len(runs) != 1 {
		t.Fatalf("ran %v", runs)
	}
}

// TestKeepHandMadeRunsImportKeep: the keep action previews cairn project
// import <project> --print (read-only) and runs it with --keep.
func TestKeepHandMadeRunsImportKeep(t *testing.T) {
	f := newFakeCLI(t)
	l := startActions(t, Options{}, dataFake(), f)
	form, body := l.preview(t, "ws.keep", "project=api")
	// The fake cairn answers the preview (not --json) with the argv it got.
	if !strings.Contains(body, esc("cairn project import api --keep")) || !strings.Contains(body, "ran: project import api --print\n") {
		t.Fatalf("preview page:\n%s", body)
	}
	l.waitJob(t, l.confirm(t, "ws.keep", form))
	if ran := f.ran(); !slices.Contains(ran, "project import api --print") || !slices.Contains(ran, "project import api --keep") {
		t.Fatalf("ran %q", ran)
	}
	if resp, _ := l.get(t, "/actions/ws.keep?project=-api"); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("dash project: %d", resp.StatusCode)
	}
}

// TestDigestReplayAndNoPreview409: a confirmation needs a preview this
// server showed for exactly these parameters, once. A digest computed
// without the page, one for other parameters, and the same confirmation
// sent twice are refused with 409.
func TestDigestReplayAndNoPreview409(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "preview", planPreview)
	l := startActions(t, Options{}, dataFake(), f)
	// The right digest, but no preview was shown.
	resp, rb := l.post(t, "/actions/ws.apply", url.Values{"project": {"api"}, "digest": {digestOf(planPreview)}})
	if resp.StatusCode != http.StatusConflict || !strings.Contains(rb, view.WebPlanChanged) {
		t.Fatalf("no preview: %d\n%s", resp.StatusCode, rb)
	}
	// No digest at all.
	if resp, rb := l.post(t, "/actions/ws.apply", url.Values{"project": {"api"}}); resp.StatusCode != http.StatusConflict {
		t.Fatalf("no digest: %d\n%s", resp.StatusCode, rb)
	}
	// The preview of web, confirmed for api.
	form, _ := l.preview(t, "ws.apply", "project=web")
	form.Set("project", "api")
	if resp, rb := l.post(t, "/actions/ws.apply", form); resp.StatusCode != http.StatusConflict {
		t.Fatalf("other params: %d\n%s", resp.StatusCode, rb)
	}
	if runs := f.runs(); len(runs) != 0 {
		t.Fatalf("ran %v", runs)
	}
	form, _ = l.preview(t, "ws.apply", "project=api")
	l.waitJob(t, l.confirm(t, "ws.apply", form))
	resp, rb = l.post(t, "/actions/ws.apply", form)
	if resp.StatusCode != http.StatusConflict || !strings.Contains(rb, view.WebPlanChanged) {
		t.Fatalf("replay: %d\n%s", resp.StatusCode, rb)
	}
	if runs := f.runs(); len(runs) != 1 {
		t.Fatalf("ran %v", runs)
	}
}

// TestDigestIndependentOfQueryOrder: the parameters in any order (the ?t=
// redirect sorts them) are the same preview.
func TestDigestIndependentOfQueryOrder(t *testing.T) {
	f := newFakeCLI(t)
	l := startActions(t, Options{}, dataFake(), f)
	form, _ := l.preview(t, "task.new", "title=Fix+it&tool=codex&project=api&checkout=here")
	raw := "checkout=here&csrf=" + CSRF(l.s.token) + "&digest=" + form.Get("digest") + "&project=api&title=Fix+it&tool=codex"
	parts := strings.Split(raw, "&")
	slices.Reverse(parts)
	hdr := merge(l.cookie(), map[string]string{"Origin": "http://" + l.addr, "Content-Type": formType})
	resp, rb := l.do(t, http.MethodPost, "/actions/task.new", "", hdr, strings.NewReader(strings.Join(parts, "&")))
	l.waitJob(t, jobOf(t, resp, rb))
	if runs := f.runs(); !slices.Equal(runs, []string{"task new --project api --tool codex --here -- Fix it"}) {
		t.Fatalf("ran %q", runs)
	}
}

// TestFormCompletesAnAction: the new task and the finish without their
// fields show a GET form (no digest, nothing runs) whose fields come from
// the server.
func TestFormCompletesAnAction(t *testing.T) {
	f := newFakeCLI(t)
	l := startActions(t, Options{}, dataFake(), f)
	resp, body := l.get(t, "/actions/task.new")
	if resp.StatusCode != http.StatusOK || strings.Contains(body, `name="digest"`) || !strings.Contains(body, `method="get"`) ||
		!strings.Contains(body, `<option value="codex">`) || !strings.Contains(body, `<option value="web">`) ||
		!strings.Contains(body, `<option value="here">`) || !strings.Contains(body, `name="title"`) {
		t.Fatalf("new task form: %d\n%s", resp.StatusCode, body)
	}
	resp, body = l.get(t, "/actions/task.finish?task=fix-login")
	if resp.StatusCode != http.StatusOK || strings.Contains(body, `name="digest"`) || !strings.Contains(body, `<option value="abandon">`) ||
		!strings.Contains(body, `<input type="hidden" name="task" value="fix-login">`) {
		t.Fatalf("finish form: %d\n%s", resp.StatusCode, body)
	}
	// A wrong field is still refused, not asked for again.
	if resp, _ := l.get(t, "/actions/task.finish?task=-x"); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad task with a missing mode: %d", resp.StatusCode)
	}
	if len(f.ran()) > 1 || f.ran()[0] != "" {
		t.Fatalf("ran %q", f.ran())
	}
}

// TestNotUndoableNeedsSlug: a finish with a not-undoable step marks it
// crit and needs the task slug typed; Back is the default control.
func TestNotUndoableNeedsSlug(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "preview", finishPreview(true, false))
	l := startActions(t, Options{}, dataFake(), f)
	form, body := l.preview(t, "task.finish", "task=fix-login&mode=merge")
	for _, want := range []string{`<span class="pill crit">` + view.WebNotUndoable + `</span>`, view.WebConfirmSlug, `name="confirm"`,
		esc("cairn task finish fix-login --merge --yes"), "login.go"} {
		if !strings.Contains(body, want) {
			t.Errorf("preview lacks %q", want)
		}
	}
	back, run := strings.Index(body, `data-back autofocus`), strings.Index(body, `type="submit"`)
	if back < 0 || run < 0 || back > run {
		t.Errorf("Back is not the first, focused control:\n%s", body)
	}
	for _, c := range []string{"", "fix", "FIX-LOGIN", "01T1", "fix-login "} {
		v := url.Values{}
		for k, vs := range form {
			v[k] = slices.Clone(vs)
		}
		if c != "" {
			v.Set("confirm", c)
		}
		resp, rb := l.post(t, "/actions/task.finish", v)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(rb, esc(view.WebConfirmWrong)) {
			t.Errorf("confirm %q: %d\n%s", c, resp.StatusCode, rb)
		}
	}
	if runs := f.runs(); len(runs) != 0 {
		t.Fatalf("ran %v", runs)
	}
	form, _ = l.preview(t, "task.finish", "task=fix-login&mode=merge")
	form.Set("confirm", "fix-login")
	l.waitJob(t, l.confirm(t, "task.finish", form))
	if runs := f.runs(); !slices.Equal(runs, []string{"task finish fix-login --merge --yes"}) {
		t.Fatalf("ran %q", runs)
	}
	// Undoable steps only: no slug asked.
	f.write(t, "preview", finishPreview(false, false))
	_, body = l.preview(t, "task.finish", "task=fix-login&mode=abandon")
	if strings.Contains(body, `name="confirm"`) {
		t.Fatal("an undoable finish asks for the slug")
	}
}

// TestFinishWithLossRefusedOnWeb: a finish that would lose work or is
// blocked is never run from the web: the run button is replaced by the
// sentence and the terminal command; a POST is refused with 409.
func TestFinishWithLossRefusedOnWeb(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "preview", finishPreview(true, true))
	l := startActions(t, Options{}, dataFake(), f)
	form, body := l.preview(t, "task.finish", "task=fix-login&mode=merge")
	want := view.WebFinishRefused("fix-login", "merge")
	if want != "This would lose work or is blocked; run cairn task finish fix-login --merge in a terminal" {
		t.Fatalf("sentence %q", want)
	}
	if !strings.Contains(body, esc(want)) || strings.Contains(body, `type="submit"`) || form.Get("digest") != "" {
		t.Fatalf("refused finish offers a run:\n%s", body)
	}
	blocked := strings.Replace(finishPreview(false, false), `"blocked":[]`, `"blocked":["conversation login is running"]`, 1)
	blocked = strings.Replace(blocked, `"mode":"merge"`, `"mode":"pr"`, 1)
	f.write(t, "preview", blocked)
	if _, body := l.preview(t, "task.finish", "task=fix-login&mode=pr"); !strings.Contains(body, esc(view.WebFinishRefused("fix-login", "pr"))) {
		t.Fatalf("blocked finish:\n%s", body)
	}
	// A POST with the refused preview's digest.
	f.write(t, "preview", finishPreview(true, true))
	resp, rb := l.post(t, "/actions/task.finish", url.Values{"task": {"fix-login"}, "mode": {"merge"},
		"digest": {digestOf(finishPreview(true, true))}, "confirm": {"fix-login"}})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("POST: %d\n%s", resp.StatusCode, rb)
	}
	if runs := f.runs(); len(runs) != 0 {
		t.Fatalf("ran %v", runs)
	}
}

// TestUndoRegrantRefusedOnWeb: an undo that gives approvals back is
// refused server-side (WebDisabled) with the terminal command.
func TestUndoRegrantRefusedOnWeb(t *testing.T) {
	f := newFakeCLI(t)
	src := dataFake()
	src.Regrant = map[string][]string{"000003": {"mcp.srv"}}
	l := startActions(t, Options{}, src, f)
	resp, body := l.get(t, "/actions/history.undo?event=000003")
	if resp.StatusCode != http.StatusOK || strings.Contains(body, `type="submit"`) || strings.Contains(body, `name="digest"`) ||
		!strings.Contains(body, esc("cairn undo 000003")) || !strings.Contains(body, "in a terminal") {
		t.Fatalf("regrant undo: %d\n%s", resp.StatusCode, body)
	}
	resp, rb := l.post(t, "/actions/history.undo", url.Values{"event": {"000003"}, "digest": {digestOf("{}\n")}})
	if resp.StatusCode != http.StatusConflict || !strings.Contains(rb, "in a terminal") {
		t.Fatalf("POST: %d\n%s", resp.StatusCode, rb)
	}
	if len(f.ran()) != 1 || f.ran()[0] != "" {
		t.Fatalf("ran %q", f.ran())
	}
	// Without regrants the undo previews history show and runs.
	f = newFakeCLI(t)
	l = startActions(t, Options{}, dataFake(), f)
	f.write(t, "preview", `{"id":"000003","ts":"2026-12-09T12:00:00Z","kind":"config untrust","summary":"config untrust mcp.srv","origin":"","undone":false,"latest":true,"files":[{"path":"/h/trust.json","diff":"- mcp.srv\n"}]}`+"\n")
	form, body := l.preview(t, "history.undo", "event=000003")
	if !strings.Contains(body, "- mcp.srv") {
		t.Fatalf("undo preview lacks the diff:\n%s", body)
	}
	l.waitJob(t, l.confirm(t, "history.undo", form))
	if runs := f.runs(); !slices.Equal(runs, []string{"undo 000003"}) {
		t.Fatalf("ran %q", runs)
	}
}

// TestTrustNeverRunsFromWeb: trust is not an action of the web; the Agent
// config detail shows what cairn config trust --preview shows and the
// command that approves it on a terminal.
func TestTrustNeverRunsFromWeb(t *testing.T) {
	if _, ok := Allowlist["config.trust"]; ok {
		t.Fatal("config.trust is allowlisted")
	}
	f := newFakeCLI(t)
	f.write(t, "preview", `{"item":"mcp.srv","renderings":[{"tool":"codex","target":"/h/.codex/config.toml#mcp_servers.srv",`+
		`"prompt":"mcp.srv for codex\n  command line (one argument per line):\n    \"srv-mcp\"\n","trusted":false,"hidden":true}],`+
		`"unrendered":[],"command":"cairn config trust mcp.srv"}`+"\n")
	l := startActions(t, Options{}, dataFake(), f)
	for _, q := range []string{"/actions/config.trust?item=mcp.srv", "/actions/config.trust"} {
		if resp, _ := l.get(t, q); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("GET %s: %d", q, resp.StatusCode)
		}
	}
	if resp, _ := l.post(t, "/actions/config.trust", url.Values{"item": {"mcp.srv"}, "digest": {digestOf("{}\n")}}); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("POST: %d", resp.StatusCode)
	}
	resp, body := l.get(t, "/config/mcp.srv")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detail: %d", resp.StatusCode)
	}
	for _, want := range []string{view.WebTrustTitle, esc(`    "srv-mcp"`), esc(view.TrustHiddenNote), esc(view.WebTrustWhere("cairn config trust mcp.srv"))} {
		if !strings.Contains(body, want) {
			t.Errorf("detail lacks %q", want)
		}
	}
	if strings.Contains(body, `href="/actions/config.trust`) {
		t.Error("the trust command links to a run")
	}
	for _, r := range f.ran() {
		if r != "" && r != "config trust mcp.srv --preview --json" {
			t.Errorf("ran %q", r)
		}
	}
}

// TestActionBarLinksToPreview: an action the web runs opens its preview
// from the page; one it does not stays a command block.
func TestActionBarLinksToPreview(t *testing.T) {
	f := newFakeCLI(t)
	l := startActions(t, Options{}, dataFake(), f)
	for page, want := range map[string][]string{
		"/workspaces/api":          {`href="/actions/ws.apply?project=api"`, `href="/actions/ws.up"`},
		"/tasks/01T1":              {`href="/actions/task.finish?task=fix-login"`, `href="/actions/task.new"`},
		"/knowledge/api%2Fpool.md": {`href="/actions/knowledge.confirm?note=api%2Fpool.md"`},
		"/config/mcp.srv":          {`href="/actions/config.apply?item=mcp.srv"`},
		"/history/000003":          {`href="/actions/history.undo?event=000003"`},
		"/tasks?tab=Conversations": {`href="/actions/agents.resume?conv=01C`},
	} {
		_, body := l.get(t, page)
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s lacks %s", page, w)
			}
		}
		if strings.Contains(body, "/actions/ws.open") || strings.Contains(body, "/actions/config.trust") ||
			strings.Contains(body, "/actions/history.restore") || strings.Contains(body, "/actions/config.adopt") {
			t.Errorf("%s links a show-only action", page)
		}
	}
	// Each link's query is the action's own parameters: it previews.
	f.write(t, "preview", "{}\n")
	for _, q := range []string{"ws.apply?project=api", "knowledge.confirm?note=api%2Fpool.md", "config.apply?item=mcp.srv"} {
		if resp, body := l.get(t, "/actions/"+q); resp.StatusCode != http.StatusOK {
			t.Errorf("%s: %d\n%s", q, resp.StatusCode, body)
		}
	}
}

// TestReadOnlyEveryPOST403: --read-only refuses every write, its checks
// passed, before anything runs; the action bar stays command blocks and
// the preview pages are not served.
func TestReadOnlyEveryPOST403(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "preview", planPreview)
	l := startActions(t, Options{ReadOnly: true}, dataFake(), f)
	for _, p := range []string{"/actions/ws.up", "/actions/ws.apply", "/actions/nope", "/jobs/1/cancel", "/workspaces"} {
		resp, body := l.post(t, p, url.Values{"project": {"api"}, "digest": {digestOf(planPreview)}})
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, view.WebReadOnly) {
			t.Errorf("POST %s: %d\n%s", p, resp.StatusCode, body)
		}
	}
	if resp, body := l.get(t, "/actions/ws.apply?project=api"); resp.StatusCode != http.StatusForbidden || !strings.Contains(body, view.WebReadOnly) {
		t.Errorf("GET preview: %d\n%s", resp.StatusCode, body)
	}
	_, body := l.get(t, "/workspaces/api")
	if strings.Contains(body, "/actions/") || !strings.Contains(body, esc("cairn sync api")) {
		t.Errorf("read-only page links an action:\n%s", body)
	}
	if len(f.ran()) != 1 || f.ran()[0] != "" {
		t.Fatalf("ran %q", f.ran())
	}
}

// TestInsecureRemoteEveryPOST403: a server listening beyond loopback is
// read-only: every action and cancel is refused.
func TestInsecureRemoteEveryPOST403(t *testing.T) {
	f := newFakeCLI(t)
	s, err := New(Options{Listen: "192.0.2.1", InsecureRemote: true}, Deps{Source: dataFake(), Dirs: testDirs(t), Runner: f.r, Stderr: &syncBuf{}})
	if err != nil {
		t.Fatal(err)
	}
	s.bound(8123)
	h := s.Handler()
	for _, host := range []string{"192.0.2.1:8123", "127.0.0.1:8123"} {
		for _, p := range []string{"/actions/ws.up", "/actions/ws.apply", "/jobs/1/cancel"} {
			r := httptest.NewRequest(http.MethodPost, p, strings.NewReader("project=api&csrf="+CSRF(s.token)))
			r.Host = host
			r.Header.Set("Authorization", "Bearer "+s.token)
			r.Header.Set("Origin", "http://"+host)
			r.Header.Set("Content-Type", formType)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), view.WebReadOnly) {
				t.Errorf("%s %s: %d %s", host, p, rec.Code, rec.Body)
			}
		}
	}
	if len(f.ran()) != 1 || f.ran()[0] != "" {
		t.Fatalf("ran %q", f.ran())
	}
}

// TestPreviewFailedRefuses: a preview that exits non-zero offers no run.
func TestPreviewFailedRefuses(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "preview", "cairn: no project api\n")
	f.write(t, "preview.exit", "1")
	l := startActions(t, Options{}, dataFake(), f)
	form, body := l.preview(t, "ws.apply", "project=api")
	if !strings.Contains(body, esc(view.WebPreviewFailed)) || strings.Contains(body, `type="submit"`) || form.Get("digest") != "" ||
		!strings.Contains(body, "no project api") {
		t.Fatalf("failed preview:\n%s", body)
	}
	if resp, _ := l.post(t, "/actions/ws.apply", url.Values{"project": {"api"}, "digest": {digestOf("cairn: no project api\n")}}); resp.StatusCode != http.StatusConflict {
		t.Fatalf("POST: %d", resp.StatusCode)
	}
	if runs := f.runs(); len(runs) != 0 {
		t.Fatalf("ran %v", runs)
	}
}

// TestPreviewRedacted: the preview page and its digest are over the
// sanitised, redacted output, never a secret or an escape.
func TestPreviewRedacted(t *testing.T) {
	f := newFakeCLI(t)
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	out := `{"items":[{"id":"mcp.srv","kind":"mcp","layer":"user","source":"hub.toml:6","renderings":[{"tool":"codex","scope":"user",` +
		`"path":"/h/.codex/config.toml","key":"","ownership":"entry","state":"pending","executable":false,"trusted":true,` +
		`"tracked_by_git":false,"diff":"+ token = \"` + tok + `\"\n+ \u001b]52;c;aGk=\u0007x\n","fix":""}]}],"skipped":[],"problems":[]}` + "\n"
	// A token split by a JSON-escaped ESC survives the redaction of the
	// raw output; decoded and sanitised it would be whole again.
	out = strings.Replace(out, `"fix":""`, `"fix":"gh\u001b[0mp_`+strings.Repeat("Ab1", 12)+`"`, 1)
	f.write(t, "preview", "\x1b[31m"+out)
	l := startActions(t, Options{}, dataFake(), f)
	form, body := l.preview(t, "config.apply", "item=mcp.srv")
	if strings.Contains(body, tok) || strings.Contains(body, "Ab1Ab1Ab1") || strings.Contains(body, "\x1b") || strings.Contains(body, "\x07") {
		t.Fatalf("preview leaks:\n%s", body)
	}
	if form.Get("digest") == digestOf("\x1b[31m"+out) || len(form.Get("digest")) != 64 {
		t.Fatalf("digest over the raw output: %q", form.Get("digest"))
	}
	l.waitJob(t, l.confirm(t, "config.apply", form))
	if runs := f.runs(); !slices.Equal(runs, []string{"config apply --item mcp.srv --yes"}) {
		t.Fatalf("ran %q", runs)
	}
}

// TestAllowlistDoesNotRunWithoutRunner: a server without a runner refuses
// actions instead of failing.
func TestAllowlistDoesNotRunWithoutRunner(t *testing.T) {
	l := start(t, Options{}, dataFake())
	if resp, _ := l.get(t, "/actions/ws.up"); resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("GET: %d", resp.StatusCode)
	}
	if resp, _ := l.post(t, "/actions/ws.up", url.Values{"digest": {digestOf("{}\n")}}); resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("POST: %d", resp.StatusCode)
	}
	_, body := l.get(t, "/workspaces")
	if strings.Contains(body, "/actions/") {
		t.Fatal("a page without a runner links actions")
	}
}

// TestRunHrefRoundTrip: the link of every action a screen offers names
// parameters that rebuild exactly that action: the preview runs what the
// command block shows (the forms add the new task's fields and the finish
// mode).
func TestRunHrefRoundTrip(t *testing.T) {
	src := dataFake()
	for _, n := range src.NoteList { // every listed note exists
		if _, ok := src.NoteByRef[n.Ref]; !ok {
			src.NoteByRef[n.Ref] = knowledge.Note{Summary: n}
		}
	}
	seen := 0
	for _, id := range view.Screens {
		for _, p := range []view.Params{{}, {ID: "api"}, {ID: "01T1"}, {ID: "api/pool.md"}, {ID: "mcp.srv"}, {ID: "000003"}, {Tab: "Conversations"}} {
			sc, err := view.Load(t.Context(), src, id, p)
			if err != nil {
				continue
			}
			as := slices.Clone(sc.Actions)
			for _, r := range sc.Rows {
				as = append(as, r.Actions...)
			}
			if sc.Detail != nil {
				as = append(as, sc.Detail.Actions...)
			}
			for _, a := range as {
				href := runHref(a)
				if (href != "") != (a.WebArgv() != nil && Allowlist[a.ID].ID != "") {
					t.Errorf("%s %q: href %q", a.ID, a.Argv, href)
				}
				if href == "" {
					continue
				}
				seen++
				u, err := url.Parse(href)
				if err != nil || u.Path != "/actions/"+a.ID {
					t.Fatalf("%s: %q", a.ID, href)
				}
				spec, _ := (&Server{d: Deps{Tools: testTools}}).specOf(a.ID)
				params, err := ValidateParams(t.Context(), spec, u.Query(), src)
				var missing *MissingError
				if errors.As(err, &missing) {
					continue // a form asks the rest
				}
				if err != nil {
					t.Fatalf("%s: %v", href, err)
				}
				b, err := view.WebAction(t.Context(), src, a.ID, params)
				if err != nil || !slices.Equal(b.WebArgv(), a.WebArgv()) || !slices.Equal(b.Preview, a.Preview) {
					t.Errorf("%s: rebuilt %q %q, shown %q %q", href, b.WebArgv(), b.Preview, a.WebArgv(), a.Preview)
				}
			}
		}
	}
	if seen < 8 {
		t.Fatalf("only %d links checked", seen)
	}
}

// TestActionPagesMarkupFromTemplatesOnly: hostile text in a preview and in
// a job's output is text on the page, never an element, an attribute or
// an escape.
func TestActionPagesMarkupFromTemplatesOnly(t *testing.T) {
	f := newFakeCLI(t)
	h := `<script>alert(1)</script><img src=x onerror=alert(1)>"'&` + "\x1b[2J\u202e\x07"
	pj := `{"ops":[{"project":"api","kind":"create-window","detail":` + strconvQuote(h) + `}],"load_errors":[{"file":` + strconvQuote(h) + `,"error":"x"}],"notes":[]}` + "\n"
	f.write(t, "preview", pj)
	l := startActions(t, Options{}, dataFake(), f)
	form, preview := l.preview(t, "ws.apply", "project=api")
	_, formPage := l.get(t, "/actions/task.new")
	job := l.confirm(t, "ws.apply", form)
	jobPage := l.waitJob(t, job)
	for name, body := range map[string]string{"preview": preview, "form": formPage, "job": jobPage} {
		for _, bad := range []string{"\x1b", "\u202e", "\x07", "<script>alert", "<img"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s: %q reached the page", name, bad)
			}
		}
		for _, m := range tagRE.FindAllStringSubmatch(body, -1) {
			if !allowedTags[strings.ToLower(m[2])] {
				t.Errorf("%s: element <%s>", name, m[2])
			}
			for _, a := range attrRE.FindAllStringSubmatch(m[3], -1) {
				if n := strings.ToLower(a[1]); !allowedAttrs[n] {
					t.Errorf("%s: attribute %s in %s", name, n, m[0])
				}
			}
		}
	}
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// TestRevParam: rev is lowercase hex revisions separated by commas, on
// the actions that change an item; any other value is refused.
func TestRevParam(t *testing.T) {
	spec, _ := (&Server{d: Deps{Tools: testTools}}).specOf("ws.apply")
	if !slices.ContainsFunc(spec.Params, func(p ParamSpec) bool { return p.Name == "rev" }) {
		t.Fatal("ws.apply takes no rev")
	}
	src := dataFake()
	for _, bad := range []string{"-x", "AB", "a,,b", "a b", "a/b"} {
		q := url.Values{"project": {"api"}, "rev": {bad}}
		if _, err := ValidateParams(t.Context(), spec, q, src); err == nil {
			t.Errorf("rev %q accepted", bad)
		}
	}
	q := url.Values{"project": {"api"}, "rev": {"0af3"}}
	if p, err := ValidateParams(t.Context(), spec, q, src); err != nil || p["rev"] != "0af3" {
		t.Fatalf("rev 0af3: %v %v", p, err)
	}
}

// A job that exits 3 with --expect-rev says its item changed elsewhere;
// another exit 3 keeps its usual word.
func TestJobViewChangedElsewhere(t *testing.T) {
	s := &Server{}
	j := &run.Job{ID: 1, Argv: []string{"agent", "mark", "--expect-rev=a1", "01C1", "open"}, Done: true, Code: 3}
	if jv := s.jobViewOf(j); jv.Word != view.WebJobChanged {
		t.Fatalf("word %q", jv.Word)
	}
	j.Argv = []string{"config", "apply", "--exit-code"}
	if jv := s.jobViewOf(j); jv.Word != run.ExitWord(3) {
		t.Fatalf("word %q", jv.Word)
	}
}
