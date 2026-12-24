//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
	"github.com/mrqwer/cairn/v4/internal/hub/hubcli"
	"github.com/mrqwer/cairn/v4/internal/hub/notifypolicy"
)

// TestTeam is the spec's acceptance scenario (simulated team): one hub, three people on one
// machine, each with their own home. qa and backend use cairn, frontend uses cairn-desk, so
// both clients meet on one hub. Each person's agent is the program's MCP server over stdio
// (cairn mcp, cairn-desk mcp), driven here the way claude or codex would call it; each person
// acts through the CLI. No real agent tool runs.
//
//  1. qa's agent drafts a bug (SHOP-42) to role backend; qa sends the draft.
//  2. backend's agent may not post until bob takes the role handoff; then it opens a fact
//     point with evidence; two agent turns without progress stop
//     the exchange (input-required); qa nudges; qa's agent answers, backend's agent resolves;
//     final call; both people accept.
//  3. backend's agent drafts a direct spec to frontend with a contract and verify_by qa;
//     its "new" is urgent (frontend is notified at once); frontend accepts "yes, if" at once
//     (accepts name the revision); the hub creates the verify handoff for qa.
//  4. frontend's agent raises a decision on a second spec; frontend's person picks an option;
//     final call; both accept.
//  5. qa's agent checks the verify handoff (the "yes, if" condition is in it) and reports; qa
//     closes it.
//
// Checks: agent tokens and agent tools cannot accept, decide or close; each person gets exactly
// the expected notifications, of the four kinds only; the hub's files hold the texts sent and
// never local file content or a raw token.
func TestTeam(t *testing.T) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()

	// Tokens stay in files: fake secret-tool and security(1) fail, so no real keychain is touched.
	teamBin = t.TempDir()
	for _, f := range []string{"secret-tool", "security"} {
		if err := os.WriteFile(filepath.Join(teamBin, f), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil { //nolint:gosec // a fake command must be executable
			t.Fatal(err)
		}
	}
	hubHome := t.TempDir()
	data := filepath.Join(hubHome, "hub-data")
	url := startHub(t, hubHome, data)

	qa := newMember(t, "quinn", "qa", binPath)
	be := newMember(t, "bob", "backend", binPath)
	fe := newMember(t, "fay", "frontend", deskPath)
	team := []*member{qa, be, fe}
	for _, m := range team {
		out := runIn(t, hubHome, binPath, "", "hub", "invite", m.name, "--role", m.role, "--data", data)
		code := regexp.MustCompile(`one use: (\S+)`).FindStringSubmatch(out)
		if code == nil {
			t.Fatalf("invite %s: %q", m.name, out)
		}
		m.join(url, code[1])
	}
	if out := fe.must("hub", "members"); !strings.Contains(out, "quinn") || !strings.Contains(out, "bob") {
		t.Fatalf("cairn-desk sees members:\n%s", out)
	}

	// Each person's notifications, from now on.
	inbox := map[string]*notices{}
	for _, m := range team {
		inbox[m.name] = subscribe(ctx, t, url, m.tok.Person)
	}

	// A file in backend's repo: its content must never reach the hub; only its path does.
	sentinel := fmt.Sprintf("SENTINEL-%d-local-only", time.Now().UnixNano())
	repo := filepath.Join(be.home, "shop")
	if err := os.MkdirAll(filepath.Join(repo, "cart"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "cart", "total.go"), []byte("package cart\n\n// "+sentinel+"\nfunc Total() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	qaAgent := qa.agent(binPath, "mcp")
	beAgent := be.agent(binPath, "mcp")
	feAgent := fe.agent(deskPath, "mcp", "--state", fe.state, "--no-approve")

	// 1. qa's agent drafts the bug; nothing reaches the hub until qa sends it.
	out := qaAgent.ok("handoff_draft", map[string]any{"to": "backend", "kind": "bug", "ref": "SHOP-42",
		"title": "Cart total off by one cent", "spec": bugSpec, "note": "check the repro steps"})
	bugDraft := draftID(t, out)
	if out := qa.must("handoff", "ls", "--all"); out != "no handoffs\n" {
		t.Fatalf("a draft reached the hub:\n%s", out)
	}
	if out := qa.must("handoff", "drafts"); !strings.Contains(out, bugDraft) || !strings.Contains(out, "new bug to backend: Cart total off by one cent") {
		t.Fatalf("qa drafts:\n%s", out)
	}
	bug := sentID(t, qa.must("handoff", "send-draft", bugDraft))

	// 2. backend's agent finds it in its inbox and opens a fact point with evidence.
	if out := beAgent.ok("handoff_inbox", nil); !strings.Contains(out, `"ref": "SHOP-42"`) || !strings.Contains(out, `"id": "`+bug+`"`) {
		t.Fatalf("backend agent inbox: %s", out)
	}
	// A role handoff is taken by a person before that side's agent may post.
	if msg := beAgent.fails("handoff_reply", map[string]any{"id": bug, "op": "note", "text": "on it"}); !strings.Contains(msg, "ask your owner to take it first") {
		t.Fatalf("agent on an untaken role handoff: %s", msg)
	}
	be.must("handoff", "take", bug)
	beAgent.ok("handoff_reply", map[string]any{"id": bug, "op": "open", "kind": "question", "class": "fact",
		"text": "Rounded half-up or half-even?", "evidence": []map[string]string{{"ref": "cart/total.go:3", "note": "uses math.Floor"}}})
	// Two agent turns without progress stop the agent exchange.
	qaAgent.ok("handoff_reply", map[string]any{"id": bug, "op": "note", "text": "looking"})
	out = beAgent.ok("handoff_reply", map[string]any{"id": bug, "op": "note", "text": "waiting"})
	if !strings.Contains(out, "State input-required") || !strings.Contains(out, "agent exchange stopped") {
		t.Fatalf("no stop after two no-progress turns: %s", out)
	}
	if msg := beAgent.fails("handoff_reply", map[string]any{"id": bug, "op": "note", "text": "still waiting"}); !strings.Contains(msg, "409") {
		t.Fatalf("agent posted after the stop: %s", msg)
	}
	if out := qa.must("handoff", "show", bug); !strings.Contains(out, "[bug, input-required]") || !strings.Contains(out, "ref SHOP-42") {
		t.Fatalf("after the stop:\n%s", out)
	}
	qa.must("handoff", "reply", bug, "--op", "note", "--text", "answer it from the tracker") // a person resets the stop
	qaAgent.ok("handoff_reply", map[string]any{"id": bug, "op": "answer", "point": 1, "text": "half-up",
		"evidence": []map[string]string{{"ref": "https://jira.example/browse/SHOP-42", "note": "expected 10.05"}}})
	out = beAgent.ok("handoff_reply", map[string]any{"id": bug, "op": "resolve", "point": 1, "text": "half-up",
		"evidence": []map[string]string{{"ref": "https://jira.example/browse/SHOP-42"}}})
	if !strings.Contains(out, "State final-call") {
		t.Fatalf("no final call: %s", out)
	}
	agentCannot(ctx, t, url, be, beAgent, bug, 1)
	be.must("handoff", "accept", bug, "--rev", "1")
	if out := qa.must("handoff", "accept", bug, "--rev", "1"); !strings.Contains(out, "#"+bug+" completed") {
		t.Fatalf("bug accept: %q", out)
	}

	// 3. backend's agent drafts a direct spec for frontend; frontend accepts "yes, if".
	out = beAgent.ok("handoff_draft", map[string]any{"to": "frontend", "title": "Show the rounded total",
		"spec": spec, "contract": contract, "ref": "SHOP-42", "parent": bug, "verify_by": "qa", "direct": true})
	direct := sentID(t, be.must("handoff", "send-draft", draftID(t, out)))
	if out := fe.must("handoff", "show", direct); !strings.Contains(out, "[spec, final-call]") || !strings.Contains(out, "verify by qa") || !strings.Contains(out, "parent #"+bug) {
		t.Fatalf("direct spec at frontend:\n%s", out)
	}
	// A direct handoff blocks nobody but the receiver: its "new" is urgent and fay's app shows it at
	// once (outside quiet hours); the bug's "new" was not urgent.
	ev, ok := inbox["fay"].event("new", direct)
	if !ok || !ev.Urgent {
		t.Fatalf("direct handoff's new event for fay: %+v (found %v), want urgent", ev, ok)
	}
	if ev, ok := inbox["bob"].event("new", bug); !ok || ev.Urgent {
		t.Fatalf("bug's new event for bob: %+v (found %v), want not urgent", ev, ok)
	}
	fv, err := (&client.Client{URL: url, Token: fe.tok.Person}).Get(ctx, direct)
	if err != nil {
		t.Fatal(err)
	}
	noQuiet, err := notifypolicy.Parse("09:00,14:00", "")
	if err != nil {
		t.Fatal(err)
	}
	if now, _ := notifypolicy.Decide(ev, fv, "fay", time.Now(), noQuiet); !now {
		t.Fatal("the direct handoff does not notify frontend immediately")
	}
	if out := fe.must("handoff", "contract", direct); out != contract {
		t.Fatalf("contract %q", out)
	}
	if out := fe.must("handoff", "accept", direct, "--rev", "1", "--if", "two decimals everywhere"); !strings.Contains(out, "completed") {
		t.Fatalf("direct accept: %q", out)
	}

	// 4. A second spec: frontend's agent raises a decision; frontend's person picks.
	out = beAgent.ok("handoff_draft", map[string]any{"to": "frontend", "title": "Totals in the order history",
		"spec": spec, "ref": "SHOP-42", "parent": bug})
	second := sentID(t, be.must("handoff", "send-draft", draftID(t, out)))
	fe.must("handoff", "take", second)
	feAgent.ok("handoff_reply", map[string]any{"id": second, "op": "open", "kind": "proposal", "class": "decision",
		"text":     "Old orders: recompute or keep the stored total?",
		"evidence": []map[string]string{{"ref": "web/src/orders/History.tsx:40", "note": "renders order.total"}},
		"options":  []string{"recompute: consistent, slower page", "keep stored: fast, old rounding stays"}})
	if out := fe.must("handoff", "show", second); !strings.Contains(out, "[needs-person]") || !strings.Contains(out, "option 2: keep stored") {
		t.Fatalf("decision point:\n%s", out)
	}
	if msg := feAgent.fails("handoff_reply", map[string]any{"id": second, "op": "decide", "point": 1, "text": "keep stored"}); !strings.Contains(msg, "your owner's") {
		t.Fatalf("frontend agent decide: %s", msg)
	}
	if out := fe.must("handoff", "decide", second, "1", "2"); !strings.Contains(out, "final-call") {
		t.Fatalf("decide: %q", out)
	}
	be.must("handoff", "accept", second, "--rev", "1")
	if out := fe.must("handoff", "accept", second, "--rev", "1"); !strings.Contains(out, "completed") {
		t.Fatalf("second accept: %q", out)
	}

	// 5. The verify handoff the hub made from the direct spec: qa's agent checks, qa closes.
	verify := ""
	var rows []struct{ ID, Kind, Ref string }
	if err := json.Unmarshal([]byte(qaAgent.ok("handoff_inbox", nil)), &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Kind == "verify" && r.Ref == "SHOP-42" {
			verify = r.ID
		}
	}
	if verify == "" {
		t.Fatalf("no verify handoff in qa's agent inbox: %+v", rows)
	}
	var shown struct {
		Parent, From, Spec, Contract string
		Conditions                   []string
	}
	if err := json.Unmarshal([]byte(qaAgent.ok("handoff_show", map[string]any{"id": verify})), &shown); err != nil {
		t.Fatal(err)
	}
	if shown.Parent != direct || shown.From != "fay" || shown.Contract != contract || !slices.Equal(shown.Conditions, []string{"two decimals everywhere"}) ||
		!strings.Contains(shown.Spec, "- [ ] two decimals everywhere") {
		t.Fatalf("verify handoff: %+v", shown)
	}
	qa.must("handoff", "take", verify)
	qaAgent.ok("handoff_reply", map[string]any{"id": verify, "op": "note", "text": "checked: cart and checkout show 10.05; two decimals everywhere"})
	agentCannot(ctx, t, url, qa, qaAgent, verify, 0)
	if out := qa.must("handoff", "accept", verify, "--rev", "1"); !strings.Contains(out, "completed") {
		t.Fatalf("verify close: %q", out)
	}
	if out := qa.must("handoff", "ls", "--inbox"); out != "no handoffs\n" {
		t.Fatalf("qa inbox at the end:\n%s", out)
	}

	// Notifications: exactly these, in this order, and only the four kinds.
	n := func(kind, id string) string { return kind + " #" + id }
	want := map[string][]string{
		"quinn": {n("needs-person", bug), n("final-call", bug), n("closed", bug), n("new", verify), n("closed", verify)},
		"bob": {n("new", bug), n("needs-person", bug), n("final-call", bug), n("closed", bug), n("closed", direct),
			n("needs-person", second), n("final-call", second), n("closed", second)},
		"fay": {n("new", direct), n("closed", direct), n("new", second), n("needs-person", second), n("final-call", second),
			n("closed", second), n("closed", verify)},
	}
	for name, w := range want {
		got := inbox[name].wait(len(w), 5*time.Second)
		for _, e := range got {
			if k, _, _ := strings.Cut(e, " "); !slices.Contains([]string{"new", "needs-person", "final-call", "closed"}, k) {
				t.Errorf("%s got a %q notification", name, k)
			}
		}
		if !slices.Equal(got, w) {
			t.Errorf("%s notifications:\n got %q\nwant %q", name, got, w)
		}
	}
	time.Sleep(300 * time.Millisecond) // nothing late either
	for name, w := range want {
		if got := inbox[name].wait(0, 0); len(got) != len(w) {
			t.Errorf("%s got extra notifications: %q", name, got[len(w):])
		}
	}

	// The hub holds text only: what was sent, never the local file, never a raw token.
	hubFiles := readTree(t, data)
	all := strings.Join(slices.Collect(maps.Values(hubFiles)), "\n")
	for _, w := range []string{"Rounded half-up or half-even?", "cart/total.go:3", "two decimals everywhere", "SHOP-42"} {
		if !strings.Contains(all, w) {
			t.Errorf("hub data lacks the sent text %q (the check below would prove nothing)", w)
		}
	}
	if strings.Contains(all, sentinel) {
		t.Error("local file content reached the hub")
	}
	for _, m := range team {
		if strings.Contains(all, m.tok.Person) || strings.Contains(all, m.tok.Agent) {
			t.Errorf("a raw token of %s is stored on the hub", m.name)
		}
	}
	allowed := regexp.MustCompile(`^(hub\.lock|members\.json|members\.lock|events\.jsonl|handoffs/\d+\.json)$`)
	for p := range hubFiles {
		if !allowed.MatchString(p) {
			t.Errorf("unexpected file on the hub: %s", p)
		}
	}
	t.Logf("team scenario took %s", time.Since(start).Round(time.Millisecond))
}

const bugSpec = `# Context
Cart shows 10.04 for two items of 5.025 (SHOP-42).
# What is needed
Round the cart total half-up to cents.
# Contract
GET /cart: total is a string with two decimals.
# Acceptance criteria
Two items of 5.025 give 10.05.
# Out of scope
Currencies without cents.
`

const spec = `# Context
The cart total is now rounded half-up on the server (SHOP-42).
# What is needed
Show the total from the API as is.
# Contract
See the contract: total is a string.
# Acceptance criteria
Cart and checkout show 10.05 for the SHOP-42 example.
# Out of scope
Order history.
`

const contract = "openapi: 3.1.0\npaths:\n  /cart:\n    get:\n      responses:\n        '200': {description: total as a string, two decimals}\n"

// agentCannot: neither the agent's tool nor its token can accept, decide, reject or cancel.
// point is a point of the handoff for decide (0 = none).
func agentCannot(ctx context.Context, t *testing.T, url string, m *member, a *mcpProc, id string, point int) {
	t.Helper()
	for _, op := range []string{"accept", "decide", "reject", "cancel"} {
		args := map[string]any{"id": id, "op": op, "text": "x"}
		if point > 0 {
			args["point"] = point
		}
		if msg := a.fails("handoff_reply", args); !strings.Contains(msg, "your owner's") {
			t.Errorf("agent tool %s: %s", op, msg)
		}
		if op == "decide" && point == 0 {
			continue // the hub refuses a decide without a point as invalid before the token matters
		}
		c := &client.Client{URL: url, Token: m.tok.Agent}
		_, err := c.Post(ctx, id, handoff.Message{Op: op, Point: point, Text: "x"})
		var ae *client.APIError
		if !errors.As(err, &ae) || ae.Status != 403 {
			t.Errorf("agent token %s on #%s: %v, want 403", op, id, err)
		}
	}
}

func draftID(t *testing.T, out string) string {
	t.Helper()
	m := regexp.MustCompile(`Draft (d-[0-9a-f]+) saved`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no draft id in %q", out)
	}
	return m[1]
}

func sentID(t *testing.T, out string) string {
	t.Helper()
	m := regexp.MustCompile(`^sent d-[0-9a-f]+: #(\d+) `).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("send-draft: %q", out)
	}
	return m[1]
}

// startHub runs cairn hub serve on a free loopback port and returns its URL.
func startHub(t *testing.T, home, data string) string {
	t.Helper()
	cmd := exec.Command(binPath, "hub", "serve", "--insecure-http", "--listen", "127.0.0.1:0", "--data", data)
	cmd.Env, cmd.Dir = homeEnv(home), home
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	})
	found := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		sent := false
		for sc.Scan() {
			if m := regexp.MustCompile(`serving (http://[^,\s]+)`).FindStringSubmatch(sc.Text()); m != nil && !sent {
				found <- m[1]
				sent = true
			}
		}
	}()
	select {
	case u := <-found:
		return u
	case <-time.After(15 * time.Second):
		t.Fatal("hub did not start")
		return ""
	}
}

// teamBin holds TestTeam's fake keychain tools; first on PATH.
var teamBin string

// homeEnv is an isolated environment under home: HOME, XDG dirs, no tmux, no session bus
// (DBUS_SESSION_BUS_ADDRESS unset), so hub tokens stay in token.json.
func homeEnv(home string) []string {
	return []string{
		"PATH=" + teamBin + string(os.PathListSeparator) + fakeBin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
		"XDG_STATE_HOME=" + filepath.Join(home, "state"),
		"XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
		"XDG_DATA_HOME=" + filepath.Join(home, "data"),
		"XDG_RUNTIME_DIR=" + filepath.Join(home, "run"),
		"TMUX_TMPDIR=" + filepath.Join(home, "run"),
		"TERM=dumb",
	}
}

// runIn runs bin in home and fails the test on a non-zero exit.
func runIn(t *testing.T, home, bin, stdin string, args ...string) string {
	t.Helper()
	out, err := runOut(home, bin, stdin, args...)
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", filepath.Base(bin), strings.Join(args, " "), err, out)
	}
	return out
}

func runOut(home, bin, stdin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env, cmd.Dir, cmd.Stdin = homeEnv(home), home, strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// member is one person: a home, the program they use (cairn or cairn-desk), their tokens.
type member struct {
	t               *testing.T
	name, role, bin string
	home, state     string
	tok             hubcli.Token
}

func newMember(t *testing.T, name, role, bin string) *member {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	return &member{t: t, name: name, role: role, bin: bin, home: home}
}

func (m *member) must(args ...string) string {
	m.t.Helper()
	return runIn(m.t, m.home, m.bin, "", args...)
}

// join joins the hub and finds where this program keeps the token (its state dir).
func (m *member) join(url, code string) {
	m.t.Helper()
	if out := m.must("hub", "join", url, code); !strings.Contains(out, m.name) {
		m.t.Fatalf("%s join: %q", m.name, out)
	}
	_ = filepath.WalkDir(m.home, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Name() == "token.json" && filepath.Base(filepath.Dir(p)) == "hub" {
			m.state = filepath.Dir(filepath.Dir(p))
		}
		return nil
	})
	tok, err := hubcli.LoadToken(m.state)
	if err != nil || tok.Member != m.name || tok.Role != m.role || tok.Person == "" || tok.Agent == "" {
		m.t.Fatalf("%s token %+v: %v", m.name, tok, err)
	}
	m.tok = tok
}

// agent starts the member's MCP server (bin args...) in their home: their agent's tools.
func (m *member) agent(bin string, args ...string) *mcpProc {
	m.t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env, cmd.Dir = homeEnv(m.home), m.home
	in, err := cmd.StdinPipe()
	if err != nil {
		m.t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		m.t.Fatal(err)
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		m.t.Fatal(err)
	}
	p := &mcpProc{t: m.t, who: m.name, in: in, out: bufio.NewReader(out)}
	m.t.Cleanup(func() {
		_ = in.Close() // EOF ends the server
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	})
	p.rpc("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	var list struct{ Tools []struct{ Name string } }
	if err := json.Unmarshal(p.rpc("tools/list", map[string]any{}), &list); err != nil {
		m.t.Fatal(err)
	}
	var names []string
	for _, tl := range list.Tools {
		names = append(names, tl.Name)
	}
	for _, w := range []string{"handoff_draft", "handoff_inbox", "handoff_show", "handoff_reply"} {
		if !slices.Contains(names, w) {
			m.t.Fatalf("%s's %s lacks %s: %v", m.name, filepath.Base(bin), w, names)
		}
	}
	return p
}

// mcpProc is a stdio MCP server, called one request at a time.
type mcpProc struct {
	t   *testing.T
	who string
	in  io.Writer
	out *bufio.Reader
	id  int
}

func (p *mcpProc) rpc(method string, params any) json.RawMessage {
	p.t.Helper()
	p.id++
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": p.id, "method": method, "params": params})
	if _, err := p.in.Write(append(b, '\n')); err != nil {
		p.t.Fatal(err)
	}
	type reply struct {
		ID     *int
		Result json.RawMessage
		Error  *struct{ Message string }
	}
	got := make(chan reply, 1)
	go func() {
		for {
			line, err := p.out.ReadBytes('\n')
			if err != nil {
				close(got)
				return
			}
			var r reply
			if json.Unmarshal(line, &r) == nil && r.ID != nil && *r.ID == p.id {
				got <- r
				return
			}
		}
	}()
	select {
	case r, ok := <-got:
		if !ok {
			p.t.Fatalf("%s mcp: server closed", p.who)
		}
		if r.Error != nil {
			p.t.Fatalf("%s mcp %s: %s", p.who, method, r.Error.Message)
		}
		return r.Result
	case <-time.After(20 * time.Second):
		p.t.Fatalf("%s mcp %s: no reply", p.who, method)
		return nil
	}
}

// call runs a tool and returns its text and whether it is a tool error.
func (p *mcpProc) call(name string, args map[string]any) (string, bool) {
	p.t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	var r struct {
		Content []struct{ Text string }
		IsError bool
	}
	if err := json.Unmarshal(p.rpc("tools/call", map[string]any{"name": name, "arguments": args}), &r); err != nil {
		p.t.Fatal(err)
	}
	var b strings.Builder
	for _, c := range r.Content {
		b.WriteString(c.Text)
	}
	return b.String(), r.IsError
}

func (p *mcpProc) ok(name string, args map[string]any) string {
	p.t.Helper()
	out, isErr := p.call(name, args)
	if isErr {
		p.t.Fatalf("%s's agent %s %v: %s", p.who, name, args, out)
	}
	return out
}

func (p *mcpProc) fails(name string, args map[string]any) string {
	p.t.Helper()
	out, isErr := p.call(name, args)
	if !isErr {
		p.t.Fatalf("%s's agent %s %v succeeded: %s", p.who, name, args, out)
	}
	return out
}

// notices collects one person's notifications ("kind #id").
type notices struct {
	mu  sync.Mutex
	got []string
	raw []client.Event
}

// event is the first notification of kind for handoff id (waits up to 5 s).
func (e *notices) event(kind, id string) (client.Event, bool) {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		e.mu.Lock()
		for _, ev := range e.raw {
			if ev.Kind == kind && ev.Handoff == id {
				e.mu.Unlock()
				return ev, true
			}
		}
		e.mu.Unlock()
	}
	return client.Event{}, false
}

func subscribe(ctx context.Context, t *testing.T, url, token string) *notices {
	t.Helper()
	ch, err := (&client.Client{URL: url, Token: token}).Events(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	e := &notices{}
	go func() {
		for ev := range ch {
			e.mu.Lock()
			e.got = append(e.got, ev.Kind+" #"+ev.Handoff)
			e.raw = append(e.raw, ev)
			e.mu.Unlock()
		}
	}()
	return e
}

// wait returns the notifications once there are n of them or after d.
func (e *notices) wait(n int, d time.Duration) []string {
	for deadline := time.Now().Add(d); ; time.Sleep(20 * time.Millisecond) {
		e.mu.Lock()
		got := slices.Clone(e.got)
		e.mu.Unlock()
		if len(got) >= n || time.Now().After(deadline) {
			return got
		}
	}
}

// readTree maps each file under dir (slash path) to its content.
func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		files[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
