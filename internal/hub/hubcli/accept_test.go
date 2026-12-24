package hubcli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/handoff"
)

// accept and decide send the spec revision the person read (--rev, else the current one);
// a 409 "spec changed" tells them to re-read.
func TestAcceptSendsRevision(t *testing.T) {
	var got []handoff.Message
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "5", "state": "final-call",
				"revs":   []map[string]any{{"n": 1, "spec": "a"}, {"n": 2, "spec": "b"}},
				"points": []map[string]any{{"id": 1, "status": "needs-person", "options": []string{"x", "y"}}}})
			return
		}
		var m handoff.Message
		_ = json.NewDecoder(r.Body).Decode(&m)
		got = append(got, m)
		if (m.Op == "accept" || m.Op == "decide") && m.Rev != 2 {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"conflict: spec changed, re-read rev 2"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "5", "state": "completed", "revs": []map[string]any{{"n": 2}}})
	}))
	defer hubSrv.Close()
	p := newPerson(t)
	p.url = hubSrv.URL
	if err := SaveToken(p.state, Token{URL: hubSrv.URL, Member: "fay", Person: "p", Agent: "a", Joined: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if out := p.must("handoff", "accept", "5"); !strings.Contains(out, "accepted revision 2") {
		t.Fatalf("accept: %q", out)
	}
	_, err := p.run("", "handoff", "accept", "#5", "--rev", "1")
	if err == nil || !strings.Contains(err.Error(), "spec changed after revision 1") || !strings.Contains(err.Error(), "handoff show 5") {
		t.Fatalf("stale accept: %v", err)
	}
	p.must("handoff", "decide", "5", "1", "2")
	p.must("handoff", "reply", "5", "--op", "decide", "--point", "1", "--text", "x")
	if len(got) != 4 || got[0].Rev != 2 || got[1].Rev != 1 || got[2].Rev != 2 || got[2].Text != "y" || got[3].Rev != 2 {
		t.Fatalf("posted %+v", got)
	}
}

func TestContractSave(t *testing.T) {
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "12", "title": "Cart: total/../in cents!", "state": "completed",
			"revs": []map[string]any{{"n": 1, "spec": "a", "contract": "openapi: 3.1.0\n"}}})
	}))
	defer hubSrv.Close()
	p := newPerson(t)
	p.url = hubSrv.URL
	if err := SaveToken(p.state, Token{URL: hubSrv.URL, Member: "fay", Person: "p", Agent: "a", Joined: time.Now()}); err != nil {
		t.Fatal(err)
	}
	proj := t.TempDir()
	p.env.ContractDir = func() (string, error) { return filepath.Join(proj, "contracts"), nil }
	want := filepath.Join(proj, "contracts", "12-cart-total-in-cents.yaml")
	if out := p.must("handoff", "contract", "12", "--save"); !strings.Contains(out, want) {
		t.Fatalf("save: %q", out)
	}
	if b, err := os.ReadFile(want); err != nil || string(b) != "openapi: 3.1.0\n" {
		t.Fatalf("file: %q %v", b, err)
	}
	other := t.TempDir()
	p.must("handoff", "contract", "#12", "--save", other)
	if _, err := os.Stat(filepath.Join(other, "12-cart-total-in-cents.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, err := p.run("", "handoff", "contract", "12", other); err == nil || !strings.Contains(err.Error(), "--save") {
		t.Fatalf("dir without --save: %v", err)
	}
}

func TestTakeRoleHandoff(t *testing.T) {
	tm := newTeam(t)
	qa := tm.join("quinn", "qa")
	be := tm.join("bob", "backend")
	qa.must("handoff", "send", "--to", "backend", "--title", "x", "--spec", write(t, "s.md", spec))
	be.must("handoff", "take", "1")
	if out := be.must("handoff", "show", "1"); !strings.Contains(out, "(taken by bob)") {
		t.Fatalf("show:\n%s", out)
	}
}
