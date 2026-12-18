package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
)

// ls lists newest first by transcript time, shows the name or else the
// first prompt, hides conversations without a user prompt unless --all and
// shows the id only with --ids.
func TestAgentsLsTitlesNewestFirst(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	older := writeClaudeTranscript(t, dir, nativeUUID(1), dir, findT0, "fix the login flow\nplease", "ok")
	newer := writeClaudeTranscript(t, dir, nativeUUID(2), dir, findT0, "add a dark theme", "ok")
	empty := writeClaudeTranscript(t, dir, nativeUUID(3), dir, findT0)
	for p, at := range map[string]time.Time{older: findT0, newer: findT0.Add(time.Hour), empty: findT0.Add(2 * time.Hour)} {
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	putConvs(t, dir,
		conv.Conversation{ID: "01A", Tool: "claude", NativeID: nativeUUID(1), Project: "demo", State: conv.StateStopped, TranscriptRef: older},
		conv.Conversation{ID: "01B", Tool: "claude", NativeID: nativeUUID(2), Name: "theme work", State: conv.StateStopped, TranscriptRef: newer},
		conv.Conversation{ID: "01C", Tool: "claude", NativeID: nativeUUID(3), State: conv.StateStopped, TranscriptRef: empty},
	)
	out := mustRun(t, "", "agent", "ls")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], "NAME") || !strings.Contains(lines[0], "AGE") || strings.Contains(lines[0], "ID") {
		t.Fatalf("ls:\n%s", out)
	}
	if !strings.Contains(lines[1], "theme work") || !strings.Contains(lines[2], "fix the login flow please") || !strings.Contains(lines[2], "demo") {
		t.Fatalf("not newest first with titles:\n%s", out)
	}
	if strings.Contains(out, "01A") {
		t.Fatalf("ids shown without --ids:\n%s", out)
	}
	if out := mustRun(t, "", "agent", "ls", "--ids"); !strings.Contains(out, "01A") || !strings.HasPrefix(strings.TrimSpace(out), "ID") {
		t.Fatalf("ls --ids:\n%s", out)
	}
	if out := mustRun(t, "", "agent", "ls", "--all"); !strings.Contains(out, "claude conversation 01c") {
		t.Fatalf("ls --all hides the empty conversation:\n%s", out)
	}
	var js []map[string]any
	if err := json.Unmarshal([]byte(mustRun(t, "", "agent", "ls", "--json")), &js); err != nil {
		t.Fatal(err)
	}
	if len(js) != 3 || js[0]["id"] != "01A" || js[0]["title"] != "fix the login flow please" || js[0]["last_active"] != "2026-10-01T09:00:00Z" {
		t.Fatalf("json %v", js)
	}
	if _, ok := js[2]["title"]; ok {
		t.Fatalf("empty conversation has a title: %v", js[2])
	}
}

func TestAgentsImportNamesFromRegistry(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	putConvs(t, dir,
		conv.Conversation{ID: "01A", Tool: "claude", NativeID: nativeUUID(1), State: conv.StateStopped},
		conv.Conversation{ID: "01B", Tool: "codex", NativeID: nativeUUID(2), Name: "set in cairn", State: conv.StateStopped},
		conv.Conversation{ID: "01C", Tool: "codex", NativeID: nativeUUID(3), State: conv.StateStopped},
	)
	reg := filepath.Join(dir, ".local/share/ai-sessions.tsv")
	writeFile(t, reg, "Review books\tclaude\t/w\t"+nativeUUID(1)+"\t1791266665\t\n"+
		"old name\tcodex\t/w\t"+nativeUUID(2)+"\t1791266665\tdev:4.2\n"+
		"other tool\tclaude\t/w\t"+nativeUUID(3)+"\t1791266665\t\n"+
		"bad\x1bname\tcodex\t/w\t"+nativeUUID(3)+"\t1791266665\t\n"+
		"broken line\n")
	before := len(historyEvents(t))
	out := mustRun(t, "", "agent", "import", "--dry-run")
	if !strings.Contains(out, "would name 1") {
		t.Fatalf("dry run:\n%s", out)
	}
	out = mustRun(t, "", "agent", "import")
	if !strings.Contains(out, "named 1") {
		t.Fatalf("import:\n%s", out)
	}
	names := map[string]string{}
	l, _ := testStore(dir).List(conv.Filter{Archived: true})
	for _, c := range l {
		names[c.ID] = c.Name
	}
	if names["01A"] != "Review books" || names["01B"] != "set in cairn" || names["01C"] != "" {
		t.Fatalf("names %v", names)
	}
	if n := len(historyEvents(t)); n != before+1 {
		t.Fatalf("events %d, want %d", n, before+1)
	}
	if out := mustRun(t, "", "agent", "import"); !strings.Contains(out, "named 0") || len(historyEvents(t)) != before+1 {
		t.Fatalf("not idempotent:\n%s", out)
	}
	// Another file is passed with --names; a missing one is no error.
	mustRun(t, "", "agent", "import", "--names", filepath.Join(dir, "none.tsv"))
}

func TestAgentsImportReassignsProjects(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	w := filepath.Join(dir, "w")
	writeFile(t, filepath.Join(dir, "config/cairn/projects/api.toml"), `id = "api"
root = "`+w+`/api"
dirs = ["`+w+`/front"]

[[windows]]
key = "srv"

[[windows.panes]]
role = "shell"
cwd = "`+w+`/srv"
`)
	putConvs(t, dir,
		conv.Conversation{ID: "01A", Tool: "claude", NativeID: "a", Cwd: w + "/front/src", State: conv.StateStopped},
		conv.Conversation{ID: "01B", Tool: "claude", NativeID: "b", Cwd: w + "/srv/x", Project: "demo", State: conv.StateStopped},
		conv.Conversation{ID: "01C", Tool: "claude", NativeID: "c", Cwd: dir + "/elsewhere", State: conv.StateStopped},
		conv.Conversation{ID: "01D", Tool: "claude", NativeID: "d", Cwd: "/outside", Project: "demo", State: conv.StateStopped},
	)
	projects := func() map[string]string {
		m := map[string]string{}
		l, _ := testStore(dir).List(conv.Filter{Archived: true})
		for _, c := range l {
			m[c.ID] = c.Project
		}
		return m
	}
	mustRun(t, "", "agent", "import")
	// An import fills empty projects only.
	if p := projects(); p["01A"] != "api" || p["01B"] != "demo" || p["01C"] != "demo" || p["01D"] != "demo" {
		t.Fatalf("after import %v", p)
	}
	out := mustRun(t, "", "agent", "import", "--reassign")
	if !strings.Contains(out, "reassigned 1") || !strings.Contains(out, "01B") || !strings.Contains(out, "demo -> api") {
		t.Fatalf("reassign:\n%s", out)
	}
	// The deepest path wins, a window's pane cwd included; no match keeps
	// the project.
	if p := projects(); p["01A"] != "api" || p["01B"] != "api" || p["01C"] != "demo" || p["01D"] != "demo" {
		t.Fatalf("after reassign %v", p)
	}
	// A later record update (a hook) copies the overlay into the record;
	// undo still restores the old project.
	if _, err := testStore(dir).Update("01B", func(c *conv.Conversation) error { c.State = conv.StateDone; return nil }); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "undo")
	if p := projects(); p["01B"] != "demo" || p["01A"] != "api" {
		t.Fatalf("after undo of reassign %v", p)
	}
	// And the fill of the first import is one event of its own.
	mustRun(t, "", "undo")
	if p := projects(); p["01A"] != "" || p["01C"] != "" || p["01B"] != "demo" {
		t.Fatalf("after undo of the fill %v", p)
	}
}

// --reassign keeps the project of conversations bound to a pane, running,
// of a task or whose project was chosen explicitly; --json lists old and
// new project.
func TestAgentsImportReassignSkipsPinnedConversations(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	w := filepath.Join(dir, "w")
	writeFile(t, filepath.Join(dir, "config/cairn/projects/api.toml"), `id = "api"
root = "`+w+`/api"

[[windows]]
key = "agents"

[[windows.panes]]
role = "agent"
agent = "01BOUND"
`)
	cwd := w + "/api/src"
	putConvs(t, dir,
		conv.Conversation{ID: "01FREE", Tool: "claude", NativeID: "a", Cwd: cwd, Project: "demo", State: conv.StateStopped},
		conv.Conversation{ID: "01BOUND", Tool: "claude", NativeID: "b", Cwd: cwd, Project: "demo", State: conv.StateStopped},
		conv.Conversation{ID: "01RUN", Tool: "claude", NativeID: "c", Cwd: cwd, Project: "demo", State: conv.StateWorking},
		conv.Conversation{ID: "01QUEUE", Tool: "claude", NativeID: "d", Cwd: cwd, Project: "demo", State: conv.StateQueued},
		conv.Conversation{ID: "01TASK", Tool: "claude", NativeID: "e", Cwd: cwd, Project: "demo", Task: "01T", State: conv.StateStopped},
		conv.Conversation{ID: "01MAN", Tool: "claude", NativeID: "f", Cwd: cwd, Project: "demo", ProjectManual: true, State: conv.StateStopped},
		conv.Conversation{ID: "01MANE", Tool: "claude", NativeID: "g", Cwd: cwd, ProjectManual: true, State: conv.StateStopped},
	)
	var rep struct {
		Reassigned map[string]struct{ From, To string } `json:"reassigned"`
	}
	if err := json.Unmarshal([]byte(mustRun(t, "", "agent", "import", "--reassign", "--json")), &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Reassigned) != 1 || rep.Reassigned["01FREE"].From != "demo" || rep.Reassigned["01FREE"].To != "api" {
		t.Fatalf("reassigned %+v", rep.Reassigned)
	}
}

// agents new --project marks the project as chosen.
func TestAgentsNewProjectIsManual(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	mustRun(t, "", "agent", "new", "fake", "--project", "demo", "--name", "d1")
	if c := onlyConv(t, dir); !c.ProjectManual {
		t.Fatalf("not manual: %+v", c)
	}
}

// --tool limits names and project moves to that tool; a dry run counts the
// names of conversations the same run would import.
func TestAgentsImportToolAndDryRunScope(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	w := filepath.Join(dir, "w")
	writeFile(t, filepath.Join(dir, "config/cairn/projects/api.toml"), `id = "api"
root = "`+w+`/api"

[[windows]]
key = "srv"
`)
	putConvs(t, dir,
		conv.Conversation{ID: "01A", Tool: "codex", NativeID: nativeUUID(1), Cwd: w + "/api", State: conv.StateStopped},
		conv.Conversation{ID: "01B", Tool: "fake", NativeID: nativeUUID(2), Cwd: w + "/api", State: conv.StateStopped},
	)
	writeClaudeTranscript(t, dir, nativeUUID(3), dir, findT0, "hello", "ok")
	writeFile(t, filepath.Join(dir, ".local/share/ai-sessions.tsv"), "codex one\tcodex\t/w\t"+nativeUUID(1)+"\t1\t\n"+
		"fake two\tfake\t/w\t"+nativeUUID(2)+"\t1\t\n"+"new three\tclaude\t/w\t"+nativeUUID(3)+"\t1\t\n")
	if out := mustRun(t, "", "agent", "import", "--dry-run"); !strings.Contains(out, "would import 1") || !strings.Contains(out, "would name 3") {
		t.Fatalf("dry run:\n%s", out)
	}
	if out := mustRun(t, "", "agent", "import", "--tool", "fake"); !strings.Contains(out, "named 1") || !strings.Contains(out, "reassigned 1") {
		t.Fatalf("--tool fake:\n%s", out)
	}
	l, _ := testStore(dir).List(conv.Filter{Archived: true})
	for _, c := range l {
		switch c.ID {
		case "01A":
			if c.Name != "" || c.Project != "" {
				t.Fatalf("other tool changed: %+v", c)
			}
		case "01B":
			if c.Name != "fake two" || c.Project != "api" {
				t.Fatalf("fake not changed: %+v", c)
			}
		}
	}
}

// A name the owner cleared after an import is not given again.
func TestAgentsImportClearedNameStaysCleared(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	putConvs(t, dir, conv.Conversation{ID: "01A", Tool: "claude", NativeID: nativeUUID(1), State: conv.StateStopped})
	writeFile(t, filepath.Join(dir, ".local/share/ai-sessions.tsv"), "old name\tclaude\t/w\t"+nativeUUID(1)+"\t1\t\n")
	mustRun(t, "", "agent", "import")
	if c := onlyConv(t, dir); c.Name != "old name" {
		t.Fatalf("not named: %+v", c)
	}
	// No command clears a name yet; an overlay edit does (as the TUI or a
	// later command would, through curatedEdit).
	st := testStore(dir)
	b, _, err := st.ReadCurated("01A")
	if err != nil {
		t.Fatal(err)
	}
	var cu conv.Curated
	if err := cu.Decode(b); err != nil || !cu.NameImported {
		t.Fatalf("overlay %s: %v", b, err)
	}
	cu.Name = ""
	if err := st.WriteCurated("01A", cu); err != nil {
		t.Fatal(err)
	}
	if c := onlyConv(t, dir); c.Name != "" {
		t.Fatalf("not cleared: %+v", c)
	}
	if out := mustRun(t, "", "agent", "import"); !strings.Contains(out, "named 0") {
		t.Fatalf("named again:\n%s", out)
	}
	if c := onlyConv(t, dir); c.Name != "" {
		t.Fatalf("name came back: %+v", c)
	}
}

// An untitled conversation's label in agent ls ends in the end of its id,
// and that end (or the whole label) names it in the other commands.
func TestAgentsIdSuffixResolves(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	putConvs(t, dir,
		conv.Conversation{ID: "01KABCDEFG3X9ZA0", Tool: "claude", State: conv.StateStopped},
		conv.Conversation{ID: "01KABCDEFGAAAA11", Tool: "claude", State: conv.StateStopped},
		conv.Conversation{ID: "01KABCDEFGBBAA11", Tool: "codex", State: conv.StateStopped},
	)
	if out := mustRun(t, "", "agent", "ls", "--all"); !strings.Contains(out, "claude conversation 3x9za0") {
		t.Fatalf("ls --all:\n%s", out)
	}
	s := testStore(dir)
	for ref, want := range map[string]string{"3x9za0": "01KABCDEFG3X9ZA0", "claude conversation aaaa11": "01KABCDEFGAAAA11"} {
		mustRun(t, "", "agent", "name", ref, "picked "+want[len(want)-2:])
		if c, ok, err := s.Get(want); err != nil || !ok || c.Name != "picked "+want[len(want)-2:] {
			t.Fatalf("%q did not name %s: %+v %v", ref, want, c, err)
		}
	}
	if _, err := runHost(t, "", "agent", "name", "aa11", "x"); err == nil || !strings.Contains(err.Error(), "several") {
		t.Fatalf("ambiguous suffix: %v", err)
	}
}
