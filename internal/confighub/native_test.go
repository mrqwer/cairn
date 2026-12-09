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

	"github.com/mrqwer/cairn/internal/agents/testtool"
	"github.com/mrqwer/cairn/internal/confighub"
	"github.com/mrqwer/cairn/internal/history"
	"github.com/mrqwer/cairn/internal/inventory"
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
	if len(calls) != 1 || !slices.Equal(calls[0].Argv[:3], []string{"mcp", "add-json", "srv1"}) ||
		!slices.Equal(calls[0].Argv[4:], []string{"--scope", "user"}) {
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
	if calls[3].Argv[3] != calls[0].Argv[3] {
		t.Fatalf("re-add is not the before value: %q vs %q", calls[3].Argv[3], calls[0].Argv[3])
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
	if v := verbs(calls); !slices.Equal(v, []string{"mcp add-json", "mcp remove", "mcp add-json"}) || calls[2].Argv[3] != calls[0].Argv[3] {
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
	first := r.calls()[len(r.calls())-1].Argv[3]
	r.hub(mcpHub(`["b"]`), nil)
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	n := len(r.calls())
	if _, err := r.undo(); err != nil {
		t.Fatalf("undo of update: %v", err)
	}
	calls := r.calls()[n:]
	if v := verbs(calls); !slices.Equal(v, []string{"mcp remove", "mcp add-json"}) || calls[1].Argv[3] != first {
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

func TestPluginEnableDisable(t *testing.T) {
	r := nativeRig(t)
	const hub = "version = 1\n[plugin.claude.sp]\nsource = \"github:o/sp\"\n"
	h := r.hub(hub, nil)
	if s := oneStep(t, r.plan(h, confighub.Filter{}), "plugin.claude.sp", "claude"); s.Rendering.State != confighub.StateUntrusted || !s.Rendering.Executable {
		t.Fatalf("step %+v", s.Rendering)
	}
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Fatal(err)
	}
	calls := r.calls()
	if len(calls) != 2 || !slices.Equal(calls[0].Argv, []string{"plugin", "install", "sp"}) || !slices.Equal(calls[1].Argv, []string{"plugin", "enable", "sp"}) {
		t.Fatalf("calls %+v", calls)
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
	if len(calls) != 3 || !slices.Equal(calls[2].Argv, []string{"plugin", "disable", "sp"}) {
		t.Fatalf("calls %+v", calls)
	}
	b, _ := os.ReadFile(state)
	if !strings.Contains(string(b), `"enabled":false`) && !strings.Contains(string(b), `"enabled": false`) {
		t.Fatalf("state %s", b)
	}
	if _, ok := r.inv().GetKey(state, "plugins.sp"); ok {
		t.Fatal("record kept after rm")
	}
}
