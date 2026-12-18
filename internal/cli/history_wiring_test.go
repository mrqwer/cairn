package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Review Focus 4: a snapshot holding a literal token (the user's own, in a
// part of a tool file cairn does not own) stays byte-exact in the 0600
// history file, but cairn history show prints it masked.
func TestHistoryShowRedactsSnapshots(t *testing.T) {
	wsTestEnv(t)
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	before := []byte("{\n  \"env\": {\"GITHUB_TOKEN\": \"" + tok + "\"}\n}\n")
	after := []byte("{\n  \"env\": {\"GITHUB_TOKEN\": \"" + tok + "\"},\n  \"model\": \"x\"\n}\n")
	h := historyStore(dirs)
	e, err := h.AppendOps("config.apply", "apply setting.claude.model", []history.FileChange{{
		Path: filepath.Join(dirs.Home, ".claude", "settings.json"), Before: before, After: after, BeforeExists: true, AfterExists: true,
	}}, json.RawMessage(`[{"key":"model"}]`))
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := runSplit(t, "history", "show", e.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, tok) || strings.Contains(out, strings.Repeat("Ab1", 12)) || !strings.Contains(out, index.Mask) {
		t.Fatalf("show not redacted:\n%s", out)
	}
	if !strings.Contains(out, `"model": "x"`) {
		t.Fatalf("diff lost:\n%s", out)
	}
	got, err := h.Get(e.ID)
	if err != nil || !bytes.Equal(got.Files[0].Before, before) || !bytes.Equal(got.Files[0].After, after) {
		t.Fatalf("snapshot not byte-exact: %v", err)
	}
	st, err := os.Stat(h.Path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("history mode %v %v", st.Mode(), err)
	}
}

// Review fix 2: a non-config event naming a file in a tool base is refused;
// a config event there is undone.
// TestRemovedModuleEventsRefused: events of the modules removed in v4
// (config hub, knowledge) stay in history but are never undone or
// restored: their files lie outside every allowed root.
func TestRemovedModuleEventsRefused(t *testing.T) {
	wsTestEnv(t)
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dirs.Home, ".claude", "CLAUDE.md")
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte("after\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fc := []history.FileChange{{Path: f, Before: []byte("before\n"), After: []byte("after\n"), BeforeExists: true, AfterExists: true}}
	h := historyStore(dirs)
	for _, kind := range []string{"knowledge.edit", "config.apply", "config.untrust"} {
		e, err := h.AppendOps(kind, "old", fc, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := runSplit(t, "undo", e.ID); err == nil || !strings.Contains(err.Error(), "outside the allowed roots") {
			t.Fatalf("%s undo: %v", kind, err)
		}
		if _, _, err := runSplit(t, "history", "restore", e.ID); err == nil {
			t.Fatalf("%s restore wrote a tool file", kind)
		}
	}
	if b, _ := os.ReadFile(f); string(b) != "after\n" {
		t.Fatalf("written: %q", b)
	}
}

// Review fix 7: the one-line header fields are redacted too.
func TestHistoryHeaderRedacted(t *testing.T) {
	wsTestEnv(t)
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	tok := "gh" + "p_" + strings.Repeat("Xy9", 12)
	e, err := historyStore(dirs).Append("project.edit", "edit token "+tok, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"history"}, {"history", "show", e.ID}} {
		out, _, err := runSplit(t, args...)
		if err != nil || strings.Contains(out, tok) || !strings.Contains(out, index.Mask) {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}
}
