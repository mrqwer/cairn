package confighub_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
)

func writeFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func claudeHookElem(cmd string) map[string]any {
	return map[string]any{"matcher": "", "hooks": []any{map[string]any{"type": "command", "command": cmd}}}
}

// A hand-edited cairn hook element is edited (not missing), located in
// place, and an overwrite replaces it instead of appending a second one.
func TestHookElementEditedLocatedInPlace(t *testing.T) {
	e, fh := newFakeHome(t)
	h := loadHubT(t, e, "version = 1\n[hook.claude.done]\nevent = \"Stop\"\ncommand = [\"true\"]\n", nil)
	settings := fh.path(".claude/settings.json")
	user := map[string]any{"matcher": "Bash", "hooks": []any{map[string]any{"type": "command", "command": "mine"}}}
	doc := map[string]any{"hooks": map[string]any{"Stop": []any{user, claudeHookElem("true --edited-by-hand")}}}
	data, _ := json.Marshal(doc)
	writeFile(t, settings, string(data))
	// The record of cairn's write: the user's element was already there.
	sep, _ := json.Marshal(map[string]any{"m": "", "o": []string{confighub.ValueHash(user)}})
	rec, _ := json.Marshal(map[string]any{"version": 1, "entries": []map[string]string{{
		"path": settings, "key": "hooks.Stop[done]", "sha256": confighub.ValueHash(claudeHookElem("old")), "sep": "entry1:" + string(sep)}}})
	put(t, filepath.Join(e.XDG.State, "confighub"), "managed.json", string(rec))

	s := oneStep(t, buildPlan(t, h, confighub.Filter{Overwrite: []string{settings}}), "hook.claude.done", "claude")
	if s.Rendering.State != confighub.StateEdited {
		t.Fatalf("state %s, want edited", s.Rendering.State)
	}
	if s.ElementIndex != 1 {
		t.Fatalf("element index %d, want 1", s.ElementIndex)
	}
	// A hook is executable: even with --overwrite nothing is written before
	// approval.
	if s.Action != confighub.ActionSkip || s.Rendering.Fix != "cairn config trust hook.claude.done" {
		t.Fatalf("untrusted overwrite: action %s fix %q", s.Action, s.Rendering.Fix)
	}
	arr := doc["hooks"].(map[string]any)["Stop"].([]any)
	out := confighub.SpliceElement(arr, s)
	if len(out) != 2 || confighub.ValueHash(out[0]) != confighub.ValueHash(user) || confighub.ValueHash(out[1]) != confighub.ValueHash(s.Desired.Value) {
		t.Fatalf("overwrite must replace in place: %v", out)
	}
	n := 0
	for _, el := range out {
		if confighub.ValueHash(el) == confighub.ValueHash(s.Desired.Value) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d cairn elements after overwrite", n)
	}

	// Owned and no candidate left: missing, and a recreate appends.
	doc2 := map[string]any{"hooks": map[string]any{"Stop": []any{user}}}
	data, _ = json.Marshal(doc2)
	writeFile(t, settings, string(data))
	s = oneStep(t, buildPlan(t, h, confighub.Filter{}), "hook.claude.done", "claude")
	if s.ElementIndex != -1 || len(confighub.SpliceElement([]any{user}, s)) != 2 {
		t.Fatalf("missing: index %d", s.ElementIndex)
	}
}

// A corrupt managed.json fails closed: typed error, problem, nothing to write.
func TestCorruptInventoryFailsClosed(t *testing.T) {
	e, fh := newFakeHome(t)
	h := loadHubT(t, e, "version = 1\n[context.base]\ntools = [\"claude\"]\n", map[string]string{"context/base.md": "Base\n"})
	writeFile(t, fh.path(".claude/CLAUDE.md"), "Mine; I deleted cairn's block.\n")
	put(t, filepath.Join(e.XDG.State, "confighub"), "managed.json", "{not json\x1b[31m")
	p, err := confighub.BuildPlan(context.Background(), h, confighub.Filter{})
	if !errors.Is(err, confighub.ErrInventoryCorrupt) {
		t.Fatalf("err %v, want ErrInventoryCorrupt", err)
	}
	if strings.ContainsRune(err.Error(), 0x1b) || !strings.Contains(err.Error(), "managed.json") {
		t.Fatalf("error text %q", err.Error())
	}
	s := oneStep(t, p, "context.base", "claude")
	if s.Action != confighub.ActionSkip || (s.Rendering.State == confighub.StatePending && s.Action == confighub.ActionWrite) {
		t.Fatalf("deleted block would come back: %+v %s", s.Rendering, s.Action)
	}
	for _, st := range p.Steps {
		if st.Action == confighub.ActionWrite || st.Action == confighub.ActionNative {
			t.Fatalf("write planned from an untrusted inventory: %+v", st.Rendering)
		}
	}
	found := false
	for _, pr := range p.Problems {
		if !pr.Warn && strings.Contains(pr.String(), "managed.json") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no error problem:\n%s", dumpSteps(p))
	}
}

func TestMCPUnlistedKeysUnsupported(t *testing.T) {
	e, _ := newFakeHome(t)
	h := loadHubT(t, e, `version = 1
[mcp.files]
tools = ["codex", "agy"]
command = "files-mcp"
env = { LOG_LEVEL = "warn" }
[mcp.web]
tools = ["codex", "agy"]
url = "https://mcp.example.com/mcp"
headers = { X-Team = "core" }
`, nil)
	p := buildPlan(t, h, confighub.Filter{})
	for _, c := range []struct{ ref, tool, want string }{
		{"mcp.files", "codex", confighub.StateUnsupported},
		{"mcp.web", "codex", confighub.StateUnsupported},
		{"mcp.web", "agy", confighub.StateUnsupported},
		{"mcp.files", "agy", confighub.StateUntrusted},
	} {
		s := oneStep(t, p, c.ref, c.tool)
		if s.Rendering.State != c.want {
			t.Fatalf("%s@%s: %s want %s", c.ref, c.tool, s.Rendering.State, c.want)
		}
		if c.want == confighub.StateUnsupported {
			if s.Desired.Exists || s.Action != confighub.ActionSkip {
				t.Fatalf("%s@%s rendered anyway", c.ref, c.tool)
			}
			ok := false
			for _, sk := range p.Skipped {
				if strings.HasPrefix(sk.Path, s.Rendering.Path) && strings.Contains(sk.Reason, "spec") {
					ok = true
				}
			}
			if !ok {
				t.Fatalf("%s@%s: no explaining skip:\n%s", c.ref, c.tool, dumpSteps(p))
			}
		}
	}
	if strings.Contains(dumpSteps(p), "core") || strings.Contains(dumpSteps(p), "warn") {
		t.Fatal("literal value in skip reasons")
	}
}

func TestDirHashByteExact(t *testing.T) {
	crlf := map[string][]byte{"blob.bin": []byte("\x00\x01\r\n\x02")}
	lf := map[string][]byte{"blob.bin": []byte("\x00\x01\n\x02")}
	if confighub.DirHash(crlf) == confighub.DirHash(lf) {
		t.Fatal("DirHash normalised CRLF in a binary file")
	}
	e, fh := newFakeHome(t)
	h := loadHubT(t, e, "version = 1\n[skill.lint]\ntools = [\"claude\"]\n", map[string]string{
		"skills/lint/SKILL.md": "---\nname: lint\ndescription: d\n---\nx\n",
		"skills/lint/blob.bin": "\x00\x01\r\n\x02",
	})
	writeFile(t, fh.path(".claude/skills/lint/SKILL.md"), "---\nname: lint\ndescription: d\n---\n<!-- managed by cairn: edit the hub, then cairn config apply -->\nx\n")
	writeFile(t, fh.path(".claude/skills/lint/blob.bin"), "\x00\x01\n\x02")
	s := oneStep(t, buildPlan(t, h, confighub.Filter{}), "skill.lint", "claude")
	if s.Rendering.State == confighub.StateInSync {
		t.Fatal("binary differing by CRLF counted as in sync")
	}
}

func TestBlockEndMarkerWithoutNewlineInSync(t *testing.T) {
	e, fh := newFakeHome(t)
	h := loadHubT(t, e, "version = 1\n[context.base]\ntools = [\"claude\"]\n", map[string]string{"context/base.md": "Base v1\n"})
	md := fh.path(".claude/CLAUDE.md")
	writeFile(t, md, "Mine.\n\n"+strings.TrimSuffix(block1, "\n"))
	writeManaged(t, e, [3]string{md, "", confighub.ContentHash([]byte(block1))})
	if st := oneStep(t, buildPlan(t, h, confighub.Filter{}), "context.base", "claude").Rendering.State; st != confighub.StateInSync {
		t.Fatalf("state %s", st)
	}
}

func TestReadOnlyDoesNotHideConflict(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permissions")
	}
	e, fh := newFakeHome(t)
	h := loadHubT(t, e, "version = 1\n[setting.claude]\nmodel = \"opus\"\n", nil)
	settings := fh.path(".claude/settings.json")
	writeFile(t, settings, `{"model": "sonnet"}`)
	if err := os.Chmod(settings, 0o444); err != nil {
		t.Fatal(err)
	}
	p := buildPlan(t, h, confighub.Filter{})
	if st := oneStep(t, p, "setting.claude.model", "claude").Rendering.State; st != confighub.StateConflict {
		t.Fatalf("state %s, want conflict", st)
	}
	if !slices.ContainsFunc(p.Skipped, func(s confighub.Skipped) bool {
		return s.Path == settings && strings.HasPrefix(s.Reason, "read-only")
	}) {
		t.Fatalf("read-only not reported:\n%s", dumpSteps(p))
	}
}

func TestIndentedMarkerIsText(t *testing.T) {
	e, fh := newFakeHome(t)
	h := loadHubT(t, e, "version = 1\n[context.base]\ntools = [\"claude\"]\n", map[string]string{"context/base.md": "Base\n"})
	writeFile(t, fh.path(".claude/CLAUDE.md"), "Example:\n\n    <!-- cairn:begin hub -->\n\tx\n")
	if st := oneStep(t, buildPlan(t, h, confighub.Filter{}), "context.base", "claude").Rendering.State; st != confighub.StatePending {
		t.Fatalf("state %s, want pending", st)
	}
}

func TestRulePathWarnings(t *testing.T) {
	e, _ := newFakeHome(t)
	enableTargets(t, e, "claude", "rule/user")
	enableTargets(t, e, "codex", "context/user")
	h := loadHubT(t, e, `version = 1
[rule.own-fm]
tools = ["claude"]
paths = ["**/*.go"]
[rule.wide]
tools = ["agy", "codex"]
paths = ["**/*.go"]
[rule.plain]
tools = ["agy", "claude", "codex"]
`, map[string]string{
		"rules/own-fm.md": "---\ndescription: x\n---\nBody\n",
		"rules/wide.md":   "Body\n",
		"rules/plain.md":  "Body\n",
	})
	p := buildPlan(t, h, confighub.Filter{})
	var warns []string
	for _, pr := range p.Problems {
		if !pr.Warn {
			t.Fatalf("error problem %s", pr)
		}
		if strings.HasPrefix(pr.Msg, "descriptor override: ") {
			continue // the overrides enabling rules, tested elsewhere
		}
		warns = append(warns, pr.Msg)
	}
	all := strings.Join(warns, "\n")
	for _, want := range []string{"rule.own-fm", "rule.wide@agy", "rule.wide@codex"} {
		if !strings.Contains(all, want) {
			t.Fatalf("no warning for %s:\n%s", want, all)
		}
	}
	if strings.Contains(all, "rule.plain") || len(warns) != 3 {
		t.Fatalf("warnings:\n%s", all)
	}
	// Sorted, and independent of item order.
	if !slices.IsSortedFunc(p.Problems, func(a, b confighub.Problem) int { return strings.Compare(a.String(), b.String()) }) {
		t.Fatalf("problems not sorted:\n%s", all)
	}
	slices.Reverse(h.Items)
	if problems(buildPlan(t, h, confighub.Filter{}).Problems) != problems(p.Problems) {
		t.Fatal("problem order depends on item order")
	}
}

func TestProjectUnknownSentinelAndOutsideRoots(t *testing.T) {
	e, fh := newFakeHome(t)
	ds := loadDescs(t, e)
	cl := descOf(t, ds, "claude")
	if _, err := confighub.Resolve(e, cl, targetOf(t, cl, "context", "project"), itemOf("context", "", "x"), "nope"); !errors.Is(err, confighub.ErrProjectUnknown) {
		t.Fatalf("err %v", err)
	}
	outside := filepath.Join(fh.Root, "elsewhere")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	fh.setenv("CLAUDE_CONFIG_DIR", outside)
	h := loadHubT(t, e, "version = 1\n[setting.claude]\nmodel = \"opus\"\n", nil)
	h.Env = h.Env.WithMemo()
	p := buildPlan(t, h, confighub.Filter{})
	s := oneStep(t, p, "setting.claude.model", "claude")
	if s.Rendering.State != confighub.StateOutsideRoots || s.Rendering.Fix != "cairn config doctor" {
		t.Fatalf("%+v", s.Rendering)
	}
	h2 := h
	h2.Items = []confighub.Item{{Ref: confighub.Ref{Kind: "context", ID: "x"}, Scope: "project:nope", Tools: []string{"claude"}, Layer: "user", Body: "context/x.md"}}
	if st := oneStep(t, buildPlan(t, h2, confighub.Filter{}), "context.x", "claude").Rendering.State; st != confighub.StateBaseMissing {
		t.Fatalf("unknown project: %s", st)
	}
}

// Planning a secret_cmd item never runs the secret command.
func TestSecretCmdNeverRunByPlan(t *testing.T) {
	e, fh := newFakeHome(t)
	put(t, fh.Bin, "pass", "#!/bin/sh\ntouch "+filepath.Join(fh.Root, "ran-pass")+"\necho secret\n")
	if err := os.Chmod(filepath.Join(fh.Bin, "pass"), 0o755); err != nil {
		t.Fatal(err)
	}
	h := loadHubT(t, e, `version = 1
[mcp.web]
tools = ["claude", "codex", "agy"]
url = "https://mcp.example.com/mcp"
headers = { Authorization = { secret_cmd = ["pass", "show", "web"], prefix = "Bearer " } }
[mcp.svc]
tools = ["claude", "codex", "agy"]
command = "svc-mcp"
env = { API_TOKEN = { secret_cmd = ["pass", "show", "svc"] } }
`, nil)
	h.Env.Runner = failRunner{t}
	p := buildPlan(t, h, confighub.Filter{})
	_ = p.Report(true)
	for _, s := range p.Steps {
		_ = confighub.RenderTrustValue(s.Item, s.Desired.Resolved, s.Desired)
	}
	if _, err := os.Stat(filepath.Join(fh.Root, "ran-pass")); err == nil {
		t.Fatal("plan ran the secret command")
	}
}
