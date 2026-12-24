package hubcli

import (
	"encoding/pem"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/hub"
	"github.com/mrqwer/cairn/v4/internal/keychain"
)

// With a keychain the person token leaves token.json (the agents' MCP server reads that file);
// person commands read it from the keychain; an older file is moved on first use.
func TestPersonTokenInKeychain(t *testing.T) {
	ks := &keychain.MapSecrets{}
	defer keychain.SetSecretsForTest(ks)()
	tm := newTeam(t)
	p := tm.join("quinn", "qa")
	b, _ := os.ReadFile(TokenPath(p.state))
	if strings.Contains(string(b), "person_token") || !strings.Contains(string(b), `"person_in": "keychain"`) || !strings.Contains(string(b), "agent_token") {
		t.Fatalf("token file:\n%s", b)
	}
	if out := p.must("hub", "status"); !strings.Contains(out, "person token  the test keychain") || !strings.Contains(out, "status  ok") {
		t.Fatalf("status:\n%s", out)
	}
	c, tok, err := p.env.Client(false)
	if err != nil || c.Token == "" || tok.Person != c.Token {
		t.Fatalf("person client: %+v %v", tok, err)
	}
	a, _, err := p.env.Client(true)
	if err != nil || a.Token == c.Token {
		t.Fatalf("agent client: %v", err)
	}

	// An older join kept both tokens in the file: the first person command moves it.
	old := newPerson(t)
	tk := Token{URL: tm.url, Member: "quinn", Role: "qa", Person: c.Token, Agent: a.Token, Joined: time.Now()}
	if err := writeToken(old.state, tk); err != nil {
		t.Fatal(err)
	}
	old.url = tm.url
	old.must("handoff", "ls")
	if b, _ := os.ReadFile(TokenPath(old.state)); strings.Contains(string(b), c.Token) {
		t.Fatalf("person token still in the file:\n%s", b)
	}
	old.must("handoff", "ls")

	// No keychain reachable at join: the file keeps it, and status says why.
	ks.Err = errors.New("locked")
	fb := tm.join("fay", "frontend")
	if b, _ := os.ReadFile(TokenPath(fb.state)); !strings.Contains(string(b), "person_token") {
		t.Fatalf("fallback file:\n%s", b)
	}
	ks.Err = nil
}

// A hub with a self-signed certificate: join says how to trust it, --ca does, and later
// commands keep using it.
func TestJoinWithCA(t *testing.T) {
	data := t.TempDir()
	h, closeFn, err := hub.NewHandler(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer closeFn()
	ts := httptest.NewTLSServer(h)
	defer ts.Close()
	code, err := hub.Invite(data, "quinn", "qa", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	p := newPerson(t)
	_, err = p.run("", "hub", "join", ts.URL, code)
	if err == nil || !strings.Contains(err.Error(), "not trusted") || !strings.Contains(err.Error(), "--ca ca.pem") {
		t.Fatalf("untrusted join: %v", err)
	}
	ca := write(t, "ca.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw})))
	if out := p.must("hub", "join", ts.URL, code, "--ca", ca); !strings.Contains(out, "joined") {
		t.Fatal(out)
	}
	if out := p.must("hub", "status"); !strings.Contains(out, "trusts CA     "+ca) || !strings.Contains(out, "status  ok") {
		t.Fatalf("status:\n%s", out)
	}
	if _, err := p.run("", "hub", "join", ts.URL, "XXXXX-XXXXX", "--ca", write(t, "bad.pem", "nope")); err == nil || !strings.Contains(err.Error(), "no PEM certificate") {
		t.Fatalf("bad CA: %v", err)
	}
}

// No desktop session (SSH, cron): the keychain is out of reach. The error names the fix, and
// `hub token --store file` (run where the keychain is reachable) keeps the token in the file,
// where a later desktop command leaves it; --store keychain moves it back.
func TestHubTokenStore(t *testing.T) {
	ks := &keychain.MapSecrets{}
	restore := keychain.SetSecretsForTest(ks)
	defer func() { restore() }()
	tm := newTeam(t)
	p := tm.join("quinn", "qa")
	p.must("handoff", "ls")

	// Over SSH: no keychain, and a new process (no cache).
	keychain.SetSecretsForTest(nil)
	forget(p.state)
	_, err := p.run("", "handoff", "ls")
	if err == nil || !strings.Contains(err.Error(), "cairn hub token --store file") || !strings.Contains(err.Error(), "DBUS_SESSION_BUS_ADDRESS") {
		t.Fatalf("no keychain: %v", err)
	}
	if _, err := p.run("", "hub", "token", "--store", "file"); err == nil || !strings.Contains(err.Error(), "not reachable") {
		t.Fatalf("token --store file without keychain: %v", err)
	}

	// Back on the desktop: move it to the file.
	keychain.SetSecretsForTest(ks)
	if out := p.must("hub", "token", "--store", "file"); !strings.Contains(out, TokenPath(p.state)) {
		t.Fatalf("store file: %s", out)
	}
	if len(ks.M) != 0 {
		t.Fatalf("keychain item left: %v", ks.M)
	}
	b, _ := os.ReadFile(TokenPath(p.state))
	if fi, _ := os.Stat(TokenPath(p.state)); !strings.Contains(string(b), "person_token") || !strings.Contains(string(b), `"person_in": "file"`) || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file %v:\n%s", fi.Mode(), b)
	}
	forget(p.state)
	p.must("handoff", "ls") // a desktop command does not move it back
	if b2, _ := os.ReadFile(TokenPath(p.state)); string(b2) != string(b) || len(ks.M) != 0 {
		t.Fatalf("moved back:\n%s", b2)
	}
	if out := p.must("hub", "status"); !strings.Contains(out, "hub token --store file") {
		t.Fatalf("status:\n%s", out)
	}
	keychain.SetSecretsForTest(nil)
	forget(p.state)
	p.must("handoff", "ls") // over SSH now

	keychain.SetSecretsForTest(ks)
	p.must("hub", "token", "--store", "keychain")
	if b, _ := os.ReadFile(TokenPath(p.state)); strings.Contains(string(b), "person_token") || !strings.Contains(string(b), `"person_in": "keychain"`) || len(ks.M) != 1 {
		t.Fatalf("back to keychain:\n%s\n%v", b, ks.M)
	}
	forget(p.state)
	p.must("handoff", "ls")
	if _, err := p.run("", "hub", "token", "--store", "disk"); err == nil {
		t.Fatal("bad --store accepted")
	}
}
