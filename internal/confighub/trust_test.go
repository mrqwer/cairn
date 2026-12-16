package confighub_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/confighub"
)

// trustApprover approves (or not) every trust question and records what
// it was shown; Confirm says yes.
type trustApprover struct {
	yes    bool
	shown  []string
	during func()
}

func (a *trustApprover) Trust(_ context.Context, _ confighub.Step, shown string) (bool, error) {
	a.shown = append(a.shown, shown)
	if a.during != nil {
		a.during()
	}
	return a.yes, nil
}

func (a *trustApprover) Confirm(context.Context, string) (bool, error) { return true, nil }

func (r *rig) trustFile() string { return filepath.Join(r.e.XDG.State, "confighub", "trust.json") }

func (r *rig) trustItems() map[string]string {
	r.t.Helper()
	items, err := confighub.NewTrustStore(r.e).All()
	if err != nil {
		r.t.Fatal(err)
	}
	return items
}

// trustRig is a rig with the wrapper at fakeCairn and the real trust store.
func trustRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	t.Cleanup(confighub.SetCairnPathForTest(func() (string, error) { return fakeCairn, nil }))
	return r
}

func trustHashOf(it confighub.Item, abs string) string {
	r := confighub.Resolved{Tool: "claude", Abs: abs, Key: "hooks.Notification[n]"}
	return confighub.TrustHash(confighub.RenderTrustValue(it, r, confighub.Desired{}))
}

func TestTrustHashChangesOnAnyField(t *testing.T) {
	base := confighub.Item{
		Ref: confighub.Ref{Kind: confighub.KindMCP, ID: "gh"}, Layer: "user",
		Command: "gh-mcp", Args: []string{"stdio"},
		Env: map[string]confighub.Value{"TOKEN": {Env: "GH_TOKEN"}},
		URL: "https://mcp.example.com/mcp", Event: "Notification", Matcher: "Bash",
		PluginSource: "github:o/r", Marketplace: "m",
	}
	h0 := trustHashOf(base, "/h/.claude/settings.json")
	cases := map[string]func(it *confighub.Item) string{
		"argv element": func(it *confighub.Item) string { it.Args = []string{"http"}; return "" },
		"command":      func(it *confighub.Item) string { it.Command = "other"; return "" },
		"env name added": func(it *confighub.Item) string {
			it.Env = map[string]confighub.Value{"TOKEN": {Env: "GH_TOKEN"}, "LOG": {Literal: "warn"}}
			return ""
		},
		"env ref renamed": func(it *confighub.Item) string {
			it.Env = map[string]confighub.Value{"TOKEN": {Env: "OTHER"}}
			return ""
		},
		"url":           func(it *confighub.Item) string { it.URL = "https://mcp.example.org/mcp"; return "" },
		"event":         func(it *confighub.Item) string { it.Event = "Stop"; return "" },
		"matcher":       func(it *confighub.Item) string { it.Matcher = "Edit"; return "" },
		"plugin source": func(it *confighub.Item) string { it.PluginSource = "github:o/x"; return "" },
		"marketplace":   func(it *confighub.Item) string { it.Marketplace = "n"; return "" },
		"item renamed":  func(it *confighub.Item) string { it.Ref.ID = "gh2"; return "" },
		"target path":   func(*confighub.Item) string { return "/h/.claude/other.json" },
	}
	for name, mut := range cases {
		it := base
		it.Args = append([]string(nil), base.Args...)
		abs := "/h/.claude/settings.json"
		if p := mut(&it); p != "" {
			abs = p
		}
		if h := trustHashOf(it, abs); h == h0 || h == "" {
			t.Errorf("%s: hash unchanged", name)
		}
	}
	// Desired content of a snippet and a setting's value are covered too.
	sn := confighub.Item{Ref: confighub.Ref{Kind: confighub.KindSnippet, Tool: "tmux", ID: "s"}, Layer: "user"}
	r := confighub.Resolved{Tool: "tmux", Abs: "/h/hub.conf"}
	a := confighub.RenderTrustValue(sn, r, confighub.Desired{Bytes: []byte("set -g a 1\n")})
	b := confighub.RenderTrustValue(sn, r, confighub.Desired{Bytes: []byte("set -g a 2\n")})
	if confighub.TrustHash(a) == confighub.TrustHash(b) {
		t.Error("snippet content not in the hash")
	}
}

const trustMCPHub = `version = 1
[mcp.gh]
tools = ["codex"]
command = "gh-mcp"
args = ["stdio"]
env = { GITHUB_TOKEN = { env = "GH_TEST_TOKEN" } }
`

func TestHashHoldsEnvNamesNotValues(t *testing.T) {
	r := trustRig(t)
	r.hub(trustMCPHub, nil)
	r.fh.setenv("GH_TEST_TOKEN", "gh"+"p_"+strings.Repeat("Ab1", 12))
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(r.trustFile())
	if strings.Contains(string(raw), "Ab1Ab1") {
		t.Fatal("a value reached trust.json")
	}
	// Another value of the referenced variable at apply time: still trusted.
	r.fh.setenv("GH_TEST_TOKEN", "gh"+"p_"+strings.Repeat("Zz9", 12))
	h, _ := confighub.Load(r.loadedEnv())
	if s := oneStep(t, r.plan(h, confighub.Filter{}), "mcp.gh", "codex"); !s.Rendering.Trusted || s.Rendering.State != confighub.StateInSync {
		t.Fatalf("value change revoked trust: %+v", s.Rendering)
	}
	// Renaming the variable needs a new approval.
	r.hub(strings.Replace(trustMCPHub, `{ env = "GH_TEST_TOKEN" }`, `{ env = "GH_OTHER_TOKEN" }`, 1), nil)
	h, _ = confighub.Load(r.loadedEnv())
	if s := oneStep(t, r.plan(h, confighub.Filter{}), "mcp.gh", "codex"); s.Rendering.Trusted || s.Rendering.State != confighub.StateUntrusted {
		t.Fatalf("renamed variable kept trust: %+v", s.Rendering)
	}
}

// Review Focus 6: a renamed item never keeps the old item's approval.
func TestRenamedItemNeedsNewTrust(t *testing.T) {
	r := trustRig(t)
	r.hub(trustMCPHub, nil)
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.trustItems()["user:mcp.gh@codex"]; !ok {
		t.Fatalf("approval not recorded: %v", r.trustItems())
	}
	r.hub(strings.Replace(trustMCPHub, "[mcp.gh]", "[mcp.gh2]", 1), nil)
	h, _ := confighub.Load(r.loadedEnv())
	p := r.plan(h, confighub.Filter{PruneAll: true})
	s := oneStep(t, p, "mcp.gh2", "codex")
	if s.Rendering.Trusted || s.Rendering.State != confighub.StateUntrusted || s.Rendering.Fix != "cairn config trust mcp.gh2" {
		t.Fatalf("renamed item: %+v", s.Rendering)
	}
	// Non-interactive: nothing approved, nothing written for it.
	res, err := confighub.Apply(context.Background(), p, r.hs, nil)
	if err != nil && !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatal(err)
	}
	if exists(r.codexTOML()) && strings.Contains(readS(t, r.codexTOML()), "mcp_servers.gh2") || states(res.Skipped)[r.codexTOML()] != confighub.StateUntrusted {
		t.Fatalf("untrusted rename written or not reported: %+v", res)
	}
}

func TestApplyNonInteractiveNeverApproves(t *testing.T) {
	r := trustRig(t)
	r.hub(trustMCPHub, nil)
	a := &trustApprover{yes: false}
	res, err := r.apply(confighub.Filter{}, a)
	if !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatalf("err %v", err)
	}
	if len(a.shown) != 1 || exists(r.codexTOML()) || exists(r.trustFile()) {
		t.Fatalf("asked %d, wrote %v / %v", len(a.shown), exists(r.codexTOML()), exists(r.trustFile()))
	}
	if st := states(res.Skipped); st[r.codexTOML()] != confighub.StateUntrusted {
		t.Fatalf("skipped %v", st)
	}
	if res, _ := r.apply(confighub.Filter{}, nil); len(res.Skipped) != 1 {
		t.Fatalf("nil approver: %+v", res)
	}
}

func TestLockNotHeldDuringTrustPrompt(t *testing.T) {
	r := trustRig(t)
	r.hub(trustMCPHub, nil)
	locked := false
	a := &trustApprover{yes: true, during: func() {
		release, err := confighub.WriterLock(r.e.XDG, 50*time.Millisecond)()
		if err == nil {
			locked = true
			release()
		}
	}}
	if _, err := r.apply(confighub.Filter{}, a); err != nil {
		t.Fatal(err)
	}
	if !locked {
		t.Fatal("the confighub lock was held while asking for trust")
	}
	if !strings.Contains(readS(t, r.codexTOML()), "[mcp_servers.gh]") {
		t.Fatal("approved item not written")
	}
}

func TestTrustPromptShowsArgvAndPath(t *testing.T) {
	r := trustRig(t)
	r.hub(`version = 1
[hook.claude.notify]
event = "Notification"
matcher = "Bash"
command = ["notify-send", "claude needs you", "it's done"]
`, nil)
	a := &trustApprover{yes: true}
	if _, err := r.apply(confighub.Filter{}, a); err != nil {
		t.Fatal(err)
	}
	if len(a.shown) != 1 {
		t.Fatalf("asked %d times", len(a.shown))
	}
	got := a.shown[0]
	for _, want := range []string{"hook.claude.notify for claude", r.claudeJSON() + "#hooks.Notification[notify]",
		`event: "Notification"`, `matcher: "Bash"`, "\n    \"notify-send\"\n", "\n    \"claude needs you\"\n", "\n    \"it's done\"\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt lacks %q:\n%s", want, got)
		}
	}
}

func TestTrustPromptShowsLiteralsNotResolvedValues(t *testing.T) {
	r := trustRig(t)
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	r.hub(`version = 1
[mcp.gh]
tools = ["codex"]
command = "gh-mcp"
env = { GITHUB_TOKEN = { env = "GH_TEST_TOKEN" }, LOG = "warn" }
`, nil)
	r.fh.setenv("GH_TEST_TOKEN", tok)
	a := &trustApprover{}
	_, _ = r.apply(confighub.Filter{}, a)
	if len(a.shown) != 1 || !strings.Contains(a.shown[0], `env "GITHUB_TOKEN" = the variable "GH_TEST_TOKEN"`) ||
		!strings.Contains(a.shown[0], `env "LOG" = "warn"`) || strings.Contains(a.shown[0], tok) {
		t.Fatalf("prompt:\n%v", a.shown)
	}
}

func TestStatusLineCommandIsExecutable(t *testing.T) {
	r := trustRig(t)
	h := r.hub(`version = 1
[setting.claude]
statusLine = { type = "command", command = "~/bin/status" }
model = "opus"
`, nil)
	p := r.plan(h, confighub.Filter{})
	sl := oneStep(t, p, "setting.claude.statusLine", "claude")
	if !sl.Rendering.Executable || sl.Rendering.Trusted || sl.Rendering.State != confighub.StateUntrusted {
		t.Fatalf("statusLine: %+v", sl.Rendering)
	}
	if m := oneStep(t, p, "setting.claude.model", "claude"); m.Rendering.Executable || m.Rendering.State != confighub.StatePending {
		t.Fatalf("model: %+v", m.Rendering)
	}
	if _, err := confighub.Apply(context.Background(), p, r.hs, nil); err != nil {
		t.Fatal(err)
	}
	if got := readS(t, r.claudeJSON()); strings.Contains(got, "statusLine") || !strings.Contains(got, "opus") {
		t.Fatalf("settings.json: %s", got)
	}
}

func TestExecRefusesChangedSinceApproval(t *testing.T) {
	r := trustRig(t)
	r.hub(trustMCPHub, nil)
	fakeTool(t, r.fh, "gh-mcp")
	r.fh.setenv("GH_TEST_TOKEN", "x")
	c := recordExec(t)
	ref := mustRef(t, "mcp.gh")
	trusted := func(h confighub.Hub) func(confighub.Item, string) (bool, error) {
		return func(it confighub.Item, tool string) (bool, error) {
			return confighub.TrustedFor(context.Background(), h, it, tool)
		}
	}
	h, _ := confighub.Load(r.loadedEnv())
	if err := confighub.Exec(context.Background(), h, ref, "codex", []string{"gh-mcp", "stdio"}, trusted(h)); err == nil || c.called {
		t.Fatal("exec ran an item never approved")
	}
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	h, _ = confighub.Load(r.loadedEnv())
	if err := confighub.Exec(context.Background(), h, ref, "codex", []string{"gh-mcp", "stdio"}, trusted(h)); err != nil || !c.called {
		t.Fatalf("approved exec: %v", err)
	}
	c.called = false
	// A tool the item does not render for is refused.
	if err := confighub.Exec(context.Background(), h, ref, "claude", []string{"gh-mcp", "stdio"}, trusted(h)); err == nil || c.called {
		t.Fatal("exec accepted a tool the item is not rendered for")
	}
	// The hub changed since approval: refused, even with a matching argv.
	r.hub(strings.Replace(trustMCPHub, `args = ["stdio"]`, `args = ["stdio", "--write"]`, 1), nil)
	h, _ = confighub.Load(r.loadedEnv())
	err := confighub.Exec(context.Background(), h, ref, "codex", []string{"gh-mcp", "stdio", "--write"}, trusted(h))
	if err == nil || c.called || !strings.Contains(err.Error(), "changed since approval") {
		t.Fatalf("changed item: %v", err)
	}
}

func TestTrustFile0600AndUndo(t *testing.T) {
	r := trustRig(t)
	r.hub(trustMCPHub, nil)
	res, err := r.apply(confighub.Filter{}, &trustApprover{yes: true})
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(r.trustFile())
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("trust.json: %v %v", st, err)
	}
	var ops []confighub.Op
	if err := json.Unmarshal(res.Event.Ops, &ops); err != nil || ops[0].Ownership != confighub.OwnTrust || ops[0].Key != "user:mcp.gh@codex" {
		t.Fatalf("ops %s", res.Event.Ops)
	}
	if _, err := r.undo(); err != nil {
		t.Fatal(err)
	}
	if len(r.trustItems()) != 0 || exists(r.codexTOML()) {
		t.Fatalf("after undo: %v", r.trustItems())
	}
	if st, err := os.Stat(r.trustFile()); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("trust.json after undo: %v %v", st, err)
	}
	// Restore never writes trust.json back from history.
	evs := r.events()
	if _, err := r.hs.Restore(evs[len(evs)-1].ID); err == nil {
		t.Fatal("restore of an event with trust.json succeeded")
	}
}

func TestTrustItemAndUntrustRecordEvents(t *testing.T) {
	r := trustRig(t)
	h := r.hub(trustMCPHub, nil)
	ref := mustRef(t, "mcp.gh")
	var shown []string
	res, err := confighub.TrustItem(context.Background(), h, ref, nil, r.hs, func(_ confighub.Step, s string) (bool, error) {
		shown = append(shown, s)
		return true, nil
	})
	if err != nil || res.Event.Kind != confighub.KindTrust || len(shown) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := confighub.TrustItem(context.Background(), h, ref, nil, r.hs, nil); !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatalf("second trust: %v", err)
	}
	ls, err := confighub.TrustList(r.plan(h, confighub.Filter{NoOrphans: true}))
	if err != nil || len(ls) != 1 || ls[0].State != confighub.TrustCurrent {
		t.Fatalf("ls %+v %v", ls, err)
	}
	// The hub changes: the approval is stale.
	h = r.hub(strings.Replace(trustMCPHub, `args = ["stdio"]`, `args = ["http"]`, 1), nil)
	if ls, _ := confighub.TrustList(r.plan(h, confighub.Filter{NoOrphans: true})); ls[0].State != confighub.TrustStale {
		t.Fatalf("ls %+v", ls)
	}
	ures, err := confighub.UntrustItem(context.Background(), r.e, ref, r.hs)
	if err != nil || len(ures.Changed) != 1 || len(r.trustItems()) != 0 {
		t.Fatalf("untrust %+v %v", ures, err)
	}
	if _, err := r.undo(); err != nil {
		t.Fatal(err)
	}
	if len(r.trustItems()) != 1 {
		t.Fatal("undo of untrust did not give the approval back")
	}
	// A non-executable item has nothing to trust.
	h = r.hub("version = 1\n[setting.codex]\nmodel = \"o3\"\n", nil)
	if _, err := confighub.TrustItem(context.Background(), h, mustRef(t, "setting.codex.model"), nil, r.hs, nil); err == nil {
		t.Fatal("trusted a non-executable item")
	}
}

func TestRmRevokesTrustUndoGivesItBack(t *testing.T) {
	r := trustRig(t)
	r.hub(trustMCPHub, nil)
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	h, _ := confighub.Load(r.loadedEnv())
	if _, err := confighub.Remove(context.Background(), h, mustRef(t, "mcp.gh"), r.hs); err != nil {
		t.Fatal(err)
	}
	if len(r.trustItems()) != 0 || exists(r.codexTOML()) {
		t.Fatalf("after rm: %v", r.trustItems())
	}
	if _, err := r.undo(); err != nil {
		t.Fatal(err)
	}
	if len(r.trustItems()) != 1 || !strings.Contains(readS(t, r.codexTOML()), "[mcp_servers.gh]") {
		t.Fatalf("after undo: %v\n%s", r.trustItems(), readS(t, r.codexTOML()))
	}
}

func TestCorruptTrustStoreTrustsNothing(t *testing.T) {
	r := trustRig(t)
	h := r.hub(trustMCPHub, nil)
	put(t, filepath.Dir(r.trustFile()), "trust.json", "{not json")
	p := r.plan(h, confighub.Filter{})
	if s := oneStep(t, p, "mcp.gh", "codex"); s.Rendering.Trusted {
		t.Fatal("corrupt store trusted an item")
	}
	if !strings.Contains(dumpSteps(p), "trust store unreadable") {
		t.Fatalf("no problem reported:\n%s", dumpSteps(p))
	}
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); !errors.Is(err, confighub.ErrTrustCorrupt) {
		t.Fatalf("approval over a corrupt store: %v", err)
	}
	if got := readS(t, r.trustFile()); got != "{not json" {
		t.Fatalf("corrupt store rewritten: %q", got)
	}
}

func TestTrustItemNothingToApproveForDisabledTarget(t *testing.T) {
	r := trustRig(t)
	h := r.hub("version = 1\n[hook.agy.n]\nevent = \"Stop\"\ncommand = [\"true\"]\n", nil)
	res, err := confighub.TrustItem(context.Background(), h, mustRef(t, "hook.agy.n"), nil, r.hs,
		func(confighub.Step, string) (bool, error) {
			t.Fatal("asked to approve a disabled target")
			return false, nil
		})
	if !errors.Is(err, confighub.ErrUnchanged) || len(res.Unrendered) != 1 || exists(r.trustFile()) {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestTrustPreviewMatchesPromptAndWritesNothing(t *testing.T) {
	r := trustRig(t)
	h := r.hub(trustMCPHub, nil)
	ref := mustRef(t, "mcp.gh")
	pv, err := confighub.TrustPreview(context.Background(), h, ref, nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if exists(r.trustFile()) || exists(filepath.Join(r.e.XDG.State, "history")) {
		t.Fatal("the preview wrote")
	}
	var shown []string
	if _, err := confighub.TrustItem(context.Background(), h, ref, nil, r.hs, func(_ confighub.Step, s string) (bool, error) {
		shown = append(shown, s)
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(pv.Renderings) != 1 || len(shown) != 1 || pv.Renderings[0].Prompt != shown[0] || pv.Renderings[0].Hidden ||
		pv.Renderings[0].Trusted || pv.Renderings[0].Tool != "codex" || pv.Renderings[0].Target != r.codexTOML()+"#mcp_servers.gh" {
		t.Fatalf("preview %+v\nshown %q", pv, shown)
	}
	if pv.Item != "mcp.gh" || pv.Command != "cairn config trust mcp.gh" || pv.Unrendered == nil {
		t.Fatalf("preview %+v", pv)
	}
	// Approved now: the preview says so.
	pv, err = confighub.TrustPreview(context.Background(), r.load(), ref, nil, false, "")
	if err != nil || len(pv.Renderings) != 1 || !pv.Renderings[0].Trusted {
		t.Fatalf("after trust: %+v %v", pv, err)
	}
	// Nothing to trust is the same error as trust's.
	h = r.hub("version = 1\n[setting.codex]\nmodel = \"o3\"\n", nil)
	if _, err := confighub.TrustPreview(context.Background(), h, mustRef(t, "setting.codex.model"), nil, false, ""); err == nil ||
		!strings.Contains(err.Error(), "nothing to trust") {
		t.Fatalf("non-executable: %v", err)
	}
}

// An env reference is not a secret: the preview shows it as the prompt
// does, and an exact literal whose name says secret is impossible (the hub
// refuses it), so hiding is tested on a repo file (project_test.go).
func TestTrustPreviewKeepsReferences(t *testing.T) {
	r := trustRig(t)
	h := r.hub(strings.Replace(trustMCPHub, `env = {`, `env = { LOG = "warn", `, 1), nil)
	pv, err := confighub.TrustPreview(context.Background(), h, mustRef(t, "mcp.gh"), nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(pv.Renderings) != 1 || pv.Renderings[0].Hidden || !strings.Contains(pv.Renderings[0].Prompt, `env "GITHUB_TOKEN" = the variable "GH_TEST_TOKEN"`) ||
		!strings.Contains(pv.Renderings[0].Prompt, `env "LOG" = "warn"`) {
		t.Fatalf("%+v", pv)
	}
}
