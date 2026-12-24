package cli

import (
	"context"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
	"github.com/mrqwer/cairn/v4/internal/hub/hubcli"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// testHubServer runs a hub on a temp data dir; it returns the data dir and URL.
func testHubServer(t *testing.T) (string, string) {
	t.Helper()
	data := t.TempDir()
	h, closeFn, err := hub.NewHandler(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(func() { closeFn(); ts.Close() })
	return data, ts.URL
}

// jsonHub joins the fixture home to a fresh hub as quinn (qa), with bob (backend) and one
// bug handoff from quinn to backend that bob's agent opened a fact point on.
func jsonHub(t *testing.T, _ *jsonFix) {
	t.Helper()
	data, url := testHubServer(t)
	ctx := context.Background()
	join := func(name, role string) (string, string) {
		code, err := hub.Invite(data, name, role, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		_, _, p, a, err := (&client.Client{URL: url}).Join(ctx, code)
		if err != nil {
			t.Fatal(err)
		}
		return p, a
	}
	qp, qa := join("quinn", "qa")
	_, ba := join("bob", "backend")
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := hubcli.SaveToken(dirs.State, hubcli.Token{URL: url, Member: "quinn", Role: "qa", Person: qp, Agent: qa}); err != nil {
		t.Fatal(err)
	}
	v, err := (&client.Client{URL: url, Token: qp}).Create(ctx, client.NewHandoff{To: "backend", Kind: "bug", Ref: "SHOP-42",
		Title: "Cart total off by one cent", Spec: "# Context\nCart\n# What is needed\nRound half-up\n"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&client.Client{URL: url, Token: ba}).Post(ctx, v.ID, handoff.Message{Op: "open", PKind: "question", Class: "fact",
		Text: "Total in cents?", Evidence: []handoff.Evidence{{Ref: "cart/total.go:42"}}}); err != nil {
		t.Fatal(err)
	}
}

// cairn hub join stores the tokens under the state dir and hub.url in cairn.toml (an
// undoable settings change); cairn handoff then works against it.
func TestHubJoinWritesSetting(t *testing.T) {
	dir := hostTestEnv(t)
	data, url := testHubServer(t)
	code, err := hub.Invite(data, "fay", "frontend", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	out, err := runHost(t, "", "hub", "join", url, code)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "joined "+url+" as fay (frontend)") || !strings.Contains(out, "settings: hub.url = "+url) {
		t.Fatalf("join: %s", out)
	}
	if got := readFile(t, dir+"/config/cairn/cairn.toml"); !regexp.MustCompile(`(?m)^url = '` + regexp.QuoteMeta(url) + `'`).MatchString(got) {
		t.Fatalf("cairn.toml:\n%s", got)
	}
	if fi, err := os.Stat(dir + "/state/cairn/hub/token.json"); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token: %v %v", fi, err)
	}
	if out, err := runHost(t, "", "settings", "hub.url"); err != nil || out != url+"\n" {
		t.Fatalf("settings: %q %v", out, err)
	}
	if out, err := runHost(t, "", "handoff", "ls"); err != nil || out != "no handoffs\n" {
		t.Fatalf("ls: %q %v", out, err)
	}
	// A bad hub.url is refused by settings validation.
	if _, err := runHost(t, "", "settings", "hub.url", "ftp://x"); err == nil {
		t.Fatal("ftp hub.url accepted")
	}
}
