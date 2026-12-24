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
