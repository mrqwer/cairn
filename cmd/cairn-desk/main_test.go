package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/desk"
	"github.com/mrqwer/cairn/v4/internal/hub"
	"github.com/mrqwer/cairn/v4/internal/hub/hubcli"
	"github.com/mrqwer/cairn/v4/internal/hub/hubtest"
)

// home points every home/state variable at a temp dir and returns
// cairn-desk's state dir there.
func home(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE", "XDG_STATE_HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "LocalAppData", "LOCALAPPDATA"} {
		t.Setenv(k, dir)
	}
	state, err := desk.StateDir(runtime.GOOS, os.Getenv, dir)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func runOK(t *testing.T, args ...string) string {
	t.Helper()
	var out, errb bytes.Buffer
	if code := run(args, &out, &errb); code != 0 {
		t.Fatalf("cairn-desk %v = %d\nstdout: %s\nstderr: %s", args, code, out.String(), errb.String())
	}
	return out.String()
}

func TestHubAndHandoffCommands(t *testing.T) {
	h := hubtest.New(t)
	bob := h.Join("bob", "frontend")
	state := home(t)
	code, err := hub.Invite(h.Dir, "alice", "backend", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if out := runOK(t, "hub", "join", h.URL, code); !strings.Contains(out, "joined") || !strings.Contains(out, "alice") {
		t.Errorf("join: %s", out)
	}
	tok, err := hubcli.LoadToken(state)
	if err != nil || tok.Member != "alice" || tok.URL != h.URL {
		t.Fatalf("token in cairn-desk's state dir: %+v %v", tok, err)
	}
	if out := runOK(t, "hub", "members"); !strings.Contains(out, "bob") {
		t.Errorf("members: %s", out)
	}
	spec := filepath.Join(t.TempDir(), "spec.md")
	if err := os.WriteFile(spec, []byte(hubtest.Spec), 0o600); err != nil {
		t.Fatal(err)
	}
	runOK(t, "handoff", "send", "--to", "bob", "--title", "Cart totals", "--spec", spec, "--ref", "SHOP-42")
	var vs []struct {
		ID, Title, From, Ref string
	}
	if err := json.Unmarshal([]byte(runOK(t, "handoff", "ls", "--json")), &vs); err != nil || len(vs) != 1 ||
		vs[0].Title != "Cart totals" || vs[0].From != "alice" || vs[0].Ref != "SHOP-42" {
		t.Fatalf("ls: %+v %v", vs, err)
	}
	got, err := bob.Person.Get(t.Context(), vs[0].ID)
	if err != nil || got.Title != "Cart totals" {
		t.Errorf("bob sees %+v %v", got, err)
	}
	var errb bytes.Buffer
	if code := run([]string{"handoff", "show", "999"}, &bytes.Buffer{}, &errb); code != 1 || !strings.Contains(errb.String(), "cairn-desk:") {
		t.Errorf("show unknown = %d %s", code, errb.String())
	}
}

func TestHandoffNotJoined(t *testing.T) {
	home(t)
	var errb bytes.Buffer
	if code := run([]string{"handoff", "ls"}, &bytes.Buffer{}, &errb); code != 1 || !strings.Contains(errb.String(), "cairn-desk hub join") {
		t.Errorf("not joined = %d %q", code, errb.String())
	}
}

func TestMCPUsage(t *testing.T) {
	var errb bytes.Buffer
	if code := run([]string{"mcp", "extra"}, &bytes.Buffer{}, &errb); code != 2 || !strings.Contains(errb.String(), "usage: cairn-desk mcp") {
		t.Errorf("mcp extra = %d %q", code, errb.String())
	}
}
