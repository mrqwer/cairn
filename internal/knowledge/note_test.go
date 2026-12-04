package knowledge

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

var mtime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func meta() FileMeta { return FileMeta{Mtime: mtime} }

func TestParseNoteDefaults(t *testing.T) {
	n := ParseNote("api/pool.md", []byte("intro\n\n# Pool sizing\n\ntext"), meta(), []string{"api", "web"})
	if n.Title != "Pool sizing" || n.Project != "api" || n.Type != TypeNote || n.Managed || n.ID != nil {
		t.Fatalf("got %+v", n.Summary)
	}
	if !n.Created.Equal(mtime) || !n.Updated.Equal(mtime) {
		t.Fatalf("times %v %v", n.Created, n.Updated)
	}

	n = ParseNote("misc/some_note.md", []byte("no heading"), meta(), []string{"api"})
	if n.Title != "some_note" || n.Project != "" {
		t.Fatalf("title %q project %q", n.Title, n.Project)
	}
	// a heading inside a code fence is not the title
	n = ParseNote("x.md", []byte("```\n# not\n```\n# real\n"), meta(), nil)
	if n.Title != "real" {
		t.Fatalf("title %q", n.Title)
	}
	// top-level file never takes a project from its own name
	n = ParseNote("api.md", []byte("x"), meta(), []string{"api"})
	if n.Project != "" {
		t.Fatalf("project %q", n.Project)
	}

	for _, in := range []string{"---\ntags: db\n---\n", "---\ntags: [#db]\n---\n", "---\ntags:\n  - '#db'\n---\n"} {
		n = ParseNote("t.md", []byte(in), meta(), nil)
		if !reflect.DeepEqual(n.Tags, []string{"db"}) {
			t.Errorf("%q tags = %v", in, n.Tags)
		}
	}
}

func TestParseNoteManaged(t *testing.T) {
	in := "---\ncairn: 1\nid: 01JDQ8Z7XK3V9N2M4P6R8T0W1Y\ntitle: pgxpool\ntype: decision\nproject: api\ntask: 01JDQ7A1B2C3D4E5F6G7H8J9K0\n" +
		"conversations: [c1, c2]\nanchors:\n  - internal/db/pool.go#L12-40 sym=NewPool at=" + h40 + " obj=" + o40 +
		"\n  - api:Makefile\n  - bad path.go\ncreated: 2026-11-09T10:00:00Z\nupdated: 2026-11-10T10:00:00Z\narchived: 2026-12-01T00:00:00Z\n---\nbody\r\nmore\r\n"
	n := ParseNote("d.md", []byte(in), meta(), nil)
	if !n.Managed || n.ID == nil || *n.ID != "01JDQ8Z7XK3V9N2M4P6R8T0W1Y" || n.Type != "decision" || n.Project != "api" || n.Title != "pgxpool" {
		t.Fatalf("got %+v", n.Summary)
	}
	if n.Body != "body\nmore\n" {
		t.Fatalf("body %q", n.Body)
	}
	if n.Created.Format(time.RFC3339) != "2026-11-09T10:00:00Z" || n.Updated.Day() != 10 || n.ArchivedAt == nil {
		t.Fatalf("times %+v", n.Summary)
	}
	if !reflect.DeepEqual(n.Conversations, []string{"c1", "c2"}) || n.Task != "01JDQ7A1B2C3D4E5F6G7H8J9K0" {
		t.Fatalf("task/conv %+v", n.Summary)
	}
	if len(n.Parsed) != 2 || len(n.Anchors) != 3 {
		t.Fatalf("parsed %d anchors %d", len(n.Parsed), len(n.Anchors))
	}
	a0 := n.Anchors[0]
	if a0.Target != "internal/db/pool.go" || !reflect.DeepEqual(a0.Lines, []int{12, 40}) || a0.Symbol != "NewPool" || a0.Commit != h40 || a0.Object != o40 || a0.State != "" {
		t.Fatalf("anchor0 %+v", a0)
	}
	if a1 := n.Anchors[1]; a1.State != "unknown" || a1.Target != "api:Makefile" {
		t.Fatalf("anchor1 %+v", a1)
	}
	if a2 := n.Anchors[2]; a2.State != "unknown" || a2.Why != "unreadable anchor" || a2.Target != "bad path.go" {
		t.Fatalf("anchor2 %+v", a2)
	}
}

func TestParseNoteForeignIDNotOurs(t *testing.T) {
	n := ParseNote("f.md", []byte("---\nid: 7\ntype: article\nproject: other\n---\nbody"), meta(), nil)
	if n.ID != nil || n.Managed {
		t.Fatalf("foreign note claimed: %+v", n.Summary)
	}
	if n.Type != "article" || n.Project != "other" {
		t.Fatalf("foreign type/project not shown as written: %+v", n.Summary)
	}
	// id without cairn: 1, even if valid-looking, is not ours
	n = ParseNote("f.md", []byte("---\nid: 01JDQ8Z7XK3V9N2M4P6R8T0W1Y\n---\n"), meta(), nil)
	if n.ID != nil || n.Managed {
		t.Fatalf("got %+v", n.Summary)
	}
	// cairn: 2 is not managed either
	n = ParseNote("f.md", []byte("---\ncairn: 2\nid: abc\n---\n"), meta(), nil)
	if n.ID != nil || n.Managed {
		t.Fatalf("got %+v", n.Summary)
	}
	// managed but the id is unusable
	n = ParseNote("f.md", []byte("---\ncairn: 1\nid: a b\n---\n"), meta(), nil)
	if !n.Managed || n.ID != nil {
		t.Fatalf("got %+v", n.Summary)
	}
}

func TestParseNoteLegacyRecord(t *testing.T) {
	data, err := os.ReadFile("testdata/notes/legacy_record.md")
	if err != nil {
		t.Fatal(err)
	}
	n := ParseNote("records/x.md", data, meta(), nil)
	if !n.Managed || n.Type != TypeRecord || n.ID != nil || n.Project != "api" || n.Task != "01JDQ7A1B2C3D4E5F6G7H8J9K0" {
		t.Fatalf("got %+v", n.Summary)
	}
	if len(n.Anchors) != 2 || n.Anchors[0].Target != "internal/db/pool.go" || n.Anchors[1].Target != "Makefile" {
		t.Fatalf("anchors %+v", n.Anchors)
	}
	for _, a := range n.Anchors {
		if a.State != "unknown" {
			t.Errorf("anchor %+v not unknown", a)
		}
	}
	if !strings.HasPrefix(n.Body, "Raised the pool") {
		t.Fatalf("body %q", n.Body)
	}
	// a task that is not a ULID is not a legacy record
	n = ParseNote("r.md", []byte("---\ntask: t-1\nanchors: []\n---\n"), meta(), nil)
	if n.Managed {
		t.Fatal("non-ULID task treated as legacy record")
	}
}

func TestParseNoteBOMCRLFFixture(t *testing.T) {
	data, err := os.ReadFile("testdata/notes/bom_crlf.md")
	if err != nil {
		t.Fatal(err)
	}
	n := ParseNote("b.md", data, meta(), nil)
	if !n.Managed || n.Title != "x" || n.Body != "body\n" {
		t.Fatalf("got %+v body %q", n.Summary, n.Body)
	}
	n = ParseNote("b.md", []byte("\xef\xbb\xbf# H\r\ntext"), meta(), nil)
	if n.Title != "H" || n.Body != "# H\ntext" {
		t.Fatalf("title %q body %q", n.Title, n.Body)
	}
}

func TestParseNoteNonUTF8AndNUL(t *testing.T) {
	n := ParseNote("n.md", []byte("a\xffb\x00c\xc3"), meta(), nil)
	if n.Body != "a�b\x00c�" {
		t.Fatalf("body %q", n.Body)
	}
	n = ParseNote("n.md", []byte("---\ntitle: t\x00\xff\n---\n\x00"), meta(), nil)
	if n.Body != "\x00" {
		t.Fatalf("body %q", n.Body)
	}
	ParseNote("n.md", nil, meta(), nil)
}

func TestNormRef(t *testing.T) {
	for in, want := range map[string]string{"a": "a.md", "a.md": "a.md", "d/a": "d/a.md", "d/a.txt": "d/a.txt.md"} {
		if got, err := NormRef(in); err != nil || got != want {
			t.Errorf("NormRef(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "/a", "../a", "a/../b", "a//b", "a\x00b", "."} {
		if _, err := NormRef(in); err == nil {
			t.Errorf("NormRef(%q) accepted", in)
		}
	}
	if !ValidNoteID("01JDQ8Z7XK3V9N2M4P6R8T0W1Y") || ValidNoteID("") || ValidNoteID("a b") {
		t.Error("ValidNoteID")
	}
}
