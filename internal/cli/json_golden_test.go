package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/agents/usage"
	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/detect"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/plan"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/trash"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// The JSON golden corpus (U0 gate): every --json output of the CLI, captured
// before the read models move to internal/view. A golden file is never
// edited by hand; later tasks only add cases.

var update = flag.Bool("update", false, "rewrite golden files")

// goldenJSONDir is absolute (resolved when the test binary starts in the
// package directory), so a case that changes the working directory still
// reads and writes the corpus.
var goldenJSONDir = func() string {
	d, err := filepath.Abs("testdata/golden/json")
	if err != nil {
		panic(err)
	}
	return d
}()

// jsonT0 is the fixed time of every record the fixture writes.
var jsonT0 = time.Date(2026, 11, 2, 9, 30, 0, 0, time.UTC)

// jsonFix is the reference home of the golden corpus.
type jsonFix struct {
	dir  string // HOME and the root of every fixture path
	fd   *fakeDriver
	kb   string // knowledge root
	demo string // project demo's root
}

// Conversation ids of the fixture.
const (
	jsonConvWaiting  = "01JW00000000000000000000W1"
	jsonConvWorking  = "01JW00000000000000000000R1"
	jsonConvArchived = "01JW00000000000000000000A1"
	jsonConvImported = "01JW00000000000000000000I1"
)

// Note ids of the fixture.
const (
	jsonNoteDecision = "01JDQ8ABCDEFGHJKMNPQRSTV01"
	jsonNoteUnknown  = "01JDQ8ABCDEFGHJKMNPQRSTV02"
)

const jsonHub = `version = 1

[context.base]
tools = ["claude"]

[mcp.srv]
command = "srv-mcp"
args = ["stdio"]
env = { SRV_TOKEN = { env = "SRV_TOKEN" } }
tools = ["codex"]
`

// jsonFixture builds the reference home: a live session demo (one dead
// pane, one extra pane) beside an unmanaged session scratch; projects demo
// (active), old (archived) and broken.toml (a load error); conversations
// waiting, working with risk and archived; tasks fix-login (open, worktree)
// and docs (review); a knowledge root with three notes, one with an
// unknown anchor; a hub with context.base and an untrusted mcp.srv; a faked
// ccusage.
func jsonFixture(t *testing.T) *jsonFix {
	t.Helper()
	dir, fd := wsTestEnv(t)
	f := &jsonFix{dir: dir, fd: fd, kb: filepath.Join(dir, "data/cairn/knowledge"), demo: filepath.Join(dir, "src/demo")}
	for _, k := range []string{"CAIRN_ORIGIN", "CLAUDE_CONFIG_DIR", "CODEX_HOME", "EDITOR", "VISUAL", "NO_COLOR"} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
	setTTY(t, false)
	// File times (a foreign note's created/updated) print in local time.
	// Swapping the global time.Local is safe only because no test in
	// internal/cli calls t.Parallel; one that did would race with this.
	oldLocal := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = oldLocal })

	// Seams: no real tool, tmux server, systemctl or ccusage is reached.
	oldExe, oldHubLook, oldUsageLook, oldUsageRun := exePath, hubLookPath, usageLookPath, usageRunner
	oldClient, oldRunner, oldInteractive := newTmuxClient, hostRunner, interactive
	t.Cleanup(func() {
		exePath, hubLookPath, usageLookPath, usageRunner = oldExe, oldHubLook, oldUsageLook, oldUsageRun
		newTmuxClient, hostRunner, interactive = oldClient, oldRunner, oldInteractive
	})
	exePath = func() (string, error) { return testSelf, nil }
	t.Cleanup(confighub.SetCairnPathForTest(func() (string, error) { return testSelf, nil }))
	hubLookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	usageLookPath = func(string) (string, error) { return "/usr/bin/ccusage", nil }
	usageRunner = &execx.FakeRunner{Responses: map[string]execx.Response{
		"/usr/bin/ccusage session --id " + nativeUUID(1) + " --json --offline": {
			Out: []byte(`{"sessionId":"` + nativeUUID(1) + `","totalTokens":1200,"totalCost":0.75}`)},
		"/usr/bin/ccusage session --id " + nativeUUID(2) + " --json --offline": {
			Out: []byte(`{"sessionId":"` + nativeUUID(2) + `","totalTokens":300,"totalCost":0.25}`)},
	}}
	ro := &roRunner{version: "3.4"}
	newTmuxClient = func(socket string) tmux.Client { return tmux.Client{R: ro, Socket: socket} }
	hostRunner = ro
	interactive = func(io.Reader) bool { return false }

	// Tool directories the hub renders into.
	for _, d := range []string{".claude", ".codex", ".gemini/config", ".gemini/antigravity-cli"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Projects.
	if err := os.MkdirAll(f.demo, 0o755); err != nil {
		t.Fatal(err)
	}
	addProject(t, "demo", f.demo)
	addProject(t, "old", f.demo)
	mustRun(t, "", "project", "archive", "old")
	writeFile(t, filepath.Join(dir, "config/cairn/projects/broken.toml"), "id = \"broken\"\nroot = [\n")

	// tmux: session demo with its pane dead and an extra pane, and an
	// unmanaged session scratch.
	fd.sessions = []*fSession{
		{id: "$1", name: "demo", key: "demo", windows: []*fWindow{{id: "@1", key: "demo/main", name: "main", panes: []*fPane{
			{id: "%1", key: "demo/main/1", pid: 101, dead: true, cmd: "sh"},
			{id: "%2", key: "demo/main/9", pid: 102, cmd: "sh"},
		}}}},
		{id: "$2", name: "scratch", windows: []*fWindow{{id: "@2", name: "zsh", panes: []*fPane{
			{id: "%3", pid: 103, cmd: "zsh"},
		}}}},
	}

	// Conversations, with fixed timestamps.
	s := testStore(dir)
	arch := jsonT0.Add(-24 * time.Hour)
	putLive(t, s, conv.Conversation{ID: jsonConvWaiting, Tool: "claude", NativeID: nativeUUID(1), Name: "fix login",
		Project: "demo", Task: "01JT0000000000000000000FIX", Cwd: f.demo, State: conv.StateWaiting,
		StateSource: "hook", WaitingReason: "permission: Bash", LastActivityAt: jsonT0, CreatedAt: jsonT0.Add(-time.Hour)}, true)
	putLive(t, s, conv.Conversation{ID: jsonConvWorking, Tool: "claude", NativeID: nativeUUID(2), Name: "docs pass",
		Project: "demo", Tags: []string{"docs"}, Cwd: f.demo, Risk: true, Profile: "yolo", State: conv.StateWorking,
		StateSource: "hook", LastActivityAt: jsonT0.Add(-time.Minute), CreatedAt: jsonT0.Add(-2 * time.Hour)}, true)
	putLive(t, s, conv.Conversation{ID: jsonConvArchived, Tool: "codex", NativeID: nativeUUID(3), Name: "spike",
		Project: "demo", Cwd: f.demo, State: conv.StateStopped, LastActivityAt: arch, CreatedAt: arch.Add(-time.Hour),
		ArchivedAt: &arch}, false)
	for _, p := range []string{
		writeClaudeTranscript(t, dir, nativeUUID(1), f.demo, jsonT0.Add(-time.Hour), "fix the login flow", "the session cookie expires early"),
		writeClaudeTranscript(t, dir, nativeUUID(2), f.demo, jsonT0.Add(-2*time.Hour), "write the docs", "docs written"),
		writeClaudeTranscript(t, dir, nativeUUID(4), filepath.Join(f.demo, "sub"), jsonT0.Add(-3*time.Hour), "an old login question", "answered"),
	} {
		// The transcript time is the last activity agents ls shows.
		if err := os.Chtimes(p, jsonT0, jsonT0); err != nil {
			t.Fatal(err)
		}
	}

	writeFile(t, filepath.Join(dir, "config/cairn/agents/profiles.toml"),
		"[profiles.careful]\nmodel = \"opus\"\neffort = \"high\"\n\n[profiles.yolo]\npermission_mode = \"bypassPermissions\"\n")

	// Tasks.
	for _, tk := range []task.Task{
		{ID: "01JT0000000000000000000FIX", Title: "Fix login", Slug: "fix-login", Project: "demo", Isolation: task.IsolationWorktree,
			Status: task.StatusOpen, CreatedAt: jsonT0.Add(-time.Hour), Repos: []task.Repo{{Repo: f.demo, Base: "main",
				BaseCommit: strings.Repeat("a", 40), Branch: "task/fix-login", Worktree: filepath.Join(dir, "worktrees/demo/fix-login")}}},
		{ID: "01JT000000000000000000DOCS", Title: "Docs", Slug: "docs", Project: "demo", Isolation: task.IsolationHere,
			Status: task.StatusReview, CreatedAt: jsonT0.Add(-2 * time.Hour), Repos: []task.Repo{{Repo: f.demo, Base: "main",
				BaseCommit: strings.Repeat("b", 40), Branch: "task/docs"}}},
	} {
		b, err := tk.Encode()
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, task.Path(testDirs(t), tk.ID), string(b))
	}

	// Knowledge: a managed decision, a foreign note, and a managed note
	// whose anchor cannot be checked (demo is not a git repository).
	kbPut(t, f.kb, "demo/pool.md", "---\ncairn: 1\nid: "+jsonNoteDecision+"\ntitle: Pool size\ntype: decision\nproject: demo\n"+
		"tags: [db]\ncreated: 2026-11-01T09:00:00Z\nupdated: 2026-11-01T09:00:00Z\n---\nKeep the login pool at eight.\n")
	kbPut(t, f.kb, "foreign.md", "# Foreign note\nlogin needle text\n")
	if err := os.Chtimes(filepath.Join(f.kb, "foreign.md"), jsonT0, jsonT0); err != nil {
		t.Fatal(err)
	}
	kbPut(t, f.kb, "demo/anchored.md", "---\ncairn: 1\nid: "+jsonNoteUnknown+"\ntitle: Anchored\ntype: fact\nproject: demo\n"+
		"anchors:\n  - demo:main.go at="+strings.Repeat("c", 40)+" obj="+strings.Repeat("d", 40)+"\n"+
		"created: 2026-11-01T10:00:00Z\nupdated: 2026-11-01T10:00:00Z\n---\nmain.go starts the login server.\n")

	// Config hub.
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), jsonHub)
	hubPut(t, filepath.Join(hubDir(dir), "context", "base.md"), "Base\n")
	hubPut(t, filepath.Join(dir, ".claude", "CLAUDE.md"), "mine\n")
	hubPut(t, filepath.Join(dir, ".codex", "config.toml"), "[mcp_servers.fs]\ncommand = \"fs-mcp\"\n")
	return f
}

type jsonCase struct {
	name  string
	args  []string
	setup func(t *testing.T, f *jsonFix)
	stdin string
	tty   bool
}

// volatile lists, per case, the JSON pointers of run-time values (a "*"
// segment matches any key or index). Reviewed with the corpus: only
// timestamps and ids made at run time, nothing else.
var volatile = map[string][]string{
	// The id of a record import would create is new on every run.
	"agent_import": {"/created/*/id"},
	// The approval hash covers the rendering's target path, which is under
	// the fixture's temp root: it differs on every run.
	"config_trust_ls": {"/*/hash"},
	// History events are stamped with the time they were recorded.
	"history":      {"/events/*/ts"},
	"history_show": {"/ts"},
	// A project file holds its root, which is under the fixture's temp
	// root: its revision differs on every run.
	"project_ls": {"/*/rev"},
	// The layout commands print the file's revision after the change.
	"project_window_add":    {"/rev"},
	"project_window_rm":     {"/rev"},
	"project_window_rename": {"/rev"},
	"project_window_mv":     {"/rev"},
	"project_dir_add":       {"/rev"},
	"project_dir_rm":        {"/rev"},
	"project_rename":        {"/rev"},
}

func jsonCases() []jsonCase {
	trusted := func(t *testing.T, f *jsonFix) {
		t.Helper()
		trustViaCLI(t, "mcp.srv")
	}
	applied := func(t *testing.T, f *jsonFix) {
		t.Helper()
		trusted(t, f)
		mustRun(t, "", "config", "apply", "--yes")
	}
	return []jsonCase{
		// Reads.
		{name: "status", args: []string{"status", "--json"}},
		{name: "sync_plan", args: []string{"sync", "--plan", "--json"}},
		{name: "sync_plan_demo", args: []string{"sync", "demo", "--plan", "--json"}},
		{name: "agent_ls", args: []string{"agent", "ls", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			// The working conversation is bound to an agent pane of demo,
			// so its pane is not empty.
			file := filepath.Join(f.dir, "config/cairn/projects/demo.toml")
			p, err := workspace.Decode([]byte(readFile(t, file)))
			if err != nil {
				t.Fatal(err)
			}
			p.AddAgentPane(jsonConvWorking)
			b, err := workspace.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, file, string(b))
		}},
		{name: "agent_approve", args: []string{"agent", "approve", jsonConvWaiting, "--json"}, setup: permissionPrompt},
		{name: "agent_deny", args: []string{"agent", "deny", jsonConvWaiting, "--json"}, setup: permissionPrompt},
		{name: "agent_ls_archived", args: []string{"agent", "ls", "--archived", "--json"}},
		{name: "agent_find", args: []string{"agent", "find", "login", "--archived", "--json"}},
		{name: "agent_import", args: []string{"agent", "import", "--dry-run", "--json"}},
		{name: "agent_doctor", args: []string{"agent", "doctor", "--json"}},
		{name: "doctor_secrets", args: []string{"doctor", "secrets", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			p := filepath.Join(f.dir, "leak.jsonl")
			writeFile(t, p, secretLine("hello")+secretLine("OPENAI_API_KEY="+secretOpenAI))
			putConvs(t, f.dir, conv.Conversation{ID: "01JW00000000000000000000S1", Name: "env debug", Tool: "claude",
				TranscriptRef: p, Project: "demo", LastActivityAt: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)})
		}},
		{name: "agent_hooks_status", args: []string{"agent", "hooks", "status", "--json"}},
		{name: "agent_hooks_install_plan", args: []string{"agent", "hooks", "install", "--tool", "claude", "--plan", "--json"}, setup: jsonHookSelf},
		{name: "agent_hooks_uninstall_plan", args: []string{"agent", "hooks", "uninstall", "--tool", "claude", "--plan", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			jsonHookSelf(t, f)
			mustRun(t, "", "agent", "hooks", "install", "--tool", "claude", "--yes")
		}},
		{name: "config_ls", args: []string{"config", "ls", "--json"}},
		{name: "config_memory", args: []string{"config", "memory", "demo", "--json"}},
		{name: "agent_profile_ls", args: []string{"agent", "profile", "ls", "--json"}},
		{name: "agent_usage_by_project", args: []string{"agent", "usage", "--by", "project", "--json"}},
		{name: "task_ls", args: []string{"task", "ls", "--json"}},
		{name: "todo_ls", args: []string{"todo", "ls", "demo", "--all", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			old := boardNow
			boardNow = func() time.Time { return time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC) }
			t.Cleanup(func() { boardNow = old })
			mustRun(t, "", "todo", "add", "demo", "write the docs")
			mustRun(t, "", "todo", "add", "demo", "fix login", "--conv", jsonConvWorking)
			mustRun(t, "", "todo", "start", "demo/1")
			mustRun(t, "", "todo", "add", "demo", "ship it")
			mustRun(t, "", "todo", "done", "demo/3")
		}},
		{name: "note_find", args: []string{"note", "find", "login", "--json"}},
		{name: "note_ls", args: []string{"note", "ls", "--json"}},
		{name: "note_show", args: []string{"note", "show", "demo/pool", "--json"}},
		{name: "note_status", args: []string{"note", "status", "--json"}},
		{name: "config_show", args: []string{"config", "show", "--json"}},
		{name: "config_status", args: []string{"config", "status", "--json"}},
		{name: "config_diff", args: []string{"config", "diff", "--json"}},
		{name: "config_apply_dry_run", args: []string{"config", "apply", "--dry-run", "--json"}},
		{name: "config_trust_ls", args: []string{"config", "trust", "ls", "--json"}, setup: trusted},
		{name: "config_adopt_scan", args: []string{"config", "adopt", "--json"}},
		{name: "config_drift", args: []string{"config", "drift", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			// Codex's user AGENTS.md is off by default: enable it so
			// context.base is shared by two tools, then change one by hand.
			desc := readFile(t, filepath.Join("..", "confighub", "targets", "codex.toml"))
			hubPut(t, filepath.Join(hubDir(f.dir), "targets", "codex.toml"), strings.Replace(desc,
				"context_max_bytes = 32768\nenabled = false", "context_max_bytes = 32768\nenabled = true", 1))
			hubPut(t, filepath.Join(hubDir(f.dir), "hub.toml"), strings.Replace(jsonHub,
				"[context.base]\ntools = [\"claude\"]", "[context.base]\ntools = [\"claude\", \"codex\"]", 1))
			applied(t, f)
			md := filepath.Join(f.dir, ".claude", "CLAUDE.md")
			hubPut(t, md, strings.Replace(readFile(t, md), "Base", "Base by hand", 1))
		}},
		{name: "config_doctor", args: []string{"config", "doctor", "--json"}},
		{name: "doctor_workspace", args: []string{"doctor", "workspace", "--json"}},
		{name: "doctor_knowledge", args: []string{"doctor", "knowledge", "--json"}},
		{name: "doctor_confighub", args: []string{"doctor", "confighub", "--json"}},
		{name: "doctor_nvim", args: []string{"doctor", "nvim", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			// nvim 0.13.0 is installed; the plugin is not (an optional skip).
			oldLook, oldVer := nvimLookPath, nvimVersion
			t.Cleanup(func() { nvimLookPath, nvimVersion = oldLook, oldVer })
			nvimLookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
			nvimVersion = func(context.Context, string) (string, error) { return "NVIM v0.13.0\n", nil }
		}},
		{name: "history", args: []string{"history", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			// An undo made from the terminal UI: the archive of old is
			// undone and the undo event carries its origin.
			t.Setenv("CAIRN_ORIGIN", "tui")
			mustRun(t, "", "undo")
			_ = os.Unsetenv("CAIRN_ORIGIN")
		}},
		{name: "history_show", args: []string{"history", "show", "000003", "--json"}},
		{name: "host_plan", args: []string{"host", "plan", "--json"}, setup: jsonHostStubs},
		{name: "host_disk-clean", args: []string{"host", "disk-clean", "--json"}, setup: jsonDiskStubs},
		{name: "host_backup_run", args: []string{"host", "backup", "run", "--json"}},
		{name: "wip_ls", args: []string{"wip", "ls", "--all", "--json"}},
		{name: "account_ls", args: []string{"account", "ls", "--json"}},
		{name: "account_usage", args: []string{"account", "usage", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			// An old cache: shown as it is, a refresh asked (not run here).
			old := usageSpawn
			t.Cleanup(func() { usageSpawn = old })
			usageSpawn = func() {}
			at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
			r := usage.Report{UpdatedAt: at, Accounts: []usage.Account{
				{Tool: "claude", Name: "main", Email: "me@example.com", Plan: "max", State: usage.StateOK, FetchedAt: at, TokensToday: 1200, Tokens7d: 9000,
					Windows: []usage.Window{{Label: "5h", Percent: 92, ResetsAt: at.Add(2 * time.Hour)}, {Label: "7d", Percent: 40}}},
				{Tool: "codex", Name: "main", State: usage.StateExpired, Note: "login expired — cairn account login codex main", Windows: []usage.Window{}},
			}}
			if err := usage.Save(xdg.Dirs{State: filepath.Join(f.dir, "state/cairn")}, r); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "project_ls", args: []string{"project", "ls", "--all", "--json"}},
		{name: "project_which", args: []string{"project", "which", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			// The current directory is the fixture's task worktree: the
			// task fix-login of demo (not a git checkout, so no branch).
			wt := filepath.Join(f.dir, "worktrees/demo/fix-login")
			if err := os.MkdirAll(wt, 0o755); err != nil {
				t.Fatal(err)
			}
			t.Chdir(wt)
		}},
		{name: "project_import_list", args: []string{"project", "import", "--list", "--json"}},
		{name: "system_tmux_service_status", args: []string{"system", "tmux", "service", "status", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			writeFile(t, filepath.Join(f.dir, "config/systemd/user/cairn-tmux.service"), "[Unit]\n")
		}},
		{name: "web_service_status", args: []string{"web", "service", "status", "--json"}},
		{name: "system_trash_ls", args: []string{"system", "trash", "ls", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			src := filepath.Join(f.dir, ".claude/projects/p/s.jsonl")
			writeFile(t, src, "{}\n")
			at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
			if _, err := trash.Put(filepath.Join(f.dir, "state/cairn/trash"), src,
				trash.Item{ID: "2026-12-01/090000-x-1", Conv: "01J9", Tool: "claude", Title: "fix login", Event: "000009"}, at); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "agent_show", args: []string{"agent", "show", "fix login", "--json"}},
		{name: "agent_set", args: []string{"agent", "set", "fix login", "--profile", "", "--json"}},
		{name: "system_trash_restore", args: []string{"system", "trash", "restore", "2026-12-01/090000-x-1", "--json"}, setup: jsonTrashItem},
		{name: "system_trash_empty", args: []string{"system", "trash", "empty", "--yes", "--json"}, setup: jsonTrashItem},
		{name: "config_trust_preview", args: []string{"config", "trust", "mcp.srv", "--preview", "--json"}},
		{name: "task_finish_dry_run_merge", args: []string{"task", "finish", "fix-login", "--merge", "--dry-run", "--json"}, setup: jsonGitTask},
		{name: "config_explain_all", args: []string{"config", "explain", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			writeFile(t, filepath.Join(f.dir, "config/cairn/cairn.toml"), "[tasks]\nbranch_prefix = \"wip/\"\n")
		}},
		{name: "settings_get", args: []string{"settings", "tasks.branch_prefix", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			writeFile(t, filepath.Join(f.dir, "config/cairn/cairn.toml"), "[tasks]\nbranch_prefix = \"wip\" # mine\n")
		}},
		{name: "settings_set", args: []string{"settings", "agents.max_running", "2", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			writeFile(t, filepath.Join(f.dir, "config/cairn/cairn.toml"), "# mine\n[agents]\n")
		}},
		// Writes, each in its own fixture.
		{name: "config_apply_yes", args: []string{"config", "apply", "--yes", "--json"}},
		{name: "config_rm", args: []string{"config", "rm", "context.base", "--yes", "--json"}, setup: applied},
		{name: "config_release", args: []string{"config", "release", "context.base", "--yes", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			// A second context item shares CLAUDE.md with context.base, so
			// the release warns. Release never writes or skips a file: its
			// written and skipped are always empty (apply_yes covers them).
			hubPut(t, filepath.Join(hubDir(f.dir), "hub.toml"), jsonHub+"\n[context.extra]\ntools = [\"claude\"]\n")
			hubPut(t, filepath.Join(hubDir(f.dir), "context", "extra.md"), "Extra\n")
			applied(t, f)
		}},
		{name: "config_untrust", args: []string{"config", "untrust", "mcp.srv", "--json"}, setup: trusted},
		{name: "config_trust", args: []string{"config", "trust", "mcp.srv", "--json"}, stdin: "y\n", tty: true, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			// mcp.srv renders for agy too; codex's rendering is approved
			// first, so the run approves agy's and lists codex's as already.
			hubPut(t, filepath.Join(hubDir(f.dir), "hub.toml"), strings.Replace(jsonHub,
				"tools = [\"codex\"]", "tools = [\"agy\", \"codex\"]", 1))
			setTTY(t, true)
			if out, err := runHost(t, "y\n", "config", "trust", "mcp.srv", "--tool", "codex"); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
		}},
		{name: "config_adopt_items_yes", args: []string{"config", "adopt", "--item", "codex:mcp.fs", "--yes", "--json"}},
		{name: "project_window_add", args: []string{"project", "window", "add", "demo", "logs", "--cmd", "tail -f x.log", "--json"}},
		{name: "project_window_rm", args: []string{"project", "window", "rm", "demo", "logs", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			mustRun(t, "", "project", "window", "add", "demo", "logs")
		}},
		{name: "project_window_rename", args: []string{"project", "window", "rename", "demo", "main", "shell", "--json"}},
		{name: "project_window_mv", args: []string{"project", "window", "mv", "demo", "logs", "--at", "1", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			mustRun(t, "", "project", "window", "add", "demo", "logs")
		}},
		{name: "project_dir_add", args: []string{"project", "dir", "add", "demo", "~/docs", "--json"}},
		{name: "project_dir_rm", args: []string{"project", "dir", "rm", "demo", "~/docs", "--json"}},
		{name: "project_rename", args: []string{"project", "rename", "old", "older", "--json"}},
		{name: "note_add", args: []string{"note", "add", "Retry budget", "--project", "demo", "--type", "decision",
			"--text-file", "-", "--json"}, stdin: "Three retries, then fail.\n"},
		{name: "note_edit", args: []string{"note", "edit", "foreign", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			fakeEditor(t, func(p string) error { return os.WriteFile(p, []byte("# Foreign note\nedited\n"), 0o644) })
		}},
		{name: "note_rm_yes", args: []string{"note", "rm", "foreign", "--yes", "--json"}},
		{name: "note_adopt_yes", args: []string{"note", "adopt", "foreign", "--yes", "--json"}},
		{name: "note_confirm", args: []string{"note", "confirm", "demo/anchored", "--json"}},
		{name: "note_archive", args: []string{"note", "archive", "demo/pool", "--json"}},
		{name: "note_unarchive", args: []string{"note", "unarchive", "demo/pool", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			mustRun(t, "", "note", "archive", "demo/pool")
		}},
		// Last: the codex session it writes would be imported by the
		// agents cases above.
		{name: "agent_quota", args: []string{"agent", "quota", "--json"}, setup: func(t *testing.T, f *jsonFix) {
			t.Helper()
			writeFile(t, filepath.Join(f.dir, ".codex/sessions/2026/11/20/rollout-2026-11-20T09-00-00-"+nativeUUID(5)+".jsonl"),
				`{"timestamp":"2026-11-20T09:30:00Z","type":"event_msg","payload":{"type":"token_count","rate_limits":`+
					`{"limit_id":"codex","primary":{"used_percent":42.5,"window_minutes":300,"resets_at":4118000000},`+
					`"secondary":{"used_percent":17,"window_minutes":10080,"resets_at":4118000000},"plan_type":"plus"}}}`+"\n")
		}},
	}
}

// jsonGitTask makes demo a git repository (fixed author, dates and
// default branch, so commit ids are stable) with task fix-login's branch
// and worktree: one commit on the branch, one uncommitted file.
func jsonGitTask(t *testing.T, f *jsonFix) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	gc := filepath.Join(f.dir, "gitconfig")
	writeFile(t, gc, "[init]\n\tdefaultBranch = main\n")
	when := jsonT0.Format(time.RFC3339)
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL": gc, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.invalid", "GIT_AUTHOR_DATE": when,
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.invalid", "GIT_COMMITTER_DATE": when,
	} {
		t.Setenv(k, v)
	}
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE"} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
	git(t, f.demo, "init", "-q", "-b", "main")
	writeFile(t, filepath.Join(f.demo, "README"), "demo\n")
	git(t, f.demo, "add", "README")
	git(t, f.demo, "commit", "-q", "-m", "init")
	base := git(t, f.demo, "rev-parse", "HEAD")
	wt := filepath.Join(f.dir, "worktrees/demo/fix-login")
	git(t, f.demo, "worktree", "add", "-q", "-b", "task/fix-login", wt)
	writeFile(t, filepath.Join(wt, "login.go"), "package login\n")
	git(t, wt, "add", "login.go")
	git(t, wt, "commit", "-q", "-m", "fix the login flow")
	writeFile(t, filepath.Join(wt, "notes.md"), "draft\n")
	ts := loadTaskFiles(t)
	for _, tk := range ts {
		if tk.Slug != "fix-login" {
			continue
		}
		tk.Repos[0].BaseCommit = base
		b, err := tk.Encode()
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, task.Path(testDirs(t), tk.ID), string(b))
	}
}

// jsonDiskStubs gives disk-clean a working docker through a fake runner,
// so its dry run plans the container rules and runs only docker info.
func jsonDiskStubs(t *testing.T, _ *jsonFix) {
	t.Helper()
	fakeContainerTools(t, &execx.FakeRunner{Responses: map[string]execx.Response{"docker info": {}}}, "docker")
}

// jsonHostStubs pins the host seams for host plan: a detected GNOME
// desktop, one user unit, one root drop-in, an empty system root and the
// binary below the fixture, and no ownership check.
func jsonHostStubs(t *testing.T, f *jsonFix) {
	t.Helper()
	oldDesired, oldCheck, oldDetect, oldBuilder, oldRoot := hostDesired, checkSelf, detectSystem, plan.RootBuilder, sysRoot
	t.Cleanup(func() {
		hostDesired, checkSelf, detectSystem, plan.RootBuilder, sysRoot = oldDesired, oldCheck, oldDetect, oldBuilder, oldRoot
	})
	sysRoot = fsx.Root{Dir: filepath.Join(f.dir, "sysroot")}
	if err := os.MkdirAll(sysRoot.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	detectSystem = func(context.Context) (detect.System, error) { return detect.System{Desktop: "gnome"}, nil }
	target := filepath.Join(f.dir, "config/systemd/user/cairn-test.service")
	hostDesired = func(context.Context, *config.Config, detect.System, string) ([]plan.Action, error) {
		return []plan.Action{{Kind: plan.WriteFile, Path: target, Content: []byte("[Unit]\nDescription=test\n"), Reason: "test unit"}}, nil
	}
	plan.RootBuilder = func(string, config.Host, detect.System, string) ([]plan.Action, error) {
		return []plan.Action{{Kind: plan.WriteFile, Path: "/etc/systemd/sleep.conf.d/50-cairn.conf", Content: []byte("cairn test\n"), NeedsRoot: true}}, nil
	}
	checkSelf = func(fsx.Root, string) error { return nil }
	// host resolves its own binary: a real file below the fixture (the
	// fixture's exePath is restored by jsonFixture).
	self := filepath.Join(f.dir, "bin", "cairn")
	writeFile(t, self, "")
	exePath = func() (string, error) { return self, nil }
}

func TestJSONGolden(t *testing.T) {
	for _, c := range jsonCases() {
		t.Run(c.name, func(t *testing.T) {
			f := jsonFixture(t)
			if c.setup != nil {
				c.setup(t, f)
			}
			setTTY(t, c.tty)
			cmd := NewRootCmd()
			var o, e bytes.Buffer
			cmd.SetOut(&o)
			cmd.SetErr(&e)
			cmd.SetIn(strings.NewReader(c.stdin))
			cmd.SetArgs(c.args)
			err := cmd.Execute()
			code := 0
			if err != nil {
				var ee *ExitError
				if !errors.As(err, &ee) {
					t.Fatalf("cairn %s: %v\nstdout:\n%s\nstderr:\n%s", strings.Join(c.args, " "), err, o.String(), e.String())
				}
				code = ee.Code
			}
			out := o.Bytes()
			assertOneJSON(t, out, e.String())
			got := normalizeJSON(t, f, out)
			checkGolden(t, c.name+".json", got)
			exit := []byte(nil)
			if code != 0 {
				exit = []byte(strconv.Itoa(code) + "\n")
			}
			checkGolden(t, c.name+".exit", exit)
		})
	}
}

// assertOneJSON fails unless out is exactly one valid JSON document.
func assertOneJSON(t *testing.T, out []byte, stderr string) {
	t.Helper()
	if !json.Valid(out) {
		t.Fatalf("stdout is not one valid JSON document:\n%s\nstderr:\n%s", out, stderr)
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	var v json.RawMessage
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	if err := dec.Decode(&v); err != io.EOF {
		t.Fatalf("stdout holds a second JSON value (%v):\n%s", err, out)
	}
}

// checkGolden compares got with testdata/golden/json/name; nil means the
// file must not exist. -update rewrites (or removes) it.
func checkGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	p := filepath.Join(goldenJSONDir, name)
	if *update {
		if got == nil {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			return
		}
		if err := os.MkdirAll(goldenJSONDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		if got == nil {
			return
		}
		t.Fatalf("golden file missing: %s (run go test ./internal/cli/ -run TestJSONGolden -update)", p)
	}
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatalf("%s exists but the command exited 0", p)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s differs\n--- got\n%s\n--- want\n%s", p, got, want)
	}
}

// normalizeJSON replaces the fixture's temp root with <TMP> and the values
// at the case's volatile pointers with "<VOLATILE>". Every other byte is
// kept as the command printed it.
func normalizeJSON(t *testing.T, f *jsonFix, out []byte) []byte {
	t.Helper()
	out = bytes.ReplaceAll(out, []byte(f.dir), []byte("<TMP>"))
	name := t.Name()
	if i := strings.Index(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	ptrs := volatile[name]
	if len(ptrs) == 0 {
		return out
	}
	var spans [][2]int
	dec := json.NewDecoder(bytes.NewReader(out))
	if err := volatileSpans(dec, "", ptrs, &spans); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if len(spans) == 0 {
		t.Fatalf("no volatile pointer of %v matched:\n%s", ptrs, out)
	}
	res := slices.Clone(out)
	for i := len(spans) - 1; i >= 0; i-- {
		s := spans[i]
		res = slices.Concat(res[:s[0]], []byte(`"<VOLATILE>"`), res[s[1]:])
	}
	return res
}

// volatileSpans walks one JSON value at path and records the byte span of
// every value whose pointer matches one of ptrs.
func volatileSpans(dec *json.Decoder, path string, ptrs []string, spans *[][2]int) error {
	if slices.ContainsFunc(ptrs, func(p string) bool { return pointerMatch(p, path) }) {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return err
		}
		end := int(dec.InputOffset())
		*spans = append(*spans, [2]int{end - len(raw), end})
		return nil
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch tok {
	case json.Delim('{'):
		for dec.More() {
			k, err := dec.Token()
			if err != nil {
				return err
			}
			key := strings.NewReplacer("~", "~0", "/", "~1").Replace(k.(string))
			if err := volatileSpans(dec, path+"/"+key, ptrs, spans); err != nil {
				return err
			}
		}
		_, err = dec.Token()
	case json.Delim('['):
		for i := 0; dec.More(); i++ {
			if err := volatileSpans(dec, path+"/"+strconv.Itoa(i), ptrs, spans); err != nil {
				return err
			}
		}
		_, err = dec.Token()
	}
	return err
}

func pointerMatch(ptr, path string) bool {
	a, b := strings.Split(ptr, "/"), strings.Split(path, "/")
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != "*" && a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestNormalizeJSONVolatile(t *testing.T) {
	f := &jsonFix{dir: "/tmp/fix"}
	volatile["normalize_probe"] = []string{"/a/*/ts", "/b"}
	t.Cleanup(func() { delete(volatile, "normalize_probe") })
	in := []byte("{\n  \"a\": [\n    {\n      \"ts\": \"2026\",\n      \"p\": \"/tmp/fix/x\"\n    },\n    {\n      \"ts\": 7\n    }\n  ],\n  \"b\": {\n    \"c\": 1\n  }\n}\n")
	want := "{\n  \"a\": [\n    {\n      \"ts\": \"<VOLATILE>\",\n      \"p\": \"<TMP>/x\"\n    },\n    {\n      \"ts\": \"<VOLATILE>\"\n    }\n  ],\n  \"b\": \"<VOLATILE>\"\n}\n"
	var got []byte
	t.Run("normalize_probe", func(t *testing.T) { got = normalizeJSON(t, f, in) })
	if string(got) != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// TestJSONGoldenCoversEveryFlag fails when a command with a --json flag has
// no golden case, or a case is not named after the command it runs.
func TestJSONGoldenCoversEveryFlag(t *testing.T) {
	root := NewRootCmd()
	covered := map[string]bool{}
	for _, c := range jsonCases() {
		cmd, _, err := root.Find(c.args)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		base := strings.ReplaceAll(strings.TrimPrefix(cmd.CommandPath(), root.Name()+" "), " ", "_")
		if c.name != base && !strings.HasPrefix(c.name, base+"_") {
			t.Errorf("case %s runs %q: name it after the command", c.name, cmd.CommandPath())
		}
		covered[cmd.CommandPath()] = true
	}
	var missing []string
	n := 0
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if _, old := c.Annotations[annNow]; old {
			return
		}
		if c.Flags().Lookup("json") != nil {
			n++
			if !covered[c.CommandPath()] {
				missing = append(missing, c.CommandPath())
			}
		}
		for _, s := range c.Commands() {
			walk(s)
		}
	}
	walk(root)
	if len(missing) > 0 {
		t.Fatalf("commands with --json but no golden case: %v", missing)
	}
	if n == 0 {
		t.Fatal("no --json flag found")
	}
}

// jsonHookSelf makes the fixture's cairn a real executable in its home, so
// the hook commands resolve (agent hooks install writes only a real path).
func jsonHookSelf(t *testing.T, f *jsonFix) {
	t.Helper()
	self := filepath.Join(f.dir, "bin", "cairn")
	writeFile(t, self, "#!/bin/sh\n")
	if err := os.Chmod(self, 0o755); err != nil {
		t.Fatal(err)
	}
	old := exePath
	t.Cleanup(func() { exePath = old })
	exePath = func() (string, error) { return self, nil }
}

// jsonTrashItem puts one transcript in the trash with a fixed entry id.
func jsonTrashItem(t *testing.T, f *jsonFix) {
	t.Helper()
	src := filepath.Join(f.dir, ".claude/projects/p/s.jsonl")
	writeFile(t, src, "{}\n")
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	if _, err := trash.Put(filepath.Join(f.dir, "state/cairn/trash"), src,
		trash.Item{ID: "2026-12-01/090000-x-1", Conv: "01J9", Tool: "claude", Title: "fix login"}, at); err != nil {
		t.Fatal(err)
	}
}
