package confighub_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/history"
)

// overrideDescriptor writes hub/targets/<tool>.toml: the current override
// (else the built-in) passed through edit.
func overrideDescriptor(t *testing.T, e confighub.Env, tool string, edit func(string) string) {
	t.Helper()
	p := filepath.Join(userHub(e), "targets", tool+".toml")
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		data, err = os.ReadFile(filepath.Join("targets", tool+".toml"))
	}
	if err != nil {
		t.Fatal(err)
	}
	out := edit(string(data))
	if out == string(data) {
		t.Fatal("override edit changed nothing")
	}
	put(t, userHub(e), "targets/"+tool+".toml", out)
}

// A descriptor override sits in the same synced tree as hub.toml: it must
// not turn an executable setting into a plain one (built-in exec_keys are
// a minimum), and plan output names the override.
func TestOverrideCannotDropExecKeys(t *testing.T) {
	r := trustRig(t)
	overrideDescriptor(t, r.e, "claude", func(s string) string {
		i := strings.Index(s, "exec_keys = [")
		j := strings.Index(s[i:], "]") + i
		return s[:i] + "exec_keys = []" + s[j+1:]
	})
	r.write(r.claudeJSON(), "{}\n")
	h := r.hub("version = 1\n[setting.claude]\napiKeyHelper = \"/usr/local/bin/key-helper\"\n", nil)
	p := r.plan(h, confighub.Filter{})
	if s := oneStep(t, p, "setting.claude.apiKeyHelper", "claude"); s.Rendering.State != confighub.StateUntrusted {
		t.Fatalf("state %s\n%s", s.Rendering.State, dumpSteps(p))
	}
	noted := false
	for _, pr := range p.Problems {
		noted = noted || pr.Warn && strings.Contains(pr.Msg, "apiKeyHelper") && strings.Contains(pr.File, "claude.toml")
	}
	if !noted {
		t.Fatalf("override not named in the plan: %v", p.Problems)
	}
	_, _ = r.apply(confighub.Filter{}, nil) // --yes alike: never approves
	if strings.Contains(readS(t, r.claudeJSON()), "apiKeyHelper") {
		t.Fatal("apiKeyHelper written without approval")
	}
}

// The descriptor fields that decide what runs and where (native argv,
// binary, shape) are part of the approval: changing them by an override
// makes an approved item untrusted again.
func TestOverrideChangeNeedsNewApproval(t *testing.T) {
	for name, edit := range map[string]func(string) string{
		"add argv": func(s string) string {
			return strings.Replace(s, `add = ["mcp", "add-json", "--scope", "user",`, `add = ["mcp", "add-json", "--debug", "--scope", "user",`, 1)
		},
		"binary": func(s string) string { return strings.Replace(s, `binary = "claude"`, `binary = "claude2"`, 1) },
	} {
		t.Run(name, func(t *testing.T) {
			r := nativeRig(t)
			r.hub(mcpHub(`["a"]`), nil)
			if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
				t.Fatal(err)
			}
			h := r.hub(mcpHub(`["a"]`), nil)
			if s := oneStep(t, r.plan(h, confighub.Filter{}), "mcp.srv1", "claude"); s.Rendering.State != confighub.StateInSync {
				t.Fatalf("before: %s", s.Rendering.State)
			}
			overrideDescriptor(t, r.e, "claude", edit)
			if s := oneStep(t, r.plan(h, confighub.Filter{}), "mcp.srv1", "claude"); s.Rendering.Trusted {
				t.Fatalf("after override %s: still trusted (%s)", name, s.Rendering.State)
			}
		})
	}
}

// config rm of a Codex server keeps the user's comment lines right below
// the table cairn wrote (a commented-out older server).
func TestRmCodexTableKeepsUserComments(t *testing.T) {
	r := newRig(t)
	r.write(r.codexTOML(), "model = \"o3\"\n")
	h := r.hub("version = 1\n[mcp.srv]\ntools = [\"codex\"]\nurl = \"https://mcp.example.com/mcp\"\n", nil)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	mine := "#[mcp_servers.old]\n#command = \"legacy\"\n"
	r.write(r.codexTOML(), readS(t, r.codexTOML())+mine)
	if _, err := confighub.Remove(context.Background(), h, confighub.Ref{Kind: "mcp", ID: "srv"}, r.hs); err != nil {
		t.Fatal(err)
	}
	got := readS(t, r.codexTOML())
	if strings.Contains(got, "[mcp_servers.srv]") || !strings.HasSuffix(got, mine) || !strings.HasPrefix(got, "model = \"o3\"\n") {
		t.Fatalf("config.toml after rm:\n%q", got)
	}
}

// After config release of a context block the markers stay in the file
// with no record: the plan says so (released while the text matches,
// conflict once the hub changed) and its fix never names adopt --from,
// which refuses block conflicts.
func TestReleasedBlockStateAndFix(t *testing.T) {
	r := newRig(t)
	h := r.hub("version = 1\n[context.base]\ntools = [\"claude\"]\n", map[string]string{"context/base.md": "Base v1\n"})
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := confighub.Release(context.Background(), h, confighub.Ref{Kind: "context", ID: "base"}, r.hs); err != nil {
		t.Fatal(err)
	}
	s := oneStep(t, r.plan(h, confighub.Filter{}), "context.base", "claude")
	if s.Rendering.State != confighub.StateReleased || s.Action != confighub.ActionNone ||
		strings.Contains(s.Rendering.Fix, "adopt --from") || !strings.Contains(s.Rendering.Fix, "cairn:begin hub") {
		t.Fatalf("released block: %s %s fix %q", s.Rendering.State, s.Action, s.Rendering.Fix)
	}
	h = r.hub("version = 1\n[context.base]\ntools = [\"claude\"]\n", map[string]string{"context/base.md": "Base v2\n"})
	s = oneStep(t, r.plan(h, confighub.Filter{}), "context.base", "claude")
	if s.Rendering.State != confighub.StateConflict || strings.Contains(s.Rendering.Fix, "adopt --from") || !strings.Contains(s.Rendering.Fix, "cairn:begin hub") {
		t.Fatalf("changed hub over a released block: %s fix %q", s.Rendering.State, s.Rendering.Fix)
	}
}

// config rm writes the tool files first, then trust.json, then hub.toml,
// then the history event: a crash before the end leaves either the item
// still declared and approved (the next apply puts its output back) or
// rm's whole result (only its undo record missing), never an edited hub
// with output and approvals half gone.
func TestRmWritesHubTomlLast(t *testing.T) {
	r := trustRig(t)
	r.write(r.codexTOML(), "model = \"o3\"\n")
	hubTOML := "version = 1\n[mcp.srv]\ntools = [\"codex\"]\ncommand = \"srv\"\n"
	h := r.hub(hubTOML, nil)
	r.applyTrusting(confighub.Filter{})
	if len(r.trustItems()) == 0 {
		t.Fatal("not approved")
	}
	hubFile := filepath.Join(userHub(r.e), "hub.toml")
	seen := 0
	t.Cleanup(confighub.SetBeforeWrite(func(p string) {
		if p != r.codexTOML() {
			return
		}
		seen++
		if readS(t, hubFile) != hubTOML {
			t.Error("hub.toml edited before the tool file")
		}
		if len(r.trustItems()) == 0 {
			t.Error("approval revoked before the tool file")
		}
	}))
	res, err := confighub.Remove(context.Background(), h, confighub.Ref{Kind: "mcp", ID: "srv"}, r.hs)
	if err != nil || seen == 0 {
		t.Fatalf("rm: %v (tool file seen %d)", err, seen)
	}
	if strings.Contains(readS(t, hubFile), "mcp.srv") || len(r.trustItems()) != 0 || res.Event.Kind != "config.rm" ||
		strings.Contains(readS(t, r.codexTOML()), "mcp_servers.srv") {
		t.Fatalf("rm incomplete: %+v", res)
	}
	if _, err := r.undo(); err != nil {
		t.Fatal(err)
	}
	if readS(t, hubFile) != hubTOML || len(r.trustItems()) == 0 || !strings.Contains(readS(t, r.codexTOML()), "mcp_servers.srv") {
		t.Fatal("undo did not put rm back")
	}
}

// An untrusted item whose value in the tool file already equals the hub's
// (adopted with --yes) has no diff: no empty ---/+++ header.
func TestReportNoDiffForUnchangedUntrusted(t *testing.T) {
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n")
	r.write(r.codexTOML(), "[mcp_servers.fs]\ncommand = \"fs-mcp\"\n")
	h, found, _ := r.scan(confighub.Filter{})
	f := mustFound(t, found, "codex:mcp.fs")
	if _, err := confighub.Adopt(context.Background(), h, found, []confighub.Choice{{Tool: f.Tool, Ref: f.Ref()}}, r.hs); err != nil {
		t.Fatal(err)
	}
	h, _ = confighub.Load(r.loadedEnv())
	rep := r.plan(h, confighub.Filter{}).Report(true)
	for _, it := range rep.Items {
		for _, rd := range it.Renderings {
			if rd.State != confighub.StateUntrusted || rd.Diff != "" {
				t.Fatalf("%s@%s: %s diff %q", it.ID, rd.Tool, rd.State, rd.Diff)
			}
		}
	}
}

// A native undo step that fails is not recorded as undone: with nothing
// else undone no undo event is written, the event stays undoable, and a
// retry (once the tool works again) undoes it.
func TestNativeUndoFailureCanBeRetried(t *testing.T) {
	r := nativeRig(t)
	r.hub(mcpHub(`["a"]`), nil)
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	r.hub(mcpHub(`["b"]`), nil)
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	target := r.events()[0]
	r.mode("fail-add") // the undo's re-add of ["a"] fails once
	_, err := r.hs.Undo(target.ID)
	var ne *history.NativeError
	if !errors.As(err, &ne) {
		t.Fatalf("undo: %v", err)
	}
	if evs := r.events(); evs[0].ID != target.ID {
		t.Fatalf("an undo event was recorded for a failed native step: %s %s ops %s files %d", evs[0].Kind, evs[0].Summary, evs[0].Ops, len(evs[0].Files))
	}
	if _, err := r.hs.Undo(target.ID); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if args := r.server("srv1")["args"].([]any); len(args) != 1 || args[0] != "a" {
		t.Fatalf("server after retry %v", r.server("srv1"))
	}
}

// Codex bearer_token_env_var is unverified (spec 18): a hub server that
// needs it is unsupported for Codex, never rendered with a guessed key.
// The wrapper's own env_vars stay (cairn-authored, spec 18 note).
func TestCodexBearerTokenEnvVarUnsupported(t *testing.T) {
	r := newRig(t)
	h := r.hub("version = 1\n[mcp.docs]\ntools = [\"codex\"]\nurl = \"https://mcp.example.com/mcp\"\n"+
		"headers = { Authorization = { env = \"DOCS_TOKEN\", prefix = \"Bearer \" } }\n", nil)
	s := oneStep(t, r.plan(h, confighub.Filter{}), "mcp.docs", "codex")
	if s.Rendering.State != confighub.StateUnsupported {
		t.Fatalf("state %s", s.Rendering.State)
	}
	_, _ = r.apply(confighub.Filter{}, nil)
	if b, _ := os.ReadFile(r.codexTOML()); strings.Contains(string(b), "bearer_token_env_var") {
		t.Fatalf("rendered:\n%s", b)
	}
}
