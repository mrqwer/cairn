package workspace_test

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/workspace"
)

// TestNoteKey: note is the project's DevLog note, "~/" expanded, an
// absolute path, kept by Marshal (spec ux-v2 §8).
func TestNoteKey(t *testing.T) {
	p := valid()
	p.Note = "~/DevLog/25_Projects/BinAI-ML.md"
	p.ApplyDefaults("/home/u")
	if p.Note != "/home/u/DevLog/25_Projects/BinAI-ML.md" {
		t.Fatalf("note = %q", p.Note)
	}
	if errs := p.Validate(); len(errs) != 0 {
		t.Fatalf("validate: %v", errs)
	}
	data, err := workspace.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	got, err := workspace.Decode(data)
	if err != nil || got.Note != p.Note || !strings.Contains(string(data), `note = "/home/u/DevLog/25_Projects/BinAI-ML.md"`) {
		t.Fatalf("round trip: %v %q\n%s", err, got.Note, data)
	}
	p.Note = "notes/x.md"
	errs := p.Validate()
	if len(errs) != 1 || errs[0].Key != "note" {
		t.Fatalf("relative note: %v", errs)
	}
}
