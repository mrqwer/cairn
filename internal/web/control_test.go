package web

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/view"
)

// The control surface on the web: each action previews the exact cairn
// command it runs (the session stop also its --plan output), the
// destructive ones are marked so the page asks, and a run with the
// digest runs exactly that argv.
func TestAppControlActions(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "run", "ok")
	l := startActions(t, Options{}, dataFake(), f)
	cases := []struct {
		id, q, cmd string
		destroys   bool
	}{
		{view.ActionRestart, "conv=01C1", "cairn agent restart 01C1 --yes", true},
		{view.ActionRm, "conv=01C1", "cairn agent rm 01C1", true},
		{view.ActionPurge, "conv=01C1", "cairn agent rm 01C1 --purge --yes", true},
		{view.ActionStop, "project=api", "cairn project stop api --yes", true},
		{view.ActionWindowAdd, "project=api&name=logs", "cairn project window add api logs", false},
		{view.ActionWindowRm, "project=api&window=logs", "cairn project window rm api logs", true},
		{view.ActionWindowRename, "project=api&window=logs&name=journal", "cairn project window rename api logs journal", false},
		{view.ActionProjectRename, "project=api&name=backend", "cairn project rename api backend", false},
		{view.ActionProjectArchive, "project=api", "cairn project archive api", true},
	}
	var want []string
	for _, c := range cases {
		doc := appPreview(t, l, c.id, c.q)
		if doc.Command != c.cmd || doc.Digest == "" || doc.Refuse != "" || doc.Destroys != c.destroys {
			t.Fatalf("%s: %+v", c.id, doc)
		}
		if c.id == view.ActionStop && doc.PreviewCmd != "cairn project stop api --plan" {
			t.Fatalf("stop preview: %+v", doc)
		}
		form, _ := url.ParseQuery(c.q)
		form.Set("digest", doc.Digest)
		resp, body := l.post(t, "/ui/action/"+c.id, form)
		var job uiJob
		if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &job) != nil || job.Command != c.cmd {
			t.Fatalf("%s run: %d %s", c.id, resp.StatusCode, body)
		}
		waitAppJob(t, l, job.ID)
		want = append(want, c.cmd[len("cairn "):])
	}
	runs := f.runs()
	for _, w := range want {
		if !slices.Contains(runs, w) {
			t.Errorf("never ran %q (ran %q)", w, runs)
		}
	}
	// The restart of a working conversation names its state in the confirm.
	if doc := appPreview(t, l, view.ActionRestart, "conv=01C3"); !strings.Contains(doc.Label, "now working") {
		t.Errorf("restart of a working conversation: %+v", doc)
	}
	// A window name that could be read as a flag or a path is refused.
	for _, q := range []string{"project=api&name=-x", "project=api&name=a/b", "project=nope&name=x"} {
		if resp, _ := l.get(t, "/ui/action/"+view.ActionWindowAdd+"?"+q); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d", q, resp.StatusCode)
		}
	}
}

// A stop whose plan names unsaved work (or the server's own session)
// runs only with the project id typed, and then with --force.
func TestAppStopUnsavedWork(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "run", "ok")
	f.write(t, "plan", "would close the tmux session api of project api (2 windows)\n  "+view.StopUnsaved+"window editor (pane %3) runs nvim\nnot undoable\n")
	l := startActions(t, Options{}, dataFake(), f)
	doc := appPreview(t, l, view.ActionStop, "project=api")
	if doc.Command != "cairn project stop api --yes --force" || doc.ConfirmTyp != view.WebConfirmProject || !strings.Contains(doc.Preview, "runs nvim") {
		t.Fatalf("preview: %+v", doc)
	}
	form := url.Values{"project": {"api"}, "digest": {doc.Digest}}
	for _, typed := range []string{"", "nope"} {
		if typed != "" {
			form.Set("confirm", typed)
		}
		if resp, body := l.post(t, "/ui/action/"+view.ActionStop, form); resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("confirm %q: %d %s", typed, resp.StatusCode, body)
		}
	}
	doc = appPreview(t, l, view.ActionStop, "project=api")
	form.Set("digest", doc.Digest)
	form.Set("confirm", "api")
	resp, body := l.post(t, "/ui/action/"+view.ActionStop, form)
	var job uiJob
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &job) != nil || job.Command != doc.Command {
		t.Fatalf("run: %d %s", resp.StatusCode, body)
	}
	waitAppJob(t, l, job.ID)
	if !slices.Contains(f.runs(), "project stop api --yes --force") {
		t.Fatalf("ran %q", f.runs())
	}
}

// control.js checks a window name or project id with the server's rule
// (view.CheckID) before it asks: the same names pass both.
func TestControlJSNameMatchesServer(t *testing.T) {
	b, err := fs.ReadFile(staticFS, "static/js/control.js")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`const NAME = '([^']+)';`).FindSubmatch(b)
	if m == nil {
		t.Fatal("control.js: no NAME")
	}
	re := regexp.MustCompile(string(m[1]))
	for _, s := range []string{"logs", "a", "web-2", "x_y", "Logs", "LOGS", "-x", "_x", "a/b", "a b", "", strings.Repeat("a", 63), strings.Repeat("a", 64), "é"} {
		if js, srv := re.MatchString(s), view.CheckID(s) == nil; js != srv {
			t.Errorf("%q: control.js %v, server %v", s, js, srv)
		}
	}
}
