package confighub_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/testtool"
	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/inventory"
)

// nativeRig is a rig with the real trust store, Claude's native MCP and
// plugin targets enabled through a user descriptor, a fake claude in the
// fake home's bin directory and a running-tool scan that finds nothing.
func nativeRig(t *testing.T) *rig {
	t.Helper()
	r := trustRig(t)
	enableTargets(t, r.e, "claude", "mcp/user", "plugin/user")
	testtool.WriteNative(t, r.fh.Bin, "claude")
	t.Cleanup(confighub.SetRunningToolsForTest(func([]string) ([]string, error) { return nil, nil }))
	return r
}

func (r *rig) claudeState() string { return r.fh.path(".claude.json") }

func (r *rig) calls() []testtool.NativeCall { return testtool.NativeLog(r.t, r.fh.Bin, "claude") }

func (r *rig) mode(m string) {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.fh.Bin, "claude.mode"), []byte(m), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// server is mcpServers.<id> of the fake ~/.claude.json (nil when absent).
func (r *rig) server(id string) map[string]any {
	r.t.Helper()
	b, err := os.ReadFile(r.claudeState())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		r.t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		r.t.Fatal(err)
	}
	srvs, _ := m["mcpServers"].(map[string]any)
	v, _ := srvs[id].(map[string]any)
	return v
}

func verbs(calls []testtool.NativeCall) []string {
	var out []string
	for _, c := range calls {
		out = append(out, strings.Join(c.Argv[:min(2, len(c.Argv))], " "))
	}
	return out
}

// last is the last argument of a call (the JSON value of an add).
func last(c testtool.NativeCall) string { return c.Argv[len(c.Argv)-1] }

func mcpHub(args string) string {
	return "version = 1\n[mcp.srv1]\ntools = [\"claude\"]\ncommand = \"srv\"\nargs = " + args + "\n"
}

func skippedState(res confighub.Result, path string) string {
	for _, s := range res.Skipped {
		if s.Path == path {
			return s.State
		}
	}
	return ""
}

func TestNativeAddReadBackInSync(t *testing.T) {
	r := nativeRig(t)
	h := r.hub(mcpHub(`["a"]`), nil)
	if s := oneStep(t, r.plan(h, confighub.Filter{}), "mcp.srv1", "claude"); s.Rendering.State != confighub.StateUntrusted ||
		s.Rendering.Ownership != "native" || s.Rendering.Path != r.claudeState() || s.Rendering.Key != "mcpServers.srv1" {
		t.Fatalf("step %+v", s.Rendering)
	}
	// Not approved (no approver, --yes alike): nothing runs.
	if _, err := r.apply(confighub.Filter{}, nil); !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatalf("apply unapproved: %v", err)
	}
	if len(r.calls()) != 0 {
		t.Fatalf("unapproved native add ran: %+v", r.calls())
	}
	res, err := r.apply(confighub.Filter{}, &trustApprover{yes: true})
	if err != nil {
		t.Fatalf("apply: %v %+v", err, res)
	}
	calls := r.calls()
	// Options first, then -- before the positional id and value.
	if len(calls) != 1 || !slices.Equal(calls[0].Argv[:6], []string{"mcp", "add-json", "--scope", "user", "--", "srv1"}) || len(calls[0].Argv) != 7 {
		t.Fatalf("calls %+v", calls)
	}
	if srv := r.server("srv1"); srv["command"] != "srv" || srv["type"] != "stdio" {
		t.Fatalf("server %v", srv)
	}
	if s := oneStep(t, r.plan(r.hub(mcpHub(`["a"]`), nil), confighub.Filter{}), "mcp.srv1", "claude"); s.Rendering.State != confighub.StateInSync {
		t.Fatalf("after apply: %+v", s.Rendering)
	}
	en, ok := r.inv().GetKey(r.claudeState(), "mcpServers.srv1")
	if !ok || en.Class != inventory.HubNative {
		t.Fatalf("record %+v %v", en, ok)
	}
	if len(res.Written) != 1 || len(r.events()) != 1 {
		t.Fatalf("written %+v events %d", res.Written, len(r.events()))
	}
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatalf("second apply: %v", err)
	}
	if len(r.calls()) != 1 {
		t.Fatalf("second apply ran the tool: %+v", r.calls())
	}
}

func TestNativeUpdateRemoveThenAdd(t *testing.T) {
	r := nativeRig(t)
	r.hub(mcpHub(`["a"]`), nil)
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	r.hub(mcpHub(`["b"]`), nil)
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	if v := verbs(r.calls()); !slices.Equal(v, []string{"mcp add-json", "mcp remove", "mcp add-json"}) {
		t.Fatalf("order %v", v)
	}
	if args := r.server("srv1")["args"].([]any); len(args) != 1 || args[0] != "b" {
		t.Fatalf("server %v", r.server("srv1"))
	}
}

func TestNativeAddFailsReAddsBefore(t *testing.T) {
	r := nativeRig(t)
	r.hub(mcpHub(`["a"]`), nil)
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	before := r.server("srv1")
	r.hub(mcpHub(`["b"]`), nil)
	r.mode("fail-add")
	res, err := r.apply(confighub.Filter{}, &trustApprover{yes: true})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if st := skippedState(res, r.claudeState()); st != confighub.StateNativeMismatch {
		t.Fatalf("state %q %+v", st, res)
	}
	calls := r.calls()
	if v := verbs(calls); !slices.Equal(v, []string{"mcp add-json", "mcp remove", "mcp add-json", "mcp add-json"}) {
		t.Fatalf("order %v", v)
	}
	if last(calls[3]) != last(calls[0]) {
		t.Fatalf("re-add is not the before value: %q vs %q", last(calls[3]), last(calls[0]))
	}
	if got := r.server("srv1"); got == nil || got["args"].([]any)[0] != before["args"].([]any)[0] {
		t.Fatalf("before value not back: %v", got)
	}
	if !strings.Contains(strings.Join(res.Warnings, "\n"), "put back") {
		t.Fatalf("warnings %v", res.Warnings)
	}
	// The record still describes what is there: the next plan offers the
	// update again (pending), never edited.
	if s := oneStep(t, r.plan(r.hub(mcpHub(`["b"]`), nil), confighub.Filter{}), "mcp.srv1", "claude"); s.Rendering.State != confighub.StateUntrusted && s.Rendering.State != confighub.StatePending {
		t.Fatalf("next plan %+v", s.Rendering)
	}
}

func TestNativeInterruptBetweenRemoveAndAdd(t *testing.T) {
	r := nativeRig(t)
	r.hub(mcpHub(`["a"]`), nil)
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	h := r.hub(mcpHub(`["b"]`), nil)
	p := r.plan(h, confighub.Filter{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t.Cleanup(confighub.SetAfterNativeRemove(cancel))
	res, err := confighub.Apply(ctx, p, r.hs, &trustApprover{yes: true})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !res.Interrupted {
		t.Fatalf("not interrupted: %+v", res)
	}
	calls := r.calls()
	if v := verbs(calls); !slices.Equal(v, []string{"mcp add-json", "mcp remove", "mcp add-json"}) || last(calls[2]) != last(calls[0]) {
		t.Fatalf("calls %+v", calls)
	}
	if got := r.server("srv1"); got == nil || got["args"].([]any)[0] != "a" {
		t.Fatalf("before value not back: %v", got)
	}
}

func TestNativeTimeoutKillsGroup(t *testing.T) {
	r := nativeRig(t)
	t.Cleanup(confighub.SetNativeTimeout(200 * time.Millisecond))
	r.hub(mcpHub(`["a"]`), nil)
	r.mode("hang")
	start := time.Now()
	res, err := r.apply(confighub.Filter{}, &trustApprover{yes: true})
	if el := time.Since(start); el > 10*time.Second {
		t.Fatalf("took %s", el)
	}
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if st := skippedState(res, r.claudeState()); st != confighub.StateNativeMismatch {
		t.Fatalf("state %q %+v", st, res)
	}
	if !strings.Contains(strings.Join(res.Warnings, "\n"), "timed out") {
		t.Fatalf("warnings %v", res.Warnings)
	}
	for _, f := range []string{"claude.pid", "claude.child.pid"} {
		b, err := os.ReadFile(filepath.Join(r.fh.Bin, f))
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		if !gone(pid) {
			t.Errorf("process %d (%s) survived the timeout", pid, f)
		}
	}
}

// gone reports whether pid has exited (a zombie counts as gone) within 2 s.
func gone(pid int) bool {
	for i := 0; i < 100; i++ {
		if pid <= 0 || syscall.Kill(pid, 0) != nil {
			return true
		}
		if b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); err == nil {
			if f := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:])); len(f) > 0 && f[0] == "Z" {
				return true
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func TestNativeArgvHoldsReferencesOnly(t *testing.T) {
	r := nativeRig(t)
	secret := "gh" + "p_" + strings.Repeat("Ab1", 12)
	t.Setenv("GITHUB_TOKEN", secret)
	r.fh.setenv("GITHUB_TOKEN", secret)
	r.hub("version = 1\n[mcp.gh]\ntools = [\"claude\"]\ncommand = \"github-mcp-server\"\nargs = [\"stdio\"]\n"+
		"env = { GITHUB_TOKEN = { env = \"GITHUB_TOKEN\" }, LOG = \"warn\" }\n", nil)
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	calls := r.calls()
	if len(calls) != 1 {
		t.Fatalf("calls %+v", calls)
	}
	argv := strings.Join(calls[0].Argv, "\x00")
	// The reference reaches the server through the exec wrapper, which
	// resolves it at launch: argv names the item, never the value.
	if strings.Contains(argv, secret) || !strings.Contains(argv, "\x00config\x00exec\x00") && !strings.Contains(argv, `"config","exec"`) {
		t.Fatalf("argv %q", argv)
	}
	for _, name := range calls[0].Env {
		if name == "GITHUB_TOKEN" {
			t.Fatalf("the tool got the secret's variable: %v", calls[0].Env)
		}
	}
	if b, _ := os.ReadFile(r.claudeState()); strings.Contains(string(b), secret) {
		t.Fatal("secret in the tool's file")
	}
	for _, ev := range r.events() {
		if strings.Contains(string(ev.Ops), secret) {
			t.Fatal("secret in ops")
		}
	}

	// A hand edit holding a literal secret is never removed by an
	// overwrite: it could only be put back with the secret on argv.
	b, _ := os.ReadFile(r.claudeState())
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	m["mcpServers"].(map[string]any)["gh"].(map[string]any)["env"] = map[string]any{"GITHUB_TOKEN": secret}
	b, _ = json.Marshal(m)
	if err := os.WriteFile(r.claudeState(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := r.apply(confighub.Filter{Overwrite: []string{r.claudeState()}}, &trustApprover{yes: true})
	if err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	if len(r.calls()) != 1 || skippedState(res, r.claudeState()) == "" {
		t.Fatalf("overwrite ran: %+v %+v", r.calls(), res)
	}
	if strings.Contains(strings.Join(res.Warnings, "\n"), secret) || !strings.Contains(strings.Join(res.Warnings, "\n"), "secret") {
		t.Fatalf("warnings %v", res.Warnings)
	}
}

func TestNativeRewriteDuringApplyRaced(t *testing.T) {
	r := nativeRig(t)
	t.Cleanup(confighub.SetRunningToolsForTest(func(bins []string) ([]string, error) {
		if slices.Contains(bins, "claude") {
			return []string{"claude"}, nil
		}
		return nil, nil
	}))
	r.write(r.claudeJSON(), "{\n  \"theme\": \"dark\"\n}\n")
	r.hub("version = 1\n[setting.claude]\nmodel = \"opus\"\n", nil)
	r.mode("rewrite")
	bin := filepath.Join(r.fh.Bin, "claude")
	t.Cleanup(confighub.SetAfterWrite(r.claudeJSON(), func() {
		cmd := exec.Command(bin, "--version")
		cmd.Env = []string{"HOME=" + r.fh.Home}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("fake: %v %s", err, out)
		}
	}))
	res, err := r.apply(confighub.Filter{}, nil)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if st := skippedState(res, r.claudeJSON()); st != confighub.StateRaced {
		t.Fatalf("state %q %+v", st, res)
	}
	if w := strings.Join(res.Warnings, "\n"); !strings.Contains(w, "claude is running and may rewrite settings.json") {
		t.Fatalf("warnings %v", res.Warnings)
	}
	// The next status shows the file as it is: the value and the tool's key.
	b, _ := os.ReadFile(r.claudeJSON())
	if !strings.Contains(string(b), testtool.RewriteKey) || !strings.Contains(string(b), `"opus"`) {
		t.Fatalf("file %s", b)
	}
	h := r.hub("version = 1\n[setting.claude]\nmodel = \"opus\"\n", nil)
	if s := oneStep(t, r.plan(h, confighub.Filter{}), "setting.claude.model", "claude"); s.Rendering.State != confighub.StateInSync {
		t.Fatalf("next status %+v", s.Rendering)
	}
}

func TestRunningToolScanFailureWarnsOnly(t *testing.T) {
	r := nativeRig(t)
	t.Cleanup(confighub.SetRunningToolsForTest(func([]string) ([]string, error) { return nil, errors.New("no /proc") }))
	r.hub("version = 1\n[setting.claude]\nmodel = \"opus\"\n", nil)
	res, err := r.apply(confighub.Filter{}, nil)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if len(res.Written) != 1 {
		t.Fatalf("written %+v", res)
	}
	if w := strings.Join(res.Warnings, "\n"); !strings.Contains(w, "running") {
		t.Fatalf("warnings %v", res.Warnings)
	}
}

func TestClaudeJSONTooLargeIsSkipped(t *testing.T) {
	r := nativeRig(t)
	big := make([]byte, 8<<20+1)
	for i := range big {
		big[i] = ' '
	}
	big[0], big[len(big)-1] = '{', '}'
	if err := os.WriteFile(r.claudeState(), big, 0o600); err != nil {
		t.Fatal(err)
	}
	h := r.hub(mcpHub(`["a"]`), nil)
	if s := oneStep(t, r.plan(h, confighub.Filter{}), "mcp.srv1", "claude"); s.Rendering.State != confighub.StateTooLarge {
		t.Fatalf("state %+v", s.Rendering)
	}
	res, err := r.apply(confighub.Filter{}, &trustApprover{yes: true})
	if !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatalf("apply: %v %+v", err, res)
	}
	if len(r.calls()) != 0 {
		t.Fatalf("tool ran: %+v", r.calls())
	}
	if st := skippedState(res, r.claudeState()); st != confighub.StateTooLarge {
		t.Fatalf("skipped %+v", res.Skipped)
	}
}

func TestNativeUndo(t *testing.T) {
	r := nativeRig(t)
	r.hub(mcpHub(`["a"]`), nil)
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	// Undo of an add removes the server with the tool's own command.
	if _, err := r.undo(); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if v := verbs(r.calls()); !slices.Equal(v, []string{"mcp add-json", "mcp remove"}) {
		t.Fatalf("calls %v", v)
	}
	if r.server("srv1") != nil {
		t.Fatal("server still there")
	}
	if _, ok := r.inv().GetKey(r.claudeState(), "mcpServers.srv1"); ok {
		t.Fatal("record still there")
	}
	// Undo of an undone event never runs the tool again.
	evs := r.events()
	var applyID string
	for _, ev := range evs {
		if ev.Kind == confighub.KindApply {
			applyID = ev.ID
		}
	}
	if _, err := r.hs.Undo(applyID); !errors.Is(err, history.ErrAlreadyApplied) {
		t.Fatalf("second undo: %v", err)
	}
	if n := len(r.calls()); n != 2 {
		t.Fatalf("second undo ran the tool: %d calls", n)
	}

	// Undo of an update gives the earlier approval back with the earlier
	// value: remove, then add the before value.
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	first := last(r.calls()[len(r.calls())-1])
	r.hub(mcpHub(`["b"]`), nil)
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	n := len(r.calls())
	if _, err := r.undo(); err != nil {
		t.Fatalf("undo of update: %v", err)
	}
	calls := r.calls()[n:]
	if v := verbs(calls); !slices.Equal(v, []string{"mcp remove", "mcp add-json"}) || last(calls[1]) != first {
		t.Fatalf("undo of update ran %+v", calls)
	}
	if got := r.server("srv1"); got["args"].([]any)[0] != "a" {
		t.Fatalf("server %v", got)
	}

	// Without a current approval of the earlier value, undo never puts the
	// executable value back: refused, nothing runs.
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	evs = r.events()
	update := evs[0].ID
	if _, err := confighub.UntrustItem(context.Background(), r.e, confighub.Ref{Kind: "mcp", ID: "srv1"}, r.hs); err != nil {
		t.Fatal(err)
	}
	n = len(r.calls())
	_, err := r.hs.Undo(update)
	if !errors.Is(err, history.ErrRefused) || !strings.Contains(err.Error(), "cairn config trust mcp.srv1") {
		t.Fatalf("undo without approval: %v", err)
	}
	if len(r.calls()) != n {
		t.Fatalf("refused undo ran the tool: %+v", r.calls()[n:])
	}
}

func pluginState(r *rig) map[string]any {
	r.t.Helper()
	b, err := os.ReadFile(r.fh.path(".claude/plugins/installed_plugins.json"))
	if err != nil {
		r.t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		r.t.Fatal(err)
	}
	v, _ := m["plugins"].(map[string]any)["sp"].(map[string]any)
	return v
}

func TestPluginEnableDisable(t *testing.T) {
	r := nativeRig(t)
	const hub = "version = 1\n[plugin.claude.sp]\nsource = \"github:o/sp\"\nmarketplace = \"mk\"\n"
	h := r.hub(hub, nil)
	if s := oneStep(t, r.plan(h, confighub.Filter{}), "plugin.claude.sp", "claude"); s.Rendering.State != confighub.StateUntrusted || !s.Rendering.Executable {
		t.Fatalf("step %+v", s.Rendering)
	}
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	// The approved source and marketplace reach the install command.
	calls := r.calls()
	if len(calls) != 2 || !slices.Equal(calls[0].Argv, []string{"plugin", "install", "--", "sp", `{"marketplace":"mk","source":"github:o/sp"}`}) ||
		!slices.Equal(calls[1].Argv, []string{"plugin", "enable", "--", "sp"}) {
		t.Fatalf("calls %+v", calls)
	}
	if st := pluginState(r); st["enabled"] != true || st["source"] != "github:o/sp" || st["marketplace"] != "mk" {
		t.Fatalf("state %v", st)
	}
	state := r.fh.path(".claude/plugins/installed_plugins.json")
	if s := oneStep(t, r.plan(r.hub(hub, nil), confighub.Filter{}), "plugin.claude.sp", "claude"); s.Rendering.State != confighub.StateInSync || s.Rendering.Path != state {
		t.Fatalf("after apply %+v", s.Rendering)
	}
	h = r.hub(hub, nil)
	if _, err := confighub.Remove(context.Background(), h, confighub.Ref{Kind: "plugin", Tool: "claude", ID: "sp"}, r.hs); err != nil {
		t.Fatalf("rm: %v", err)
	}
	calls = r.calls()
	if len(calls) != 3 || !slices.Equal(calls[2].Argv, []string{"plugin", "disable", "--", "sp"}) {
		t.Fatalf("calls %+v", calls)
	}
	if st := pluginState(r); st["enabled"] != false {
		t.Fatalf("state %v", st)
	}
	if _, ok := r.inv().GetKey(state, "plugins.sp"); ok {
		t.Fatal("record kept after rm")
	}
}

// A plugin installed from another source than the approved one is never
// taken for the approved plugin: the read-back covers the source.
func TestPluginReadBackCoversSource(t *testing.T) {
	r := nativeRig(t)
	r.hub("version = 1\n[plugin.claude.sp]\nsource = \"github:o/sp\"\n", nil)
	r.mode("other-source")
	res, err := r.apply(confighub.Filter{}, &trustApprover{yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if st := skippedState(res, r.fh.path(".claude/plugins/installed_plugins.json")); st != confighub.StateNativeMismatch {
		t.Fatalf("state %q %+v", st, res)
	}
}

// Undo of an overwrite of a plugin the user had disabled ends disabled,
// as it was, never installed and enabled.
func TestPluginUndoRestoresDisabled(t *testing.T) {
	r := nativeRig(t)
	r.hub("version = 1\n[plugin.claude.sp]\nsource = \"github:o/sp\"\n", nil)
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(r.fh.Bin, "claude"), "plugin", "disable", "--", "sp")
	cmd.Env = []string{"HOME=" + r.fh.Home}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	state := r.fh.path(".claude/plugins/installed_plugins.json")
	res, err := r.apply(confighub.Filter{Overwrite: []string{state}}, &trustApprover{yes: true})
	if err != nil || len(res.Written) != 1 {
		t.Fatalf("overwrite: %v %+v", err, res)
	}
	if st := pluginState(r); st["enabled"] != true {
		t.Fatalf("state %v", st)
	}
	n := len(r.calls())
	if _, err := r.undo(); err != nil {
		t.Fatalf("undo: %v", err)
	}
	for _, c := range r.calls()[n:] {
		if slices.Contains(c.Argv, "enable") {
			t.Fatalf("undo enabled the plugin: %+v", r.calls()[n:])
		}
	}
	if st := pluginState(r); st["enabled"] != false || st["source"] != "github:o/sp" {
		t.Fatalf("state after undo %v", st)
	}
}

func TestNativeReadBackMismatch(t *testing.T) {
	r := nativeRig(t)
	r.hub(mcpHub(`["a"]`), nil)
	r.mode("normalize")
	res, err := r.apply(confighub.Filter{}, &trustApprover{yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if st := skippedState(res, r.claudeState()); st != confighub.StateNativeMismatch {
		t.Fatalf("state %q %+v", st, res)
	}
	if _, ok := r.inv().GetKey(r.claudeState(), "mcpServers.srv1"); ok {
		t.Fatal("a value that is not the desired one was recorded as cairn's")
	}
}

func TestNativeValueCAS(t *testing.T) {
	r := nativeRig(t)
	r.hub(mcpHub(`["a"]`), nil)
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	edit := func(f func(m map[string]any)) {
		b, _ := os.ReadFile(r.claudeState())
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		f(m)
		b, _ = json.Marshal(m)
		if err := os.WriteFile(r.claudeState(), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The tool changes the owned value between plan and apply: skipped.
	p := r.plan(r.hub(mcpHub(`["b"]`), nil), confighub.Filter{})
	edit(func(m map[string]any) { m["mcpServers"].(map[string]any)["srv1"].(map[string]any)["args"] = []any{"z"} })
	n := len(r.calls())
	res, err := confighub.Apply(context.Background(), p, r.hs, &trustApprover{yes: true})
	if err != nil && !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatal(err)
	}
	if st := skippedState(res, r.claudeState()); st != confighub.StateChanged || len(r.calls()) != n {
		t.Fatalf("state %q calls %+v", st, r.calls()[n:])
	}
	// An unrelated key of the tool's file does not block the change.
	edit(func(m map[string]any) { m["mcpServers"].(map[string]any)["srv1"].(map[string]any)["args"] = []any{"a"} })
	p = r.plan(r.hub(mcpHub(`["b"]`), nil), confighub.Filter{})
	edit(func(m map[string]any) { m["numStartups"] = 42 })
	if res, err := confighub.Apply(context.Background(), p, r.hs, &trustApprover{yes: true}); err != nil || len(res.Written) != 1 {
		t.Fatalf("unrelated change blocked: %v %+v", err, res)
	}
}

func TestNativeTimeBudget(t *testing.T) {
	r := nativeRig(t)
	t.Cleanup(confighub.SetNativeBudget(300 * time.Millisecond))
	r.hub("version = 1\n[mcp.srv1]\ntools = [\"claude\"]\ncommand = \"a\"\n[mcp.srv2]\ntools = [\"claude\"]\ncommand = \"b\"\n", nil)
	r.mode("hang")
	start := time.Now()
	res, err := r.apply(confighub.Filter{}, &trustApprover{yes: true})
	if el := time.Since(start); el > 10*time.Second {
		t.Fatalf("took %s", el)
	}
	if err != nil && !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatal(err)
	}
	if n := len(r.calls()); n != 1 {
		t.Fatalf("%d native calls; the second target must be skipped once the budget is spent", n)
	}
	if w := strings.Join(res.Warnings, "\n"); !strings.Contains(w, "time budget") {
		t.Fatalf("warnings %v", res.Warnings)
	}
}

func TestNativeUndoRefusesSecretBeforeValue(t *testing.T) {
	r := nativeRig(t)
	r.hub(mcpHub(`["a"]`), nil)
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	// An op whose before value was not recorded (it held a secret) is
	// refused with that reason, never with "approve it".
	evs := r.events()
	var ops []confighub.Op
	if err := json.Unmarshal(evs[0].Ops, &ops); err != nil {
		t.Fatal(err)
	}
	ops = slices.DeleteFunc(ops, func(op confighub.Op) bool { return op.Native == nil })
	for i := range ops {
		ops[i].BeforeExists, ops[i].BeforeHash = true, "x"
		ops[i].Native.BeforeExists, ops[i].Native.BeforeValue = true, nil
	}
	raw, _ := json.Marshal(ops)
	ev, err := r.hs.AppendOps(confighub.KindApply, "crafted", nil, raw)
	if err != nil {
		t.Fatal(err)
	}
	n := len(r.calls())
	_, err = r.hs.Undo(ev.ID)
	if !errors.Is(err, history.ErrRefused) || !strings.Contains(err.Error(), "held a literal secret") || strings.Contains(err.Error(), "cairn config trust") {
		t.Fatalf("undo: %v", err)
	}
	if len(r.calls()) != n {
		t.Fatal("refused undo ran the tool")
	}
}

func TestNativeRemoveOverwriteRefusesSecret(t *testing.T) {
	r := nativeRig(t)
	secret := "gh" + "p_" + strings.Repeat("Ab1", 12)
	r.hub(mcpHub(`["a"]`), nil)
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(r.claudeState())
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	m["mcpServers"].(map[string]any)["srv1"].(map[string]any)["env"] = map[string]any{"TOKEN": secret}
	b, _ = json.Marshal(m)
	if err := os.WriteFile(r.claudeState(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	// The item leaves the hub; an overwrite would remove the hand edit.
	r.hub("version = 1\n[context.x]\ntools = [\"claude\"]\n", map[string]string{"context/x.md": "x\n"})
	n := len(r.calls())
	res, err := r.apply(confighub.Filter{Overwrite: []string{r.claudeState()}, PruneAll: true}, &trustApprover{yes: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.calls()) != n || r.server("srv1") == nil {
		t.Fatalf("hand edit removed: %+v", r.calls()[n:])
	}
	if w := strings.Join(res.Warnings, "\n"); !strings.Contains(w, "literal secret") || strings.Contains(w, secret) {
		t.Fatalf("warnings %v", res.Warnings)
	}
}

func TestHubRejectsLeadingDash(t *testing.T) {
	e, _ := newFakeHome(t)
	put(t, userHub(e), "hub.toml", "version = 1\n[setting.claude]\n\"-h\" = 1\n")
	if _, ps := confighub.Load(e); len(ps) == 0 {
		t.Fatal("a setting key starting with - was accepted")
	}
	if _, err := confighub.ParseRef("setting.claude.-h"); err == nil {
		t.Fatal("ParseRef accepted a leading -")
	}
}

// A package manager's store path for cairn (Nix: a hash segment the
// redactor reads as random) is cairn's own binary, not a secret: the
// wrapper rendering still goes on argv.
func TestNativeArgvAllowsStorePathOfCairn(t *testing.T) {
	r := nativeRig(t)
	store := "/nix/store/0c7yh1kp5ka5ibz7sb0wl0x0a5ygaqmj-cairn-1.0/bin/cairn"
	t.Cleanup(confighub.SetCairnPathForTest(func() (string, error) { return store, nil }))
	r.hub("version = 1\n[mcp.gh]\ntools = [\"claude\"]\ncommand = \"github-mcp-server\"\nargs = [\"stdio\"]\n"+
		"env = { GITHUB_TOKEN = { env = \"GITHUB_TOKEN\" } }\n", nil)
	res, err := r.apply(confighub.Filter{}, &trustApprover{yes: true})
	if err != nil || len(res.Skipped) != 0 {
		t.Fatalf("apply: %v %+v %v", err, res.Skipped, res.Warnings)
	}
	calls := r.calls()
	if len(calls) != 1 || !strings.Contains(last(calls[0]), store) {
		t.Fatalf("calls %+v", calls)
	}

}
