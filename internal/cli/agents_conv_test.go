package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/agents/conv"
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
	out := mustRun(t, "", "agents", "ls")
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
	if out := mustRun(t, "", "agents", "ls", "--ids"); !strings.Contains(out, "01A") || !strings.HasPrefix(strings.TrimSpace(out), "ID") {
		t.Fatalf("ls --ids:\n%s", out)
	}
	if out := mustRun(t, "", "agents", "ls", "--all"); !strings.Contains(out, "01C") {
		t.Fatalf("ls --all hides the empty conversation:\n%s", out)
	}
	var js []map[string]any
	if err := json.Unmarshal([]byte(mustRun(t, "", "agents", "ls", "--json")), &js); err != nil {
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
	out := mustRun(t, "", "agents", "import", "--dry-run")
	if !strings.Contains(out, "would name 1") {
		t.Fatalf("dry run:\n%s", out)
	}
	out = mustRun(t, "", "agents", "import")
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
	if out := mustRun(t, "", "agents", "import"); !strings.Contains(out, "named 0") || len(historyEvents(t)) != before+1 {
		t.Fatalf("not idempotent:\n%s", out)
	}
	// Another file is passed with --names; a missing one is no error.
	mustRun(t, "", "agents", "import", "--names", filepath.Join(dir, "none.tsv"))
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
	mustRun(t, "", "agents", "import")
	// An import fills empty projects only.
	if p := projects(); p["01A"] != "api" || p["01B"] != "demo" || p["01C"] != "demo" || p["01D"] != "demo" {
		t.Fatalf("after import %v", p)
	}
	out := mustRun(t, "", "agents", "import", "--reassign")
	if !strings.Contains(out, "reassigned 1") {
		t.Fatalf("reassign:\n%s", out)
	}
	// The deepest path wins, a window's pane cwd included; no match keeps
	// the project.
	if p := projects(); p["01A"] != "api" || p["01B"] != "api" || p["01C"] != "demo" || p["01D"] != "demo" {
		t.Fatalf("after reassign %v", p)
	}
}
