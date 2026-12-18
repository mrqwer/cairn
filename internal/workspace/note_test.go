package workspace_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/workspace"
)

// TestNoteKeyRemoved: the project key note (a per-project note file,
// removed in v4: the board notes replaced it) still loads, whatever it
// holds; it is ignored, listed in Removed, and Marshal drops it.
func TestNoteKeyRemoved(t *testing.T) {
	for _, note := range []string{"~/notes/x.md", "relative/x.md", "/abs/x.md"} {
		p, err := workspace.Decode([]byte("id = \"x\"\nname = \"x\"\nroot = \"/tmp/x\"\nnote = \"" + note + "\"\n\n[[windows]]\nkey = \"code\"\nname = \"code\"\n"))
		if err != nil {
			t.Fatalf("note %q: %v", note, err)
		}
		if !slices.Equal(p.Removed, []string{"note"}) {
			t.Fatalf("note %q: removed = %v", note, p.Removed)
		}
		p.ApplyDefaults("/home/u")
		if errs := p.Validate(); len(errs) != 0 {
			t.Fatalf("note %q: validate: %v", note, errs)
		}
		data, err := workspace.Marshal(p)
		if err != nil || strings.Contains(string(data), "note") {
			t.Fatalf("note %q: marshal kept it: %v\n%s", note, err, data)
		}
	}
	p, err := workspace.Decode([]byte("id = \"x\"\nname = \"x\"\nroot = \"/tmp/x\"\n"))
	if err != nil || len(p.Removed) != 0 {
		t.Fatalf("no note: %v %v", err, p.Removed)
	}
}

// TestLoadNoteKeyRemoved: Load reads a project file that sets note.
func TestLoadNoteKeyRemoved(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	body := "id = \"api\"\nname = \"api\"\nroot = \"/home/u/api\"\nnote = \"~/notes/api.md\"\n\n[[windows]]\nkey = \"code\"\nname = \"code\"\n"
	if err := root.WriteAtomic(filepath.Join(dirs.Config, "projects", "api.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	ps, lerrs, err := workspace.Load(root, dirs)
	if err != nil || len(lerrs) != 0 || len(ps) != 1 || !slices.Equal(ps[0].Removed, []string{"note"}) {
		t.Fatalf("load: %v %v %+v", err, lerrs, ps)
	}
}
