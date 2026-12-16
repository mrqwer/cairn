package confighub_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
)

// writeManaged writes <State>/confighub/managed.json with entries of
// path, key and sha256.
func writeManaged(t *testing.T, e confighub.Env, entries ...[3]string) {
	t.Helper()
	type ent struct {
		Path   string `json:"path"`
		Key    string `json:"key,omitempty"`
		SHA256 string `json:"sha256"`
	}
	var es []ent
	for _, x := range entries {
		es = append(es, ent{x[0], x[1], x[2]})
	}
	data, err := json.Marshal(map[string]any{"version": 1, "entries": es})
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(e.XDG.State, "confighub"), "managed.json", string(data))
}

const block1 = "<!-- cairn:begin hub -->\n<!-- cairn:section base -->\nBase v1\n<!-- cairn:end hub -->\n"

func TestPlanStatesTable(t *testing.T) {
	const settingHub = "version = 1\n[setting.claude]\nmodel = \"opus\"\n"
	const ctxHub = "version = 1\n[context.base]\ntools = [\"claude\"]\n"
	type fixture struct {
		name, hub, ref, tool, want string
		files                      map[string]string
		setup                      func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub)
		action                     string
		overwrite                  bool
	}
	settings := func(fh *fakeHome) string { return fh.path(".claude/settings.json") }
	claudeMD := func(fh *fakeHome) string { return fh.path(".claude/CLAUDE.md") }
	write := func(t *testing.T, p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctxFiles := map[string]string{"context/base.md": "Base v2\n"}
	cases := []fixture{
		{name: "in-sync entry", hub: settingHub, ref: "setting.claude.model", tool: "claude", want: confighub.StateInSync, action: "none",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, settings(fh), `{"other": 1, "model": "opus"}`)
			}},
		{name: "pending new entry", hub: settingHub, ref: "setting.claude.model", tool: "claude", want: confighub.StatePending, action: "write",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, settings(fh), `{"other": 1}`)
			}},
		{name: "pending owned entry", hub: settingHub, ref: "setting.claude.model", tool: "claude", want: confighub.StatePending, action: "write",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, settings(fh), `{"model": "sonnet"}`)
				writeManaged(t, e, [3]string{settings(fh), "model", confighub.ValueHash("sonnet")})
			}},
		{name: "edited entry", hub: settingHub, ref: "setting.claude.model", tool: "claude", want: confighub.StateEdited, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, settings(fh), `{"model": "haiku"}`)
				writeManaged(t, e, [3]string{settings(fh), "model", confighub.ValueHash("sonnet")})
			}},
		{name: "edited entry with overwrite", hub: settingHub, ref: "setting.claude.model", tool: "claude", want: confighub.StateEdited, action: "write", overwrite: true,
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, settings(fh), `{"model": "haiku"}`)
				writeManaged(t, e, [3]string{settings(fh), "model", confighub.ValueHash("sonnet")})
			}},
		{name: "missing entry", hub: settingHub, ref: "setting.claude.model", tool: "claude", want: confighub.StateMissing, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, settings(fh), `{"other": 1}`)
				writeManaged(t, e, [3]string{settings(fh), "model", confighub.ValueHash("sonnet")})
			}},
		{name: "conflict entry", hub: settingHub, ref: "setting.claude.model", tool: "claude", want: confighub.StateConflict, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, settings(fh), `{"model": "sonnet"}`)
			}},
		{name: "malformed json trailing comma", hub: settingHub, ref: "setting.claude.model", tool: "claude", want: confighub.StateMalformed, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, settings(fh), `{"model": "opus",}`)
			}},
		{name: "malformed json duplicate key", hub: settingHub, ref: "setting.claude.model", tool: "claude", want: confighub.StateMalformed, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, settings(fh), `{"model": "opus", "x": {"a": 1, "a": 2}}`)
			}},
		{name: "malformed json comment", hub: settingHub, ref: "setting.claude.model", tool: "claude", want: confighub.StateMalformed, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, settings(fh), "// mine\n{\"model\": \"opus\"}")
			}},
		{name: "malformed toml", hub: "version = 1\n[setting.codex]\nmodel = \"o3\"\n", ref: "setting.codex.model", tool: "codex", want: confighub.StateMalformed, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, fh.path(".codex/config.toml"), "model = \n")
			}},
		{name: "in-sync toml", hub: "version = 1\n[setting.codex]\nmodel = \"o3\"\n", ref: "setting.codex.model", tool: "codex", want: confighub.StateInSync, action: "none",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, fh.path(".codex/config.toml"), "# mine\nmodel = \"o3\"\n[projects.\"/x\"]\ntrust_level = \"trusted\"\n")
			}},
		{name: "symlinked", hub: settingHub, ref: "setting.claude.model", tool: "claude", want: confighub.StateSymlinked, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, fh.path("dotfiles/settings.json"), `{"model": "opus"}`)
				if err := os.Symlink(fh.path("dotfiles/settings.json"), settings(fh)); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "too-large", hub: settingHub, ref: "setting.claude.model", tool: "claude", want: confighub.StateTooLarge, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, settings(fh), `{"x": "`+strings.Repeat("a", 8<<20)+`"}`)
			}},
		{name: "directory where file belongs", hub: settingHub, ref: "setting.claude.model", tool: "claude", want: confighub.StateMalformed, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				if err := os.MkdirAll(settings(fh), 0o755); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "base-missing", hub: "version = 1\n[setting.agy]\ntheme = \"dark\"\n", ref: "setting.agy.theme", tool: "agy", want: confighub.StateBaseMissing, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				if err := os.RemoveAll(fh.path(".gemini/antigravity-cli")); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "untrusted executable", hub: "version = 1\n[mcp.files]\ntools = [\"agy\"]\ncommand = \"files-mcp\"\n", ref: "mcp.files", tool: "agy", want: confighub.StateUntrusted, action: "skip"},
		{name: "proposed from repo", hub: settingHub, ref: "setting.claude.model", tool: "claude", want: confighub.StateProposed, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				h.Items[0].Layer = "repo"
			}},
		{name: "unsupported kind", hub: "version = 1\n[command.deploy]\ntools = [\"agy\"]\n", files: map[string]string{"commands/deploy.md": "x\n"},
			ref: "command.deploy", tool: "agy", want: confighub.StateUnsupported, action: "skip"},
		// A block with the desired text but no record is not cairn's (spec
		// 8.1: a marker alone never makes bytes ours): released.
		{name: "in-sync block", hub: ctxHub, files: ctxFiles, ref: "context.base", tool: "claude", want: confighub.StateReleased, action: "none",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, claudeMD(fh), "Mine.\r\n\r\n<!-- cairn:begin hub -->\r\n<!-- cairn:section base -->\r\nBase v2\r\n<!-- cairn:end hub -->\r\n")
			}},
		{name: "pending block append", hub: ctxHub, files: ctxFiles, ref: "context.base", tool: "claude", want: confighub.StatePending, action: "write",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, claudeMD(fh), "Mine.\n")
			}},
		{name: "pending owned block", hub: ctxHub, files: ctxFiles, ref: "context.base", tool: "claude", want: confighub.StatePending, action: "write",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, claudeMD(fh), "Mine.\n\n"+block1)
				writeManaged(t, e, [3]string{claudeMD(fh), "", confighub.ContentHash([]byte(block1))})
			}},
		{name: "edited block", hub: ctxHub, files: ctxFiles, ref: "context.base", tool: "claude", want: confighub.StateEdited, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, claudeMD(fh), strings.Replace(block1, "v1", "v1 by hand", 1))
				writeManaged(t, e, [3]string{claudeMD(fh), "", confighub.ContentHash([]byte(block1))})
			}},
		{name: "missing block", hub: ctxHub, files: ctxFiles, ref: "context.base", tool: "claude", want: confighub.StateMissing, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, claudeMD(fh), "Mine, markers deleted.\n")
				writeManaged(t, e, [3]string{claudeMD(fh), "", confighub.ContentHash([]byte(block1))})
			}},
		{name: "marker without inventory is conflict", hub: ctxHub, files: ctxFiles, ref: "context.base", tool: "claude", want: confighub.StateConflict, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, claudeMD(fh), block1)
			}},
		{name: "two begin markers", hub: ctxHub, files: ctxFiles, ref: "context.base", tool: "claude", want: confighub.StateMalformed, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, claudeMD(fh), "<!-- cairn:begin hub -->\n"+block1)
			}},
		{name: "marker in code fence", hub: ctxHub, files: ctxFiles, ref: "context.base", tool: "claude", want: confighub.StateMalformed, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, claudeMD(fh), "```\n<!-- cairn:begin hub -->\n```\n")
			}},
		{name: "end without begin", hub: ctxHub, files: ctxFiles, ref: "context.base", tool: "claude", want: confighub.StateMalformed, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, claudeMD(fh), "x\n<!-- cairn:end hub -->\n")
			}},
		{name: "non-utf8 markdown", hub: ctxHub, files: ctxFiles, ref: "context.base", tool: "claude", want: confighub.StateMalformed, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, claudeMD(fh), "caf\xe9\n")
			}},
		{name: "conflict created file", hub: "version = 1\n[skill.lint]\ntools = [\"claude\"]\n",
			files: map[string]string{"skills/lint/SKILL.md": "---\nname: lint\ndescription: d\n---\nx\n"},
			ref:   "skill.lint", tool: "claude", want: confighub.StateConflict, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, fh.path(".claude/skills/lint/SKILL.md"), "mine\n")
			}},
		{name: "in-sync skill dir", hub: "version = 1\n[skill.lint]\ntools = [\"claude\"]\n",
			files: map[string]string{"skills/lint/SKILL.md": "---\nname: lint\ndescription: d\n---\nx\n"},
			ref:   "skill.lint", tool: "claude", want: confighub.StateInSync, action: "none",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, fh.path(".claude/skills/lint/SKILL.md"), "---\nname: lint\ndescription: d\n---\n<!-- managed by cairn: edit the hub, then cairn config apply -->\nx\n")
			}},
		{name: "symlink inside skill dir", hub: "version = 1\n[skill.lint]\ntools = [\"claude\"]\n",
			files: map[string]string{"skills/lint/SKILL.md": "---\nname: lint\ndescription: d\n---\nx\n"},
			ref:   "skill.lint", tool: "claude", want: confighub.StateSymlinked, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, fh.path("elsewhere"), "x")
				if err := os.MkdirAll(fh.path(".claude/skills/lint"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(fh.path("elsewhere"), fh.path(".claude/skills/lint/SKILL.md")); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "owned file edited", hub: "version = 1\n[snippet.nvim.keys]\nfile = \"snippets/keys.lua\"\n", files: map[string]string{"snippets/keys.lua": "print(1)\n"},
			ref: "snippet.nvim.keys", tool: "nvim", want: confighub.StateEdited, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				p := filepath.Join(e.XDG.Config, "nvim", "hub.lua")
				write(t, p, "print(2)\n")
				writeManaged(t, e, [3]string{p, "", confighub.ContentHash([]byte("print(0)\n"))})
			}},
		// Present but not approved: untrusted, never silently in sync.
		{name: "executable hook element present", hub: "version = 1\n[hook.claude.done]\nevent = \"Stop\"\ncommand = [\"true\"]\n",
			ref: "hook.claude.done", tool: "claude", want: confighub.StateUntrusted, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, settings(fh), `{"hooks": {"Stop": [{"matcher": "x", "hooks": []}, {"hooks": [{"type": "command", "command": "true"}], "matcher": ""}]}}`)
			}},
		{name: "http reference without native expansion", hub: "version = 1\n[mcp.web]\ntools = [\"codex\"]\nurl = \"https://mcp.example.com/x\"\nheaders = { Authorization = { env = \"WEB_TOKEN\", prefix = \"Bearer \" } }\n",
			ref: "mcp.web", tool: "codex", want: confighub.StateUnsupported, action: "skip"},
		{name: "references conflict", hub: "version = 1\n[mcp.svc]\ntools = [\"agy\"]\ncommand = \"svc-mcp\"\nenv = { API_TOKEN = { env = \"SVC_TOKEN\" } }\n",
			ref: "mcp.svc", tool: "agy", want: confighub.StateConflict, action: "skip",
			setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
				write(t, fh.path(".gemini/config/mcp_config.json"), `{"mcpServers": {"svc": {"command": "other"}}}`)
			}},
	}
	if os.Geteuid() != 0 {
		cases = append(cases,
			fixture{name: "read-only file", hub: settingHub, ref: "setting.claude.model", tool: "claude", want: confighub.StateReadOnly, action: "skip",
				setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
					write(t, settings(fh), `{"model": "sonnet"}`)
					writeManaged(t, e, [3]string{settings(fh), "model", confighub.ValueHash("sonnet")})
					if err := os.Chmod(settings(fh), 0o444); err != nil {
						t.Fatal(err)
					}
				}},
			fixture{name: "read-only but in sync", hub: settingHub, ref: "setting.claude.model", tool: "claude", want: confighub.StateInSync, action: "none",
				setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
					write(t, settings(fh), `{"model": "opus"}`)
					if err := os.Chmod(settings(fh), 0o444); err != nil {
						t.Fatal(err)
					}
				}},
			fixture{name: "unreadable file degrades", hub: settingHub, ref: "setting.claude.model", tool: "claude", want: confighub.StateMalformed, action: "skip",
				setup: func(t *testing.T, e confighub.Env, fh *fakeHome, h *confighub.Hub) {
					write(t, settings(fh), `{"model": "opus"}`)
					if err := os.Chmod(settings(fh), 0o000); err != nil {
						t.Fatal(err)
					}
				}},
		)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e, fh := newFakeHome(t)
			if err := os.MkdirAll(filepath.Join(e.XDG.Config, "nvim"), 0o755); err != nil {
				t.Fatal(err)
			}
			h := loadHubT(t, e, c.hub, c.files)
			if c.setup != nil {
				c.setup(t, e, fh, &h)
			}
			f := confighub.Filter{}
			s0 := oneStep(t, buildPlan(t, h, f), c.ref, c.tool)
			if c.overwrite {
				f.Overwrite = []string{s0.Rendering.Path}
			}
			p := buildPlan(t, h, f)
			s := oneStep(t, p, c.ref, c.tool)
			if s.Rendering.State != c.want {
				t.Fatalf("state %q, want %q\n%s", s.Rendering.State, c.want, dumpSteps(p))
			}
			if s.Action != c.action {
				t.Fatalf("action %q, want %q", s.Action, c.action)
			}
			fix := s.Rendering.Fix
			// A symlinked target's fix names the root to follow (spec 14).
			followFix := strings.HasPrefix(fix, "add ") && strings.HasSuffix(fix, " to confighub.follow_roots")
			if fix != "" && !strings.HasPrefix(fix, "cairn config ") && !strings.HasPrefix(fix, "cairn undo ") && !followFix {
				t.Fatalf("fix is not a command: %q", fix)
			}
			needsFix := []string{confighub.StateEdited, confighub.StateMissing, confighub.StateConflict, confighub.StateUntrusted,
				confighub.StateProposed, confighub.StateSymlinked, confighub.StateReadOnly, confighub.StateTooLarge, confighub.StateMalformed}
			if slices.Contains(needsFix, c.want) && fix == "" {
				t.Fatalf("state %s without fix", c.want)
			}
			if c.want == confighub.StateEdited && fix != "cairn config apply --overwrite "+s.Rendering.Path {
				t.Fatalf("edited fix %q", fix)
			}
		})
	}
}

func TestUnsupportedNeverApproximated(t *testing.T) {
	e, _ := newFakeHome(t)
	h := loadHubT(t, e, `version = 1
[command.deploy]
tools = ["agy", "claude"]
[agent.helper]
tools = ["codex"]
[hook.codex.notify]
event = "Stop"
command = ["notify-send", "x"]
`, map[string]string{"commands/deploy.md": "Deploy.\n", "agents/helper.md": "Help.\n"})
	p := buildPlan(t, h, confighub.Filter{})
	for _, c := range []struct{ ref, tool string }{
		{"command.deploy", "agy"}, {"command.deploy", "claude"}, {"agent.helper", "codex"}, {"hook.codex.notify", "codex"},
	} {
		s := oneStep(t, p, c.ref, c.tool)
		if s.Rendering.State != confighub.StateUnsupported || s.Action != "skip" || s.Desired.Exists {
			t.Fatalf("%s@%s: %+v exists=%v", c.ref, c.tool, s.Rendering, s.Desired.Exists)
		}
	}
	// No other tool's target stands in for the missing one.
	if len(p.Steps) != 4 {
		t.Fatalf("steps:\n%s", dumpSteps(p))
	}
	// A disabled target is listed with the note, never silently dropped.
	var notes []string
	for _, sk := range p.Skipped {
		if sk.Reason == confighub.DisabledNote {
			notes = append(notes, sk.Path)
		}
	}
	claudeCmd := oneStep(t, p, "command.deploy", "claude")
	if claudeCmd.Rendering.Path == "" || !slices.Contains(notes, claudeCmd.Rendering.Path) {
		t.Fatalf("disabled claude command target not listed: %+v %v", claudeCmd.Rendering, notes)
	}
	if claudeCmd.Rendering.Fix != "cairn config doctor" {
		t.Fatalf("fix %q", claudeCmd.Rendering.Fix)
	}
	for _, sk := range p.Skipped {
		if sk.Fix != "" && !strings.HasPrefix(sk.Fix, "cairn config ") {
			t.Fatalf("skipped fix %q", sk.Fix)
		}
	}
}

type failRunner struct{ t *testing.T }

func (f failRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.t.Errorf("plan started a process: %s %v", name, args)
	return nil, fmt.Errorf("no processes")
}

// treeSnapshot lists every path below root with its size, mode and mtime.
func treeSnapshot(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out = append(out, fmt.Sprintf("%s %d %v %d", p, info.Size(), info.Mode(), info.ModTime().UnixNano()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPlanStartsNoProcess(t *testing.T) {
	e, fh := newFakeHome(t)
	// Fake binaries that leave a mark when run.
	for _, b := range []string{"claude", "codex", "agy", "tmux", "nvim"} {
		put(t, fh.Bin, b, "#!/bin/sh\ntouch "+filepath.Join(fh.Root, "ran-"+b)+"\n")
		if err := os.Chmod(filepath.Join(fh.Bin, b), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var looked atomic.Int32
	look := e.LookPath
	e.LookPath = func(name string) (string, error) { looked.Add(1); return look(name) }
	e.Runner = failRunner{t}
	if err := os.MkdirAll(filepath.Join(e.XDG.Config, "nvim"), 0o755); err != nil {
		t.Fatal(err)
	}
	h := loadHubT(t, e, goldenHub, goldenFiles)
	h.Env.Runner, h.Env.LookPath = e.Runner, e.LookPath
	put(t, fh.Home, ".claude/settings.json", `{"model": "x"}`)
	put(t, fh.Home, ".claude/CLAUDE.md", "mine\n")
	writeManaged(t, e, [3]string{fh.path(".claude/settings.json"), "model", confighub.ValueHash("y")})

	before := treeSnapshot(t, fh.Root)
	p := buildPlan(t, h, confighub.Filter{})
	_ = p.Report(true)
	after := treeSnapshot(t, fh.Root)
	if !slices.Equal(before, after) {
		t.Fatalf("plan changed the file tree")
	}
	for _, b := range []string{"claude", "codex", "agy", "tmux", "nvim"} {
		if _, err := os.Stat(filepath.Join(fh.Root, "ran-"+b)); err == nil {
			t.Fatalf("%s was run", b)
		}
	}
	t.Logf("LookPath calls: %d", looked.Load())
}

func TestReportJSONShape(t *testing.T) {
	e, _ := newFakeHome(t)
	h := loadHubT(t, e, "version = 1\n[setting.codex]\nmodel = \"o3\"\n[command.deploy]\ntools = [\"claude\"]\n",
		map[string]string{"commands/deploy.md": "x\n"})
	p := buildPlan(t, h, confighub.Filter{})
	data, err := json.Marshal(p.Report(true))
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		t.Fatal(err)
	}
	keysOf := func(raw json.RawMessage) string {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		var ks []string
		for k := range m {
			ks = append(ks, k)
		}
		sort.Strings(ks)
		return strings.Join(ks, ",")
	}
	if got := keysOf(data); got != "items,skipped" {
		t.Fatalf("top keys %s", got)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(top["items"], &items); err != nil || len(items) != 2 {
		t.Fatalf("items %s %v", top["items"], err)
	}
	for _, it := range items {
		if got := keysOf(it); got != "id,kind,layer,renderings,source" {
			t.Fatalf("item keys %s", got)
		}
		var m map[string]json.RawMessage
		_ = json.Unmarshal(it, &m)
		var rs []json.RawMessage
		if err := json.Unmarshal(m["renderings"], &rs); err != nil || len(rs) != 1 {
			t.Fatalf("renderings %s", m["renderings"])
		}
		if got := keysOf(rs[0]); got != "diff,executable,fix,key,ownership,path,scope,state,tool,tracked_by_git,trusted" {
			t.Fatalf("rendering keys %s", got)
		}
	}
	var sk []json.RawMessage
	if err := json.Unmarshal(top["skipped"], &sk); err != nil || len(sk) == 0 {
		t.Fatalf("skipped %s", top["skipped"])
	}
	if got := keysOf(sk[0]); got != "fix,path,reason" {
		t.Fatalf("skipped keys %s", got)
	}
	var r confighub.Report
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatal(err)
	}
	if r.Items[1].ID != "setting.codex.model" || r.Items[1].Kind != "setting" || r.Items[1].Layer != "user" || r.Items[1].Source != "hub.toml:3" {
		t.Fatalf("%+v", r.Items[1])
	}
	rd := r.Items[1].Renderings[0]
	if rd.Tool != "codex" || rd.Scope != "user" || rd.Key != "model" || rd.Ownership != "entry" || rd.State != "pending" ||
		rd.Executable || !rd.Trusted || !strings.Contains(rd.Diff, `+ "o3"`) {
		t.Fatalf("%+v", rd)
	}
	// Empty report: arrays, not null.
	empty, _ := json.Marshal(confighub.Plan{}.Report(false))
	if string(empty) != `{"items":[],"skipped":[]}` {
		t.Fatalf("empty %s", empty)
	}
}

func TestReportRedactsAndStripsControls(t *testing.T) {
	e, fh := newFakeHome(t)
	token := "gh" + "p_" + strings.Repeat("Ab1", 12)
	h := loadHubT(t, e, "version = 1\n[context.base]\ntools = [\"claude\"]\n",
		map[string]string{"context/base.md": "red \x1b[31malert\x1b[0m\x07 here\n\ttabbed token=" + token + "\nnext \x1b]52;c;ZXZpbA==\x07line\n"})
	put(t, fh.Home, ".claude/CLAUDE.md", "mine \x1b[2J\n")
	p := buildPlan(t, h, confighub.Filter{})
	r := p.Report(true)
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	diff := r.Items[0].Renderings[0].Diff
	for _, bad := range []string{"\x1b", "\x07", token, "ZXZpbA"} {
		if strings.Contains(diff, bad) || strings.Contains(string(data), bad) {
			t.Fatalf("report holds %q:\n%s", bad, diff)
		}
	}
	if !strings.Contains(diff, "[redacted]") || !strings.Contains(diff, "\n") || !strings.Contains(diff, "\t") ||
		!strings.Contains(diff, "red alert here") {
		t.Fatalf("diff:\n%s", diff)
	}
	if r.Items[0].Renderings[0].State != confighub.StatePending {
		t.Fatalf("state %+v", r.Items[0].Renderings[0])
	}
	// Without diff the field is empty.
	if d := p.Report(false).Items[0].Renderings[0].Diff; d != "" {
		t.Fatalf("diff without withDiff: %q", d)
	}
}

func TestPlanNeverRendersSecretValues(t *testing.T) {
	e, fh := newFakeHome(t)
	token := "gh" + "p_" + strings.Repeat("Zx9", 12)
	other := "sk-" + "ant-" + strings.Repeat("Qw7", 12)
	fh.setenv("SVC_TOKEN", token)
	fh.setenv("SVC_KEY", other)
	t.Setenv("SVC_TOKEN", token)
	t.Setenv("SVC_KEY", other)
	h := loadHubT(t, e, `version = 1
[mcp.svc]
tools = ["claude", "codex", "agy"]
command = "svc-mcp"
env = { API_TOKEN = { env = "SVC_TOKEN" } }
[mcp.web]
tools = ["claude", "codex", "agy"]
url = "https://mcp.example.com/mcp"
headers = { Authorization = { env = "SVC_KEY", prefix = "Bearer " } }
`, nil)
	put(t, fh.Home, ".codex/config.toml", "[mcp_servers.svc]\ncommand = \"svc-mcp\"\n")
	p := buildPlan(t, h, confighub.Filter{})
	for _, withDiff := range []bool{false, true} {
		data, err := json.Marshal(p.Report(withDiff))
		if err != nil {
			t.Fatal(err)
		}
		dump := string(data) + fmt.Sprintf("%#v", p.Steps)
		for _, s := range p.Steps {
			dump += string(s.Desired.Bytes) + string(confighub.RenderTrustValue(s.Item, s.Desired.Resolved, s.Desired))
			if s.Desired.Value != nil {
				c, _ := confighub.CanonicalJSON(s.Desired.Value)
				dump += string(c)
			}
		}
		for _, secret := range []string{token, other, "Zx9Zx9", "Qw7Qw7"} {
			if strings.Contains(dump, secret) {
				t.Fatalf("secret value reached the plan (withDiff=%v)", withDiff)
			}
		}
	}
	// Codex expands no reference here (env_refs = "wrapper", unverified):
	// an http server's header reference cannot be carried there.
	s := oneStep(t, p, "mcp.web", "codex")
	if s.Rendering.State != confighub.StateUnsupported || s.Action != confighub.ActionSkip {
		t.Fatalf("state %s action %s", s.Rendering.State, s.Action)
	}
	// A stdio server with a reference is rendered as the exec wrapper.
	v, ok := oneStep(t, p, "mcp.svc", "agy").Desired.Value.(map[string]any)
	if args, _ := v["args"].([]any); !ok || len(args) < 4 || args[0] != "config" || args[1] != "exec" || args[2] != "--tool" || args[3] != "agy" || args[4] != "mcp.svc" {
		t.Fatalf("agy svc: %#v", v)
	}
	// The trust value carries env names and the variable name, never values.
	tv := string(confighub.RenderTrustValue(oneStep(t, p, "mcp.svc", "agy").Item, oneStep(t, p, "mcp.svc", "agy").Desired.Resolved, oneStep(t, p, "mcp.svc", "agy").Desired))
	if !strings.Contains(tv, "API_TOKEN") || !strings.Contains(tv, `"argv":["svc-mcp"]`) {
		t.Fatalf("trust value %s", tv)
	}
	// Codex has the user's own server already: conflict, not pending.
	if st := oneStep(t, p, "mcp.svc", "codex").Rendering.State; st != confighub.StateConflict {
		t.Fatalf("codex svc %s", st)
	}
}

func TestRenderTrustValueCoversFields(t *testing.T) {
	r := confighub.Resolved{Abs: "/x/settings.json", Key: "hooks.Stop[a]"}
	base := confighub.Item{Ref: confighub.Ref{Kind: "hook", Tool: "claude", ID: "a"}, Event: "Stop", Matcher: "m", Argv: []string{"a", "b"}}
	ref := string(confighub.RenderTrustValue(base, r, confighub.Desired{}))
	mut := []func(*confighub.Item, *confighub.Resolved){
		func(it *confighub.Item, _ *confighub.Resolved) { it.Argv = []string{"a", "c"} },
		func(it *confighub.Item, _ *confighub.Resolved) { it.Event = "Notification" },
		func(it *confighub.Item, _ *confighub.Resolved) { it.Matcher = "n" },
		func(it *confighub.Item, _ *confighub.Resolved) {
			it.Env = map[string]confighub.Value{"X": {Env: "X"}}
		},
		func(it *confighub.Item, _ *confighub.Resolved) { it.URL = "https://h" },
		func(it *confighub.Item, _ *confighub.Resolved) { it.PluginSource = "s" },
		func(it *confighub.Item, _ *confighub.Resolved) { it.Marketplace = "m" },
		func(_ *confighub.Item, r *confighub.Resolved) { r.Abs = "/y/settings.json" },
	}
	for i, m := range mut {
		it, rr := base, r
		m(&it, &rr)
		if got := string(confighub.RenderTrustValue(it, rr, confighub.Desired{})); got == ref {
			t.Fatalf("mutation %d does not change the trust value %s", i, got)
		}
	}
	// Env values never enter the trust value.
	a, b := base, base
	a.Env = map[string]confighub.Value{"X": {Env: "ONE"}}
	b.Env = map[string]confighub.Value{"X": {Env: "ONE", Prefix: "Bearer "}}
	ta, tb := string(confighub.RenderTrustValue(a, r, confighub.Desired{})), string(confighub.RenderTrustValue(b, r, confighub.Desired{}))
	if !strings.Contains(ta, `"X"`) || !strings.Contains(ta, `"ONE"`) {
		t.Fatalf("env name or variable name missing: %s", ta)
	}
	if ta == tb {
		t.Fatal("a changed prefix must change the trust value")
	}
	// A literal enters only as a hash: the value itself never appears.
	c := base
	c.Env = map[string]confighub.Value{"MODE": {Literal: "literal-value-xyz"}}
	if tc := string(confighub.RenderTrustValue(c, r, confighub.Desired{})); strings.Contains(tc, "literal-value-xyz") || !strings.Contains(tc, `"MODE"`) {
		t.Fatalf("literal in trust value: %s", tc)
	}
}

func TestContextMaxBytesWarns(t *testing.T) {
	e, _ := newFakeHome(t)
	enableTargets(t, e, "codex", "context/user")
	h := loadHubT(t, e, "version = 1\n[context.big]\ntools = [\"codex\", \"claude\"]\n",
		map[string]string{"context/big.md": strings.Repeat("x", 40000) + "\n"})
	p := buildPlan(t, h, confighub.Filter{})
	n := 0
	for _, pr := range p.Problems {
		if pr.Warn && strings.Contains(pr.Msg, "32768") {
			n++
		}
		if !pr.Warn {
			t.Fatalf("error problem %s", pr)
		}
	}
	if n != 1 {
		t.Fatalf("want one warning for codex only:\n%s", dumpSteps(p))
	}
	if st := oneStep(t, p, "context.big", "codex").Rendering.State; st != confighub.StatePending {
		t.Fatalf("state %s", st)
	}
}

func TestClaudeRulePathsFrontmatter(t *testing.T) {
	e, _ := newFakeHome(t)
	enableTargets(t, e, "claude", "rule/user")
	h := loadHubT(t, e, "version = 1\n[rule.go-style]\ntools = [\"claude\"]\npaths = [\"**/*.go\"]\n",
		map[string]string{"rules/go-style.md": "Run gofmt.\n"})
	s := oneStep(t, buildPlan(t, h, confighub.Filter{}), "rule.go-style", "claude")
	want := "---\npaths:\n  - \"**/*.go\"\n---\n<!-- managed by cairn: edit the hub, then cairn config apply -->\nRun gofmt.\n"
	if string(s.Desired.Bytes) != want {
		t.Fatalf("%q", s.Desired.Bytes)
	}
}

func TestPlanDeterministicAndFiltered(t *testing.T) {
	e, fh := newFakeHome(t)
	if err := os.MkdirAll(filepath.Join(e.XDG.Config, "nvim"), 0o755); err != nil {
		t.Fatal(err)
	}
	h := loadHubT(t, e, goldenHub, goldenFiles)
	addProject(t, &h, fh)
	projectCopies(&h, "context")
	a, _ := json.Marshal(buildPlan(t, h, confighub.Filter{}).Report(true))
	// Reverse the item order: the plan must not depend on it.
	slices.Reverse(h.Items)
	b, _ := json.Marshal(buildPlan(t, h, confighub.Filter{}).Report(true))
	if string(a) != string(b) {
		t.Fatalf("plan depends on item order")
	}
	p := buildPlan(t, h, confighub.Filter{Tools: []string{"codex"}, Items: []confighub.Ref{{Kind: "mcp", ID: "files"}}})
	if len(p.Steps) != 1 || p.Steps[0].Rendering.Tool != "codex" || p.Steps[0].Item.Ref.String() != "mcp.files" {
		t.Fatalf("filtered:\n%s", dumpSteps(p))
	}
	p = buildPlan(t, h, confighub.Filter{Project: "other"})
	for _, s := range p.Steps {
		if s.Rendering.Scope == "project" {
			t.Fatalf("project p1 step with filter for another project: %+v", s.Rendering)
		}
	}
}
