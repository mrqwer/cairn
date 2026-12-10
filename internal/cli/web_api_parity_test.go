package cli

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/web"
)

// webAPICase is one /api/v1 document and the CLI command whose --json
// stdout it must equal byte for byte.
type webAPICase struct {
	api   string
	args  []string
	setup func(t *testing.T, f *jsonFix)
}

// webAPICases cover every /api/v1 name (spec §8.4) and each parameter.
var webAPICases = []webAPICase{
	{api: "status", args: []string{"status", "--json"}, setup: idleConvs},
	{api: "plan", args: []string{"plan", "--json"}},
	{api: "plan?project=demo", args: []string{"plan", "demo", "--json"}},
	{api: "plan?project=old", args: []string{"plan", "old", "--json"}},
	{api: "tasks", args: []string{"task", "ls", "--json"}},
	{api: "conversations", args: []string{"agents", "ls", "--json"}},
	{api: "conversations?archived=1", args: []string{"agents", "ls", "--archived", "--json"}},
	{api: "usage", args: []string{"agents", "usage", "--json"}},
	{api: "usage?by=project", args: []string{"agents", "usage", "--by", "project", "--json"}},
	{api: "knowledge", args: []string{"knowledge", "ls", "--json"}},
	{api: "knowledge?q=login", args: []string{"knowledge", "find", "login", "--json"}},
	{api: "config/status", args: []string{"config", "status", "--json"}},
	{api: "config/diff", args: []string{"config", "diff", "--json"}},
	{api: "history", args: []string{"history", "--json"}},
	{api: "history?limit=1", args: []string{"history", "-n", "1", "--json"}},
	{api: "doctor?scope=workspace", args: []string{"doctor", "workspace", "--json"}},
	{api: "doctor?scope=knowledge", args: []string{"doctor", "knowledge", "--json"}},
	{api: "doctor?scope=confighub", args: []string{"doctor", "confighub", "--json"}},
	{api: "host/plan", args: []string{"host", "plan", "--json"}, setup: jsonHostStubs},
	{api: "settings", args: []string{"config", "explain", "--json"}},
}

// idleConvs adds conversations that are not live: one stopped and one
// whose tool lock is gone while its record says working. status --json
// counts both (as stopped); the live-only counts of the Now line do not.
func idleConvs(t *testing.T, f *jsonFix) {
	t.Helper()
	s := testStore(f.dir)
	putLive(t, s, conv.Conversation{ID: "01JW00000000000000000000S1", Tool: "claude", Name: "idle", Project: "demo",
		State: conv.StateStopped, LastActivityAt: jsonT0, CreatedAt: jsonT0}, false)
	putLive(t, s, conv.Conversation{ID: "01JW00000000000000000000D1", Tool: "claude", Name: "gone", Project: "demo",
		State: conv.StateWorking, StateSource: "hook", LastActivityAt: jsonT0, CreatedAt: jsonT0}, false)
}

// TestWebAPIMatchesCLIJSON: each /api/v1 document is exactly what the CLI
// prints with --json on the same home, through the same seams: the web
// server is built over the view environment cairn web builds (viewEnv).
// The reference fixture has a stopped and an archived conversation beside
// the live ones, so status counts every conversation as the CLI does.
func TestWebAPIMatchesCLIJSON(t *testing.T) {
	names := map[string]bool{}
	for _, c := range webAPICases {
		name, _, _ := strings.Cut(c.api, "?")
		names[name] = true
		t.Run(c.api, func(t *testing.T) {
			f := jsonFixture(t)
			if c.setup != nil {
				c.setup(t, f)
			}
			want, _, err := runSplit(t, c.args...)
			var ee *ExitError
			if err != nil && !errors.As(err, &ee) {
				t.Fatalf("cairn %s: %v", strings.Join(c.args, " "), err)
			}
			got := webGet(t, "/api/v1/"+c.api)
			if got != want {
				t.Fatalf("/api/v1/%s differs from cairn %s:\n--- api\n%s\n--- cli\n%s", c.api, strings.Join(c.args, " "), got, want)
			}
		})
	}
	for _, name := range []string{"status", "plan", "tasks", "conversations", "usage", "knowledge", "config/status", "config/diff",
		"history", "doctor", "host/plan", "settings"} {
		if !names[name] {
			t.Errorf("no parity case for /api/v1/%s", name)
		}
	}
}

// TestWebStatusCountsStoppedConversations is the carried check: the
// counts of /api/v1/status are those of cairn status --json (every
// conversation), not the live-only counts of the Now line.
func TestWebStatusCountsStoppedConversations(t *testing.T) {
	idleConvs(t, jsonFixture(t))
	got := webGet(t, "/api/v1/status")
	if !strings.Contains(got, `"stopped": 2`) {
		t.Fatalf("status must count the stopped conversation:\n%s", got)
	}
}

// webGet is GET path from a web server over cairn web's view environment,
// with its token, and the 200 body.
func webGet(t *testing.T, path string) string {
	t.Helper()
	e, err := baseEnv()
	if err != nil {
		t.Fatal(err)
	}
	s, err := web.New(web.Options{}, web.Deps{Source: view.NewSource(e), Dirs: e.Dirs, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := s.Listen()
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = "127.0.0.1:" + strconv.Itoa(s.Port())
	req.Header.Set("Authorization", "Bearer "+s.Token())
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("%s: %d %v\n%s", path, rec.Code, rec.Header(), rec.Body.String())
	}
	return rec.Body.String()
}
