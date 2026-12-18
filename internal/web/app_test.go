package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/usage"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/view/run"
)

// TestAppState: /ui/state is the home view model (projects in config
// order with their conversations most relevant first), every
// conversation and the one key map; nothing in it is unsanitised.
func TestAppState(t *testing.T) {
	l := start(t, Options{}, dataFake())
	resp, body := l.get(t, "/ui/state")
	var st uiState
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &st) != nil {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if len(st.Projects) != 2 || st.Projects[0].ID != "api" || len(st.Convs) == 0 || len(st.Keys) != len(view.KeyMap) {
		t.Fatalf("state: %+v", st)
	}
	if !slices.Contains(st.Projects[0].Convs, "01C1") {
		t.Errorf("api lacks 01C1: %v", st.Projects[0].Convs)
	}
	for _, c := range st.Convs {
		if c.ID == "01C1" && (c.Label != "login" || c.Tool != "claude" || c.At == 0) {
			t.Errorf("01C1: %+v", c)
		}
	}
	resp, body = l.get(t, "/ui/tail?conv=01C1")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "session cookie") {
		t.Errorf("tail: %d %s", resp.StatusCode, body)
	}
	if resp, _ := l.get(t, "/ui/tail?conv=../x"); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("tail of a path: %d", resp.StatusCode)
	}
}

// TestAppStateRouteHint: a conversation whose account is at 90 % of a
// limit carries routing's hint and the account to preselect (§8.6).
func TestAppStateRouteHint(t *testing.T) {
	f := dataFake()
	f.TasksData.Routes = &view.Routes{Suggest: true, Names: map[string][]string{"claude": {"main", "work"}},
		Report: usage.Report{Accounts: []usage.Account{
			{Tool: "claude", Name: "main", State: usage.StateOK, Windows: []usage.Window{{Label: "5h", Percent: 92}}, FetchedAt: time.Now()},
			{Tool: "claude", Name: "work", State: usage.StateOK, Windows: []usage.Window{{Label: "7d", Percent: 31}}, FetchedAt: time.Now()},
		}}}
	l := start(t, Options{}, f)
	_, body := l.get(t, "/ui/state")
	var st uiState
	if json.Unmarshal([]byte(body), &st) != nil {
		t.Fatal(body)
	}
	for _, c := range st.Convs {
		want := ""
		if c.Tool == "claude" {
			want = "↷ work · limits 31%"
		}
		if c.Route != want || (want != "" && c.RouteAccount != "work") {
			t.Errorf("%s (%s): route %q %q, want %q", c.ID, c.Tool, c.Route, c.RouteAccount, want)
		}
	}
}

// appPreview is GET /ui/action/id?q answered 200.
func appPreview(t *testing.T, l *live, id, q string) uiPreviewDoc {
	t.Helper()
	resp, body := l.get(t, "/ui/action/"+id+"?"+q)
	var doc uiPreviewDoc
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &doc) != nil {
		t.Fatalf("preview %s?%s: %d %s", id, q, resp.StatusCode, body)
	}
	return doc
}

// TestAppActionRunsTheCommandShown: the app's preview names the exact
// command; the run with its digest runs exactly that argv as a job, which
// /ui/jobs then lists with its output and exit; a second run of the same
// preview is refused.
func TestAppActionRunsTheCommandShown(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "run", "ok")
	l := startActions(t, Options{}, dataFake(), f)
	for _, c := range []struct{ id, q, cmd string }{
		{view.ActionImportant, "convs=01C1%2C01C3", "cairn agent mark 01C1 01C3 important"},
		{view.ActionMove, "convs=01C1&project=web", "cairn agent move 01C1 --project=web"},
		{view.ActionRename, "conv=01C1&name=new+name", `cairn agent name 01C1 "new name"`},
		{"ws.open", "project=api", "cairn open api"},
	} {
		doc := appPreview(t, l, c.id, c.q)
		if doc.Command != c.cmd || doc.Digest == "" || doc.Refuse != "" {
			t.Fatalf("%s: %+v", c.id, doc)
		}
		form, _ := url.ParseQuery(c.q)
		form.Set("digest", doc.Digest)
		resp, body := l.post(t, "/ui/action/"+c.id, form)
		var job uiJob
		if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &job) != nil || job.Command != c.cmd {
			t.Fatalf("%s run: %d %s", c.id, resp.StatusCode, body)
		}
		waitAppJob(t, l, job.ID)
		if resp, body := l.post(t, "/ui/action/"+c.id, form); resp.StatusCode != http.StatusConflict || !strings.Contains(body, view.WebPlanChanged) {
			t.Errorf("%s replay: %d %s", c.id, resp.StatusCode, body)
		}
	}
	runs := f.runs()
	want := []string{"agent mark 01C1 01C3 important", "agent move 01C1 --project=web", "agent name 01C1 new name", "open api"}
	if !slices.Equal(runs, want) {
		t.Fatalf("ran %q, want %q", runs, want)
	}
}

func waitAppJob(t *testing.T, l *live, id int) uiJob {
	t.Helper()
	for range 500 {
		_, body := l.get(t, "/ui/jobs")
		var js []uiJob
		_ = json.Unmarshal([]byte(body), &js)
		for _, j := range js {
			if j.ID == id && j.Done {
				if j.Ended < j.Started || j.Word == "" {
					t.Errorf("job %+v", j)
				}
				return j
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job %d never ended", id)
	return uiJob{}
}

// appActions are the actions the app added, with valid parameters.
var appActions = map[string]string{
	view.ActionRename: "conv=01C1&name=x", view.ActionMove: "convs=01C1&project=none", view.ActionImportant: "convs=01C1",
	view.ActionOpen: "convs=01C1", view.ActionUnarchive: "convs=01C1", "agents.archive": "convs=01C1,01C3",
	view.ActionNewConv: "project=api&tool=claude", "ws.open": "project=api", "ws.plan": "project=api", view.ActionNote: "project=api",
	view.ActionClean: "project=none", view.ActionDoctor: "", view.ActionSwitch: "conv=01C1&account=work",
	view.ActionAccountAdd: "tool=claude&account=work", view.ActionAccountLogin: "tool=claude&account=work",
	view.ActionAccountDefault: "tool=claude&account=work&project=api", "ws.edit": "project=api", view.ActionReply: "conv=01C1&text=yes",
}

// TestAppActionsPreviewTheirArgv: each app action, with valid
// parameters, previews the exact cairn command it runs.
func TestAppActionsPreviewTheirArgv(t *testing.T) {
	f := newFakeCLI(t)
	l := startActions(t, Options{}, dataFake(), f)
	want := map[string]string{
		view.ActionNewConv:        "cairn agent new claude --project=api --now",
		view.ActionSwitch:         "cairn agent switch 01C1 --account=work",
		view.ActionAccountAdd:     "cairn account add claude work --no-login",
		view.ActionAccountLogin:   "cairn account login claude work",
		view.ActionAccountDefault: "cairn account default claude work --project api",
	}
	for id, cmd := range want {
		if doc := appPreview(t, l, id, appActions[id]); doc.Command != cmd || doc.Digest == "" {
			t.Errorf("%s: %+v", id, doc)
		}
	}
	// Routing (§8.6): the web switches to auto as the CLI does.
	if doc := appPreview(t, l, view.ActionSwitch, "conv=01C1&account=auto"); doc.Command != "cairn agent switch 01C1 --account=auto" {
		t.Errorf("switch auto: %+v", doc)
	}
	if resp, body := l.get(t, "/ui/action/"+view.ActionNewConv+"?project=api&tool=bash"); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("a tool the server does not know: %d %s", resp.StatusCode, body)
	}
	for _, q := range []string{"tool=Claude&account=work", "tool=claude&account=-x", "tool=claude&account=a/b"} {
		if resp, body := l.get(t, "/ui/action/"+view.ActionAccountAdd+"?"+q); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d %s", q, resp.StatusCode, body)
		}
	}
}

// TestAppCrossOriginPOSTRefusedForEveryAction: for every action the app
// added, a POST from another origin, a cross-site fetch or one without
// the CSRF field is 403 and runs nothing, on the app's route and the
// classic one; a read-only server refuses both the preview and the run.
func TestAppCrossOriginPOSTRefusedForEveryAction(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "run", "ok")
	l := startActions(t, Options{}, dataFake(), f)
	own := "http://" + l.addr
	for id, q := range appActions {
		form, _ := url.ParseQuery(q)
		form.Set("digest", strings.Repeat("0", 64))
		for _, hdr := range []map[string]string{
			{"Origin": "https://evil.example", "Content-Type": formType},
			{"Origin": "http://127.0.0.1:" + strconv.Itoa(l.port%60000+1), "Content-Type": formType},
			{"Origin": own, "Sec-Fetch-Site": "cross-site", "Content-Type": formType},
			{"Content-Type": formType},
		} {
			v := url.Values{}
			for k, vs := range form {
				v[k] = vs
			}
			v.Set("csrf", CSRF(l.s.token))
			for _, path := range []string{"/ui/action/" + id, "/actions/" + id} {
				resp, body := l.do(t, http.MethodPost, path, "", merge(l.cookie(), hdr), strings.NewReader(v.Encode()))
				if resp.StatusCode != http.StatusForbidden {
					t.Errorf("%s %v: %d %s", path, hdr, resp.StatusCode, body)
				}
			}
		}
		resp, _ := l.do(t, http.MethodPost, "/ui/action/"+id, "", merge(l.cookie(), map[string]string{"Origin": own, "Content-Type": formType}),
			strings.NewReader(form.Encode()))
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s without csrf: %d", id, resp.StatusCode)
		}
	}
	if runs := f.runs(); len(runs) != 0 {
		t.Fatalf("a refused POST ran %v", runs)
	}
	ro := start(t, Options{ReadOnly: true}, dataFake())
	for id, q := range appActions {
		if resp, _ := ro.get(t, "/ui/action/"+id+"?"+q); resp.StatusCode != http.StatusForbidden {
			t.Errorf("read-only preview %s: %d", id, resp.StatusCode)
		}
		if resp, _ := ro.post(t, "/ui/action/"+id, url.Values{}); resp.StatusCode != http.StatusForbidden {
			t.Errorf("read-only run %s: %d", id, resp.StatusCode)
		}
	}
}

// TestAppBulkParams: a bulk action takes exact ids, each once, and no
// more than maxConvs; a move takes a project or none.
func TestAppBulkParams(t *testing.T) {
	f := newFakeCLI(t)
	l := startActions(t, Options{}, dataFake(), f)
	for _, q := range []string{"convs=01C", "convs=01C1,01C1", "convs=01C1,", "convs=-x", "convs=01C1&project=nope", "convs=01C1&project=a/b"} {
		resp, body := l.get(t, "/ui/action/"+view.ActionMove+"?"+q)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d %s", q, resp.StatusCode, body)
		}
	}
	if doc := appPreview(t, l, view.ActionMove, "convs=01C1"); !slices.Equal(doc.Missing, []string{"project"}) {
		t.Errorf("missing: %+v", doc)
	}
}

// TestAppAccounts: GET /ui/accounts is cairn account ls --json, run
// read-only, with its command; a bad answer is 502 naming the command.
func TestAppAccounts(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "preview", `[{"tool":"claude","name":"main","logged_in":true,"running":2,"dir":"/h/.claude","default":true,"projects":[]},`+
		`{"tool":"claude","name":"work\u001b[31m","logged_in":false,"running":0,"dir":"/d/work","default":false,"projects":["api"]}]`)
	l := startActions(t, Options{}, dataFake(), f)
	resp, body := l.get(t, "/ui/accounts")
	var doc struct {
		Command  string      `json:"command"`
		Accounts []uiAccount `json:"accounts"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &doc) != nil || doc.Command != "cairn account ls --json" ||
		len(doc.Accounts) != 2 || doc.Accounts[0].Running != 2 || strings.Contains(doc.Accounts[1].Name, "\x1b") || doc.Accounts[1].Projects[0] != "api" {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if ran := f.ran(); ran[len(ran)-1] != "account ls --json" {
		t.Fatalf("ran %v", ran)
	}
	f.write(t, "preview", "nope")
	if resp, body := l.get(t, "/ui/accounts"); resp.StatusCode != http.StatusBadGateway || !strings.Contains(body, "account ls --json") {
		t.Fatalf("bad answer: %d %s", resp.StatusCode, body)
	}
}

// TestAppCommandNamesTheSocket: when the server runs its commands on
// another tmux server, the line shown (and copied) says --socket.
func TestAppCommandNamesTheSocket(t *testing.T) {
	f := newFakeCLI(t)
	bin, err := run.ResolveBinary()
	if err != nil {
		t.Fatal(err)
	}
	f.r = run.NewRunner(bin, "web", "web", "work", append(childEnv(t, f.dir), "CAIRN_WEB_CHILD=fake", "WEB_FAKE_DIR="+f.dir))
	l := startActions(t, Options{}, dataFake(), f)
	if doc := appPreview(t, l, "ws.open", "project=api"); doc.Command != "cairn --socket work open api" {
		t.Fatalf("%+v", doc)
	}
}

// TestAppUsage: GET /ui/usage is the usage cache, every string a safe
// line; an old cache, or ?refresh=1, asks for a refresh.
func TestAppUsage(t *testing.T) {
	var asked atomic.Int32
	l := startWith(t, Options{}, nil, func(s *Server) { s.d.RefreshUsage = func(bool) { asked.Add(1) } })
	if resp, body := l.get(t, "/ui/usage"); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"accounts": []`) || asked.Load() != 1 {
		t.Fatalf("%d %q asked %d", resp.StatusCode, body, asked.Load())
	}
	r := usage.Report{UpdatedAt: time.Now(), Accounts: []usage.Account{{Tool: "claude", Name: "work\x1b[31m", Email: "w@example.com", State: usage.StateOK,
		Windows: []usage.Window{{Label: "5h", Percent: 91, ResetsAt: time.UnixMilli(1797343200000)}, {Label: "7d", Percent: 20}}, Running: 1}}}
	if err := usage.Save(l.s.d.Dirs, r); err != nil {
		t.Fatal(err)
	}
	resp, body := l.get(t, "/ui/usage")
	var doc struct {
		UpdatedAt int64            `json:"updated_at"`
		Accounts  []uiUsageAccount `json:"accounts"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &doc) != nil || len(doc.Accounts) != 1 || asked.Load() != 1 {
		t.Fatalf("%d %s asked %d", resp.StatusCode, body, asked.Load())
	}
	a := doc.Accounts[0]
	if strings.Contains(a.Name, "\x1b") || a.Worst != 91 || a.Windows[0].ResetsAt != 1797343200000 || a.Windows[1].ResetsAt != 0 || a.Running != 1 || doc.UpdatedAt == 0 {
		t.Fatalf("%+v", doc)
	}
	if l.get(t, "/ui/usage?refresh=1"); asked.Load() != 2 {
		t.Fatalf("asked %d", asked.Load())
	}
	if a.Email != "w@example.com" {
		t.Fatalf("%+v", a)
	}
	// A remote (plain-HTTP) listener serves no address.
	rl := startWith(t, Options{}, nil, func(s *Server) { s.remote, s.d.Dirs = true, l.s.d.Dirs })
	if _, body := rl.get(t, "/ui/usage"); strings.Contains(body, "example.com") || !strings.Contains(body, "work") {
		t.Fatalf("%s", body)
	}
}

// TestAppStateCtx: /ui/state carries each conversation's context use,
// its tone, its compactions and whether its state was observed.
func TestAppStateCtx(t *testing.T) {
	f := dataFake()
	f.TasksData.Ctx = map[string]view.ConvCtx{"01C1": {Pct: 96, Tokens: 192000, Window: 200000, Compactions: 1}}
	f.TasksData.Observed = map[string]bool{"01C1": true}
	l := start(t, Options{}, f)
	_, body := l.get(t, "/ui/state")
	var st uiState
	if err := json.Unmarshal([]byte(body), &st); err != nil {
		t.Fatal(err)
	}
	for _, c := range st.Convs {
		switch {
		case c.ID == "01C1" && (c.Ctx != "96%" || c.CtxTone != "crit" || c.Compactions != 1 || !c.Observed):
			t.Errorf("01C1: %+v", c)
		case c.ID != "01C1" && (c.Ctx != "" || c.CtxTone != "" || c.Observed):
			t.Errorf("%s: %+v", c.ID, c)
		}
	}
}
