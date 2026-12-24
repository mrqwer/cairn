package hubcli

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/hub"
)

type team struct {
	t    *testing.T
	data string
	url  string
}

func newTeam(t *testing.T) *team {
	t.Helper()
	data := t.TempDir()
	h, closeFn, err := hub.NewHandler(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(h)
	t.Cleanup(func() { closeFn(); ts.Close() })
	return &team{t: t, data: data, url: ts.URL}
}

// person is one member's machine: its own state dir and hub.url setting.
type person struct {
	t     *testing.T
	state string
	url   string
	env   Env
}

func newPerson(t *testing.T) *person {
	p := &person{t: t, state: t.TempDir()}
	p.env = Env{Prog: "cairn", StateDir: func() (string, error) { return p.state, nil },
		URL:    func() (string, error) { return p.url, nil },
		SetURL: func(_ *cobra.Command, u string) error { p.url = u; return nil }}
	return p
}

func (p *person) run(stdin string, args ...string) (string, error) {
	p.t.Helper()
	root := &cobra.Command{Use: "cairn", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(NewCmds(p.env)...)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetIn(strings.NewReader(stdin))
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func (p *person) must(args ...string) string {
	p.t.Helper()
	out, err := p.run("", args...)
	if err != nil {
		p.t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return out
}

var codeRE = regexp.MustCompile(`[A-Z2-7]{5}-[A-Z2-7]{5}`)

func (tm *team) join(name, role string) *person {
	tm.t.Helper()
	admin := newPerson(tm.t)
	out := admin.must("hub", "invite", name, "--role", role, "--data", tm.data)
	code := codeRE.FindString(out)
	if code == "" || !strings.Contains(out, "cairn hub join <hub url> "+code) {
		tm.t.Fatalf("invite output %q", out)
	}
	p := newPerson(tm.t)
	out = p.must("hub", "join", tm.url, code)
	if !strings.Contains(out, "joined "+tm.url+" as "+name+" ("+role+")") || p.url != tm.url {
		tm.t.Fatalf("join output %q, url %q", out, p.url)
	}
	return p
}

func write(t *testing.T, name, s string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const spec = "# Context\nCart\n# What is needed\nRound\n# Contract\nGET /cart\n# Acceptance criteria\nok\n# Out of scope\nnone\n"

func TestJoinStoresTokens(t *testing.T) {
	tm := newTeam(t)
	p := tm.join("quinn", "qa")
	fi, err := os.Stat(TokenPath(p.state))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file %v %v", fi, err)
	}
	if di, _ := os.Stat(filepath.Dir(TokenPath(p.state))); di.Mode().Perm() != 0o700 {
		t.Fatalf("token dir %v", di.Mode())
	}
	tok, err := LoadToken(p.state)
	if err != nil || tok.Member != "quinn" || tok.Person == "" || tok.Agent == "" || tok.Person == tok.Agent {
		t.Fatalf("token %+v %v", tok, err)
	}
	out := p.must("hub", "status")
	for _, want := range []string{"member  quinn (qa)", "status  ok", "inbox   0 open"} {
		if !strings.Contains(out, want) {
			t.Errorf("status lacks %q:\n%s", want, out)
		}
	}
	if out := p.must("hub", "members"); !strings.Contains(out, "quinn") || !strings.Contains(out, "qa") {
		t.Fatalf("members %q", out)
	}
	// hub.url pointing elsewhere is an error, not a silent switch.
	p.url = "https://other.example"
	if _, err := p.run("", "hub", "status"); err == nil || !strings.Contains(err.Error(), "join again") {
		t.Fatalf("url mismatch: %v", err)
	}
	// Errors that need no hub.
	q := newPerson(t)
	if _, err := q.run("", "handoff", "ls"); err == nil || !strings.Contains(err.Error(), "cairn hub join") {
		t.Fatalf("not joined: %v", err)
	}
	if _, err := q.run("", "hub", "join", "ftp://x", "AAAAA-AAAAA"); err == nil || !strings.Contains(err.Error(), "not a hub URL") {
		t.Fatalf("bad url: %v", err)
	}
	if _, err := q.run("", "hub", "join", tm.url, "AAAAA-AAAAA"); err == nil || !strings.Contains(err.Error(), "unknown or already used") {
		t.Fatalf("bad code: %v", err)
	}
	if _, err := q.run("", "hub", "invite", "backend", "--data", tm.data); err == nil || !strings.Contains(err.Error(), "role name") {
		t.Fatalf("name == role: %v", err)
	}
	if _, err := q.run("", "hub", "serve", "--data", t.TempDir()); err == nil || !strings.Contains(err.Error(), "needs TLS") {
		t.Fatalf("serve without TLS: %v", err)
	}
	if out := q.must("hub", "remove", "quinn", "--data", tm.data); !strings.Contains(out, "removed quinn") {
		t.Fatal(out)
	}
	if _, err := p.run("", "hub", "status"); err == nil {
		t.Fatal("removed member still works")
	}
}

// The team flow through the CLI: qa files a bug to backend, a fact point is answered and
// resolved, both accept; backend sends frontend a direct spec with a contract and verify_by
// qa; frontend accepts "yes, if"; qa gets the verify handoff and closes it.
func TestTeamFlow(t *testing.T) {
	tm := newTeam(t)
	qa := tm.join("quinn", "qa")
	be := tm.join("bob", "backend")
	fe := tm.join("fay", "frontend")

	out := qa.must("handoff", "send", "--to", "backend", "--kind", "bug", "--ref", "SHOP-42",
		"--title", "Cart total off by one cent", "--spec", write(t, "bug.md", "# Context\nonly this\n"))
	if !strings.Contains(out, "sent #1 to backend (submitted)") || !strings.Contains(out, `warning: missing section "What is needed"`) {
		t.Fatalf("send: %q", out)
	}
	out = be.must("handoff", "ls", "--inbox")
	if !regexp.MustCompile(`#1\s+submitted\s+bug\s+quinn → backend\s+waiting on backend \d+s\s+Cart total off by one cent`).MatchString(out) {
		t.Fatalf("bob inbox:\n%s", out)
	}
	be.must("handoff", "reply", "#1", "--op", "open", "--point-kind", "question", "--class", "fact",
		"--text", "Rounded half-up?", "--evidence", "cart/total.go:42=uses math.Floor")
	qa.must("handoff", "reply", "1", "--op", "answer", "--point", "1", "--text", "half-up", "--evidence", "SHOP-42")
	out = be.must("handoff", "reply", "1", "--op", "resolve", "--point", "1", "--text", "half-up")
	if !strings.Contains(out, "#1 final-call: waiting on you") {
		t.Fatalf("resolve: %q", out)
	}
	out = be.must("handoff", "show", "1")
	for _, want := range []string{
		"#1 Cart total off by one cent  [bug, final-call]", "from quinn → backend (taken by bob)", "ref SHOP-42",
		"--- spec (revision 1 of 1, by quinn) ---", "#1 [resolved] question/fact by bob (rev 1): Rounded half-up?",
		"evidence: cart/total.go:42 uses math.Floor", "→ half-up", "--- thread ---", "bob  open #1: Rounded half-up?",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	be.must("handoff", "accept", "1")
	if out := qa.must("handoff", "accept", "1"); !strings.Contains(out, "#1 completed") {
		t.Fatalf("accept: %q", out)
	}

	out, err := be.run(spec, "handoff", "send", "--to", "fay", "--title", "Show rounded total", "--spec", "-", "--contract",
		write(t, "api.yaml", "openapi: 3.1.0\n"), "--parent", "#1", "--verify-by", "qa", "--direct", "--ref", "SHOP-42", "--due", "2026-12-26")
	if err != nil || !strings.Contains(out, "sent #2 to fay (final-call)") || strings.Contains(out, "warning") {
		t.Fatalf("direct send: %q %v", out, err)
	}
	if out := fe.must("handoff", "show", "2"); !strings.Contains(out, "due 2026-12-26") || !strings.Contains(out, "parent #1") {
		t.Fatalf("show direct:\n%s", out)
	}
	if out := fe.must("handoff", "contract", "2"); out != "openapi: 3.1.0\n" {
		t.Fatalf("contract %q", out)
	}
	fe.must("handoff", "accept", "2", "--if", "two decimals everywhere")
	out = qa.must("handoff", "ls", "--inbox")
	if !strings.Contains(out, "#3") || !strings.Contains(out, "verify") || !strings.Contains(out, "fay → qa") || !strings.Contains(out, "Verify: Show rounded total") {
		t.Fatalf("qa inbox:\n%s", out)
	}
	out = qa.must("handoff", "show", "3")
	if !strings.Contains(out, "- [ ] two decimals everywhere") || !strings.Contains(out, "--- contract ---\nopenapi: 3.1.0") || !strings.Contains(out, "parent #2") {
		t.Fatalf("verify show:\n%s", out)
	}
	if out := qa.must("handoff", "accept", "3"); !strings.Contains(out, "#3 completed") {
		t.Fatal(out)
	}
	if out := qa.must("handoff", "ls", "--inbox"); out != "no handoffs\n" {
		t.Fatalf("qa inbox after: %s", out)
	}

	// A decision point decided by option number; reject; JSON output.
	out = fe.must("handoff", "send", "--to", "bob", "--title", "Paging", "--spec", write(t, "s.md", spec))
	id := regexp.MustCompile(`sent #(\d+)`).FindStringSubmatch(out)[1]
	be.must("handoff", "reply", id, "--op", "open", "--point-kind", "proposal", "--class", "decision", "--text", "Page size?",
		"--option", "20", "--option", "50")
	if out := fe.must("handoff", "decide", id, "1", "2"); !strings.Contains(out, "final-call") {
		t.Fatalf("decide: %q", out)
	}
	if out := be.must("handoff", "show", id, "--json"); !strings.Contains(out, `"resolution": "50"`) || !strings.Contains(out, `"waiting_on": "bob"`) {
		t.Fatalf("json: %s", out)
	}
	if out := be.must("handoff", "reject", id, "--text", "not now"); !strings.Contains(out, "rejected") {
		t.Fatal(out)
	}
	if _, err := be.run("", "handoff", "accept", id); err == nil || !strings.Contains(err.Error(), "409") {
		t.Fatalf("accept after reject: %v", err)
	}
	if _, err := fe.run("", "handoff", "contract", id); err == nil || !strings.Contains(err.Error(), "no contract") {
		t.Fatalf("no contract: %v", err)
	}
}

func TestTerminalSafe(t *testing.T) {
	tm := newTeam(t)
	qa := tm.join("quinn", "qa")
	tm.join("bob", "backend")
	qa.must("handoff", "send", "--to", "backend", "--title", "evil \x1b]0;pwned\x07 title", "--spec", write(t, "s.md", "x\x1b[2J\ny"))
	out := qa.must("handoff", "show", "1")
	if strings.ContainsAny(out, "\x1b\x07") || !strings.Contains(out, "evil ?]0;pwned? title") || !strings.Contains(out, "x?[2J\ny") {
		t.Fatalf("unsafe output %q", out)
	}
	out = qa.must("handoff", "ls")
	if strings.ContainsAny(out, "\x1b\x07") {
		t.Fatalf("unsafe ls %q", out)
	}
}

// A typo in --data must not start a new, empty hub.
func TestInviteNeedsHubData(t *testing.T) {
	p := newPerson(t)
	dir := filepath.Join(t.TempDir(), "typo")
	for _, args := range [][]string{{"hub", "invite", "fay", "--data", dir}, {"hub", "remove", "fay", "--data", dir}} {
		_, err := p.run("", args...)
		if err == nil || !strings.Contains(err.Error(), "no hub data in "+dir+" (start one with hub serve --data "+dir+")") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("dir created: %v", err)
	}
}

// The hub is down: status says so once (the error), not twice.
func TestStatusHubDownOnce(t *testing.T) {
	tm := newTeam(t)
	p := tm.join("quinn", "qa")
	p.must("handoff", "ls")
	tok, _ := LoadToken(p.state)
	tok.URL = "http://127.0.0.1:1"
	if err := writeToken(p.state, tok); err != nil {
		t.Fatal(err)
	}
	p.url = tok.URL
	out, err := p.run("", "hub", "status")
	if err == nil || strings.Contains(out, err.Error()) || strings.Count(out+err.Error(), "refused") != 1 {
		t.Fatalf("out %q err %v", out, err)
	}
}
