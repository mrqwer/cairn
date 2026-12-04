package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func kbEnv(t *testing.T) (dir, root string) {
	t.Helper()
	dir, _ = wsTestEnv(t)
	root = filepath.Join(dir, "data/cairn/knowledge")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir, root
}

func kbPut(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestKnowledgeLsJSONShape(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "foreign.md", "# Foreign note\nhello\n")
	kbPut(t, root, "api/m.md", "---\ncairn: 1\nid: 01JDQ8ABCDEFGHJKMNPQRSTVWX\ntitle: Managed\ntype: decision\nproject: api\ntags: [db]\n---\nbody\n")
	out := mustRun(t, "", "knowledge", "ls", "--json")
	var got struct {
		Hits    []map[string]any `json:"hits"`
		Skipped []any            `json:"skipped"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(got.Hits) != 2 || got.Skipped == nil {
		t.Fatalf("%s", out)
	}
	for _, h := range got.Hits {
		for _, k := range []string{"id", "ref", "managed", "title", "type", "project", "tags", "task", "conversations", "anchors",
			"stale", "stale_why", "archived_at", "created", "updated", "snippet"} {
			if _, ok := h[k]; !ok {
				t.Errorf("missing %q in %v", k, h)
			}
		}
		if _, ok := h["body"]; ok {
			t.Error("hit has a body")
		}
		switch h["ref"] {
		case "foreign.md":
			if h["id"] != nil || h["managed"] != false {
				t.Errorf("foreign: %v", h)
			}
		case "api/m.md":
			if h["id"] != "01JDQ8ABCDEFGHJKMNPQRSTVWX" {
				t.Errorf("managed: %v", h)
			}
		default:
			t.Errorf("ref %v", h["ref"])
		}
	}
}

func TestKbAlias(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "a.md", "# Alpha pool\nneedle text\n")
	out := mustRun(t, "", "kb", "find", "needle")
	if !strings.Contains(out, "a.md") || !strings.Contains(out, "Alpha pool") || !strings.Contains(out, "needle") {
		t.Fatalf("%s", out)
	}
	if out := mustRun(t, "", "kb", "find", "absent"); !strings.Contains(out, "no matches") {
		t.Fatalf("%s", out)
	}
}

func TestKnowledgeFindEscapesTerminalSequences(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "a.md", "---\ntitle: \"evil \\e]52;c;AAAA\\a title\"\n---\nbody \x1b]52;c;BBBB\x07 needle\n")
	kbPut(t, root, "b\x1b[31m.md", "needle again\n")
	out := mustRun(t, "", "knowledge", "find", "needle")
	if strings.ContainsRune(out, 0x1b) || strings.ContainsRune(out, 0x07) {
		t.Fatalf("escape reached output: %q", out)
	}
}

func TestShowEscapesTerminalSequences(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "a.md", "---\ntitle: \"x\"\nanchors: [\"api:\x1b]52;c;AAAA\x07f.go\"]\ncairn: 1\n---\n# T \x1b]52;c;AAAA\x07 end\n")
	out := mustRun(t, "", "knowledge", "show", "a")
	if strings.ContainsRune(out, 0x1b) || strings.ContainsRune(out, 0x07) || strings.Contains(out, "52;c;AAAA") {
		t.Fatalf("escape reached output: %q", out)
	}
	if !strings.Contains(out, "# T") {
		t.Fatalf("file not shown: %q", out)
	}
}

func TestShowJSONBodyRedacted(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "a.md", "# A\nuse Bearer abcdefghijklmnop12345 here\n")
	out := mustRun(t, "", "knowledge", "show", "a.md", "--json")
	var n map[string]any
	if err := json.Unmarshal([]byte(out), &n); err != nil {
		t.Fatal(err)
	}
	if body, _ := n["body"].(string); !strings.Contains(body, "use Bearer") || strings.Contains(body, "abcdefghijklmnop") {
		t.Fatalf("body %q", body)
	}
	// human show prints the user's own file unredacted
	if out := mustRun(t, "", "knowledge", "show", "a.md"); !strings.Contains(out, "abcdefghijklmnop12345") {
		t.Fatalf("%s", out)
	}
}

func TestShowUnknownAndTraversal(t *testing.T) {
	kbEnv(t)
	for _, ref := range []string{"nope", "../x", "/etc/passwd"} {
		if _, err := runHost(t, "", "knowledge", "show", ref); err == nil {
			t.Errorf("%q accepted", ref)
		}
	}
}

func TestReindexRebuilds(t *testing.T) {
	dir, root := kbEnv(t)
	kbPut(t, root, "a.md", "x\n")
	mustRun(t, "", "knowledge", "ls")
	stray := filepath.Join(dir, "cache/cairn/knowledge")
	ents, err := os.ReadDir(stray)
	if err != nil || len(ents) != 1 {
		t.Fatalf("cache: %v %v", ents, err)
	}
	strayFile := filepath.Join(stray, ents[0].Name(), "stray")
	if err := os.WriteFile(strayFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := mustRun(t, "", "knowledge", "reindex")
	if !strings.Contains(out, "1 notes") {
		t.Fatalf("%s", out)
	}
	if _, err := os.Stat(strayFile); err == nil {
		t.Fatal("cache not deleted")
	}
}

type doctorRow struct{ ID, Status, Evidence, Fix string }

func knowledgeDoctor(t *testing.T) map[string]doctorRow {
	t.Helper()
	out, _ := runHost(t, "", "doctor", "knowledge", "--json")
	var rows []struct {
		ID       string `json:"id"`
		Status   string `json:"status"`
		Evidence string `json:"evidence"`
		Fix      string `json:"fix"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	m := map[string]doctorRow{}
	for _, r := range rows {
		m[r.ID] = doctorRow{r.ID, r.Status, r.Evidence, r.Fix}
	}
	return m
}

func TestDoctorKnowledgeLegacyNotice(t *testing.T) {
	dir, _ := wsTestEnv(t)
	if err := os.MkdirAll(filepath.Join(dir, "state/cairn/records"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := knowledgeDoctor(t)["knowledge.root"]
	if !strings.EqualFold(r.Status, "warn") || !strings.Contains(r.Fix, "mv ") || !strings.Contains(r.Fix, "knowledge.root") {
		t.Fatalf("%+v", r)
	}
}

func TestDoctorKnowledgeRootRefused(t *testing.T) {
	dir, _ := wsTestEnv(t)
	cfg := filepath.Join(dir, "config/cairn/cairn.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte("[knowledge]\nroot = \""+dir+"\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := knowledgeDoctor(t)["knowledge.root"]
	if !strings.EqualFold(r.Status, "crit") {
		t.Fatalf("%+v", r)
	}
}

func TestDoctorKnowledgeSkippedCount(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "a.md", "x\n")
	if err := os.Symlink("/etc/passwd", filepath.Join(root, "link.md")); err != nil {
		t.Fatal(err)
	}
	rows := knowledgeDoctor(t)
	if r := rows["knowledge.root"]; !strings.EqualFold(r.Status, "ok") || !strings.Contains(r.Evidence, root) {
		t.Fatalf("%+v", r)
	}
	r := rows["knowledge.index"]
	if !strings.EqualFold(r.Status, "warn") || !strings.Contains(r.Evidence, "1 skipped") || !strings.Contains(r.Evidence, "symlink") {
		t.Fatalf("%+v", r)
	}
}

func TestDoctorKnowledgeIndexOK(t *testing.T) {
	_, root := kbEnv(t)
	kbPut(t, root, "a.md", "x\n")
	if r := knowledgeDoctor(t)["knowledge.index"]; !strings.EqualFold(r.Status, "ok") || r.Evidence != "1 notes" {
		t.Fatalf("%+v", r)
	}
}
