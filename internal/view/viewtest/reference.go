package viewtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/plan"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Size is how big a generated fixture is.
type Size int

const (
	// Small is a few of everything: enough for every row kind and the
	// planted secret, fast enough for every corpus test.
	Small Size = iota
	// Reference is the reference data set of spec §9: 30 projects, 150
	// panes, 500 conversations, 2 000 notes, 200 hub items × 3 tools.
	Reference
)

// counts are a size's numbers of each record.
type counts struct{ projects, panesPer, convs, notes, hubItems int }

func (s Size) counts() counts {
	if s == Reference {
		return counts{projects: 30, panesPer: 5, convs: 500, notes: 2000, hubItems: 200}
	}
	return counts{projects: 3, panesPer: 2, convs: 6, notes: 12, hubItems: 4}
}

// FixtureT0 is the time every generated record is stamped with.
var FixtureT0 = time.Date(2026, 12, 9, 11, 0, 0, 0, time.UTC)

// Fixture is a temp home filled with generated data of one Size, with
// the hostile corpus in its free text and Secret planted in an MCP
// argument (rendered, so it sits in a config diff), a transcript, a
// history snapshot (a part of a tool file cairn does not own) and, for
// the surfaces' fake jobs, whatever prints it.
type Fixture struct {
	Dir    string
	Env    view.Env
	Tmux   *Tmux
	Secret string
	// ConvIDs, TaskIDs and NoteRefs are the generated records, hostile
	// ones first.
	ConvIDs  []string
	TaskIDs  []string
	NoteRefs []string
}

// Source is the real Source over the fixture.
func (f Fixture) Source() view.Source { return view.NewSource(f.Env) }

// NewFixture is a Home (NewHome) filled by Populate, whose fake tmux has
// a session per project (one live pane per configured pane) and an
// unmanaged session with a hostile name. Doctor, host plan, ccusage and
// git answer from canned data instead of failing the test.
func NewFixture(t *testing.T, s Size) Fixture {
	t.Helper()
	h := NewHome(t)
	f := Populate(t, h.Env.Dirs, s)
	f.Dir, f.Env, f.Tmux = h.Dir, h.Env, h.Tmux
	c := s.counts()
	var snap tmux.Snapshot
	pane := 0
	for i := range c.projects {
		id := projectID(i)
		var ps []tmux.Pane
		for j := range c.panesPer {
			pane++
			ps = append(ps, tmux.Pane{ID: fmt.Sprintf("%%%d", pane), Key: fmt.Sprintf("%s/main/%d", id, j+1), Index: j, PID: 1000 + pane,
				Cmd: "go", Dead: j == 1 && i == 0, DeadStatus: 1})
		}
		snap.Sessions = append(snap.Sessions, tmux.Session{ID: "$" + id, Name: id, Key: id,
			Windows: []tmux.Window{{ID: "@" + id, Key: id + "/main", Name: "main", Panes: ps}}})
	}
	snap.Sessions = append(snap.Sessions, tmux.Session{ID: "$h", Name: Hostile(" "),
		Windows: []tmux.Window{{ID: "@h", Name: Hostile(" "), Panes: []tmux.Pane{{ID: "%h", Cmd: Hostile(" "), Cwd: Hostile("/")}}}}})
	f.Tmux.Snap = snap
	f.Env.UsageRunner = usageRunner{}
	f.Env.UsageLookPath = func(string) (string, error) { return "/usr/bin/ccusage", nil }
	f.Env.GitRunner = gitRunner{}
	f.Env.Doctor = func(context.Context, string) ([]doctor.Result, error) {
		return []doctor.Result{
			{ID: "workspace.tmux", Title: "tmux found", Status: doctor.OK, Evidence: "tmux 3.5a"},
			{ID: "misc.corpus", Title: Hostile(" "), Status: doctor.Warn, Evidence: Hostile("\n"), Fix: Hostile(" ")},
		}, nil
	}
	f.Env.HostPlan = func(context.Context) (view.HostPlanJSON, error) {
		// The cli builds the plan; its root actions pass view.HostActions,
		// as here, with the corpus and the secret in a file's content.
		return view.HostPlanJSON{
			Sleep: []view.SettingJSON{{Key: "host.sleep.lid", Value: "suspend-then-hibernate"}},
			Root: view.HostActions([]plan.Action{{Kind: plan.WriteFile, Path: "/etc/systemd/sleep.conf.d/10-cairn.conf",
				Content: []byte("# managed by cairn host\n" + Hostile("\n") + "\nToken=" + f.Secret + "\n"), NeedsRoot: true}}),
			Blockers: []string{},
		}, nil
	}
	return f
}

// readOr is the file at p, or def when it cannot be read.
func readOr(p, def string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return def
	}
	return string(b)
}

// usageRunner answers ccusage for any session with fixed numbers.
type usageRunner struct{}

func (usageRunner) Run(_ context.Context, _ string, args ...string) ([]byte, error) {
	id := ""
	for i, a := range args {
		if a == "--id" && i+1 < len(args) {
			id = args[i+1]
		}
	}
	return []byte(`{"sessionId":"` + id + `","totalTokens":1200,"totalCost":0.75}`), nil
}

// gitRunner is git in a directory that is no repository.
type gitRunner struct{}

func (gitRunner) Run(context.Context, string, ...string) ([]byte, error) {
	return nil, errors.New("fatal: not a git repository")
}

func projectID(i int) string { return fmt.Sprintf("project-%02d", i) }

func taskID(i int) string { return fmt.Sprintf("01JT%022d", i) }

// MarkupOnly is the part of the corpus a field that refuses control
// characters (a task title, a TOML string) can hold.
const MarkupOnly = `<script>alert(1)</script> "><img src=x onerror=alert(1)> ' onmouseover='x javascript:alert(1)`

// Populate writes the generated data of size s into the home whose
// directories are dirs (Dirs.Home is the home): projects, conversations
// with transcripts, tasks, notes, a config hub and history. A hub.toml
// or codex config already there is added to, not replaced. It touches
// nothing outside dirs.
func Populate(t testing.TB, dirs xdg.Dirs, s Size) Fixture {
	t.Helper()
	c := s.counts()
	f := Fixture{Secret: Secret()}
	w := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := Hostile(" ")

	// Projects: one window of panesPer panes each; the first pane of the
	// first project carries the corpus markup in its title and command.
	for i := range c.projects {
		id := projectID(i)
		root := filepath.Join(dirs.Home, "src", id)
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		var panes []workspace.Pane
		for j := range c.panesPer {
			p := workspace.Pane{Title: fmt.Sprintf("pane-%d", j), Run: []string{"go", "run", "./cmd/" + id}, Restart: "on-failure"}
			if j > 0 {
				p.Split = "h"
			}
			if i == 0 && j == 0 {
				// A project file refuses control characters.
				p.Title, p.Run = MarkupOnly, []string{"echo", MarkupOnly}
			}
			panes = append(panes, p)
		}
		p := workspace.Project{ID: id, Session: id, Root: root, Status: workspace.StatusActive,
			Windows: []workspace.Window{{Key: "main", Panes: panes}}}
		b, err := workspace.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		w(filepath.Join(dirs.Config, "projects", id+".toml"), string(b))
	}

	// Conversations: claude ones have a transcript; the first has the
	// corpus in its name and the secret (also split by an escape) in its
	// transcript.
	store := view.AgentStore(dirs, fsx.Root{Dir: "/"})
	states := []string{conv.StateWaiting, conv.StateWorking, conv.StateIdle, conv.StateStopped}
	for i := range c.convs {
		id := fmt.Sprintf("01JW%022d", i)
		native := fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
		tool := "claude"
		if i%3 == 2 {
			tool = "codex"
		}
		name := fmt.Sprintf("conversation %d", i)
		if i == 0 {
			name = h
		}
		proj := projectID(i % c.projects)
		cv := conv.Conversation{ID: id, Tool: tool, NativeID: native, Name: name, Project: proj,
			Cwd: filepath.Join(dirs.Home, "src", proj), State: states[i%len(states)], StateSource: "hook",
			LastActivityAt: FixtureT0.Add(-time.Duration(i) * time.Minute), CreatedAt: FixtureT0.Add(-time.Duration(i+60) * time.Minute)}
		if i < 3 {
			cv.Task = taskID(i)
		}
		if i == 0 {
			cv.WaitingReason = h
		}
		if err := store.Put(cv); err != nil {
			t.Fatal(err)
		}
		f.ConvIDs = append(f.ConvIDs, id)
		if tool != "claude" {
			continue
		}
		texts := []string{"fix the login flow", "the session cookie expires early"}
		if i == 0 {
			texts = []string{"use token " + f.Secret + " please", Hostile("\n"), "split " + secretParts[0] + "\x1b[1m" + strings.Join(secretParts[1:], ""),
				"export GITHUB_TOKEN=" + f.Secret}
		}
		var b strings.Builder
		for k, tx := range texts {
			role := "user"
			if k%2 == 1 {
				role = "assistant"
			}
			line, err := json.Marshal(map[string]any{"type": role, "sessionId": native, "cwd": cv.Cwd,
				"timestamp": cv.CreatedAt.Add(time.Duration(k) * time.Second).Format(time.RFC3339),
				"message":   map[string]any{"role": role, "content": tx}})
			if err != nil {
				t.Fatal(err)
			}
			b.Write(line)
			b.WriteByte('\n')
		}
		w(filepath.Join(dirs.Home, ".claude", "projects", "-w", native+".jsonl"), b.String())
	}

	// Tasks: open, review and done, the first titled with the markup of
	// the corpus (a task title refuses control characters).
	for i, st := range []string{task.StatusOpen, task.StatusReview, task.StatusDone} {
		title := fmt.Sprintf("Task %d", i)
		if i == 0 {
			title = MarkupOnly
		}
		tk := task.Task{ID: taskID(i), Title: title, Slug: fmt.Sprintf("task-%d", i), Project: projectID(0),
			Isolation: task.IsolationHere, Status: st, CreatedAt: FixtureT0.Add(-time.Duration(i) * time.Hour),
			Repos: []task.Repo{{Repo: filepath.Join(dirs.Home, "src", projectID(0)), Base: "main", BaseCommit: strings.Repeat("a", 40),
				Branch: fmt.Sprintf("task/task-%d", i)}}}
		b, err := tk.Encode()
		if err != nil {
			t.Fatal(err)
		}
		w(task.Path(dirs, tk.ID), string(b))
		f.TaskIDs = append(f.TaskIDs, tk.ID)
	}

	// Notes: managed decisions spread over the projects; the first has
	// the corpus in its title and body.
	kb := filepath.Join(dirs.Data, "knowledge")
	for i := range c.notes {
		proj := projectID(i % c.projects)
		rel := fmt.Sprintf("%s/note-%04d.md", proj, i)
		title, body := fmt.Sprintf("Note about part %d of the system", i), "Pool size is 2×CPU.\n"
		if i == 0 {
			title, body = strings.NewReplacer("\n", " ", "\"", "'").Replace(h), Hostile("\n")+"\n"
		}
		title = strings.ReplaceAll(title, "\x00", "")
		w(filepath.Join(kb, rel), fmt.Sprintf("---\ncairn: 1\nid: 01JDQ8%020d\ntitle: %q\ntype: decision\nproject: %s\n"+
			"created: 2026-11-01T09:00:00Z\nupdated: 2026-11-01T09:00:00Z\n---\n%s", i, title, proj, body))
		f.NoteRefs = append(f.NoteRefs, strings.TrimSuffix(rel, ".md"))
	}

	// Config hub: skills rendered into claude, codex and agy, and one MCP
	// server whose argument is the secret.
	for _, d := range []string{".claude", ".codex", ".gemini/config", ".gemini/antigravity-cli"} {
		if err := os.MkdirAll(filepath.Join(dirs.Home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	hubDir := filepath.Join(dirs.Config, "hub")
	var hub strings.Builder
	hub.WriteString(readOr(filepath.Join(hubDir, "hub.toml"), "version = 1\n") + "\n[mcp.corpus]\ncommand = \"corpus-mcp\"\nargs = [\"--password\", \"" + ArgSecret + "\"]\n" +
		"tools = [\"claude\", \"codex\"]\n")
	for i := range c.hubItems - 1 {
		id := fmt.Sprintf("s%03d", i)
		fmt.Fprintf(&hub, "\n[skill.%s]\ntools = [\"claude\", \"codex\", \"agy\"]\n", id)
		desc := "skill " + id
		w(filepath.Join(hubDir, "skills", id, "SKILL.md"), "---\nname: "+id+"\ndescription: "+desc+"\n---\n"+strings.Repeat("Body line.\n", 10))
	}
	w(filepath.Join(hubDir, "hub.toml"), hub.String())
	// The hub refuses a literal secret, so the secret sits beside the
	// rendered entries, in servers of the user's own: the diffs of
	// mcp.corpus show it as context.
	if readOr(filepath.Join(dirs.Home, ".claude.json"), "") == "" {
		w(filepath.Join(dirs.Home, ".claude.json"), `{"mcpServers":{"theirs":{"command":"x","env":{"GH":"`+f.Secret+`"}}}}`+"\n")
	}
	codex := filepath.Join(dirs.Home, ".codex", "config.toml")
	w(codex, readOr(codex, "")+"\n[mcp_servers.theirs]\ncommand = \"x\"\nargs = [\""+f.Secret+"\"]\n")

	// History: a config change whose snapshot holds a part of a tool file
	// cairn does not own (another MCP server with the secret in its env),
	// and an event with the corpus in its summary.
	claudeJSON := filepath.Join(dirs.Home, ".claude.json")
	before := `{"mcpServers":{"theirs":{"command":"x","env":{"GH":"` + f.Secret + `"}}}}` + "\n"
	after := `{"mcpServers":{"theirs":{"command":"x","env":{"GH":"` + f.Secret + `"}},"corpus":{"command":"corpus-mcp"}}}` + "\n"
	hs := history.Store{Root: fsx.Root{Dir: "/"}, Path: filepath.Join(dirs.State, "history.jsonl")}
	if err := os.MkdirAll(dirs.State, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := hs.Append("config.apply", "config apply", []history.FileChange{{Path: claudeJSON, Before: []byte(before),
		After: []byte(after), BeforeExists: true, AfterExists: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := hs.Append("project edit", "project edit "+h, []history.FileChange{{Path: filepath.Join(dirs.Config, "projects", "project-00.toml"),
		Before: []byte("# " + Hostile("\n") + "\n"), After: []byte("# edited " + f.Secret + "\n"), BeforeExists: true, AfterExists: true}}); err != nil {
		t.Fatal(err)
	}
	return f
}
