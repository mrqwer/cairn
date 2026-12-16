package confighub_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
)

const hookHub = `version = 1
[hook.claude.notify]
event = "Notification"
command = ["notify-send", "claude needs you"]
`

const hookSettings = `{
  "model": "opus",
  "hooks": {
    "Notification": [
      {"matcher": "Edit", "hooks": [{"type": "command", "command": "user-before"}]}
    ]
  }
}
`

// hookElems is the Notification array of settings.json.
func hookElems(t *testing.T, r *rig) []map[string]any {
	t.Helper()
	var doc struct {
		Hooks map[string][]map[string]any `json:"hooks"`
	}
	if err := json.Unmarshal([]byte(readS(t, r.claudeJSON())), &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Hooks["Notification"]
}

func hookCommand(el map[string]any) string {
	hs, _ := el["hooks"].([]any)
	if len(hs) == 0 {
		return ""
	}
	h, _ := hs[0].(map[string]any)
	c, _ := h["command"].(string)
	return c
}

func commands(t *testing.T, r *rig) []string {
	var out []string
	for _, el := range hookElems(t, r) {
		out = append(out, hookCommand(el))
	}
	return out
}

func (r *rig) applyTrusting(f confighub.Filter) confighub.Result {
	r.t.Helper()
	res, err := r.apply(f, &trustApprover{yes: true})
	if err != nil {
		r.t.Fatal(err)
	}
	return res
}

func TestClaudeHookElementByValueHash(t *testing.T) {
	r := trustRig(t)
	r.write(r.claudeJSON(), hookSettings)
	r.hub(hookHub, nil)
	r.applyTrusting(confighub.Filter{})
	if got := commands(t, r); strings.Join(got, "|") != "user-before|notify-send 'claude needs you'" {
		t.Fatalf("after first apply: %v", got)
	}
	// The user reorders: ours first, theirs after, one more of theirs.
	r.write(r.claudeJSON(), `{
  "model": "opus",
  "hooks": {
    "Notification": [
      {"matcher": "", "hooks": [{"type": "command", "command": "notify-send 'claude needs you'"}]},
      {"matcher": "Edit", "hooks": [{"type": "command", "command": "user-before"}]},
      {"matcher": "Edit", "hooks": [{"type": "command", "command": "user-after"}]}
    ]
  }
}
`)
	h, _ := confighub.Load(r.loadedEnv())
	if s := oneStep(t, r.plan(h, confighub.Filter{}), "hook.claude.notify", "claude"); s.Rendering.State != confighub.StateInSync {
		t.Fatalf("reordered: %+v", s.Rendering)
	}
	// The hub changes the command: ours is replaced in place.
	r.hub(strings.Replace(hookHub, `"claude needs you"`, `"claude is waiting"`, 1), nil)
	r.applyTrusting(confighub.Filter{})
	if got := commands(t, r); strings.Join(got, "|") != "notify-send 'claude is waiting'|user-before|user-after" {
		t.Fatalf("after change: %v", got)
	}
	if !strings.Contains(readS(t, r.claudeJSON()), `{"matcher": "Edit", "hooks": [{"type": "command", "command": "user-after"}]}`) {
		t.Fatalf("user element bytes changed:\n%s", readS(t, r.claudeJSON()))
	}
	// The item leaves the hub: ours is removed, theirs stay.
	r.hub("version = 1\n[setting.claude]\nmodel = \"opus\"\n", nil)
	r.applyTrusting(confighub.Filter{PruneAll: true})
	if got := commands(t, r); strings.Join(got, "|") != "user-before|user-after" {
		t.Fatalf("after removal: %v\n%s", got, readS(t, r.claudeJSON()))
	}
	// Undo brings ours back.
	if _, err := r.undo(); err != nil {
		t.Fatal(err)
	}
	if got := commands(t, r); len(got) != 3 || !strings.Contains(strings.Join(got, "|"), "claude is waiting") {
		t.Fatalf("after undo: %v", got)
	}
}

// A hand edit of cairn's element after the hub changed the matcher is
// found by the matcher cairn wrote: edited, and --overwrite replaces it in
// place instead of appending a second copy.
func TestHookMatcherChangeAndHandEditNeverDuplicates(t *testing.T) {
	r := trustRig(t)
	r.write(r.claudeJSON(), hookSettings)
	r.hub(hookHub, nil)
	r.applyTrusting(confighub.Filter{})
	edited := strings.Replace(readS(t, r.claudeJSON()), "claude needs you", "my own words", 1)
	r.write(r.claudeJSON(), edited)
	r.hub(strings.Replace(hookHub, "event = \"Notification\"\n", "event = \"Notification\"\nmatcher = \"Bash\"\n", 1), nil)
	h, _ := confighub.Load(r.loadedEnv())
	s := oneStep(t, r.plan(h, confighub.Filter{}), "hook.claude.notify", "claude")
	if s.Rendering.State != confighub.StateEdited {
		t.Fatalf("state %+v", s.Rendering)
	}
	res, _ := r.apply(confighub.Filter{}, &trustApprover{yes: true})
	if len(res.Written) != 0 || readS(t, r.claudeJSON()) != edited {
		t.Fatalf("edited element written without --overwrite: %+v", res)
	}
	r.applyTrusting(confighub.Filter{Overwrite: []string{r.claudeJSON()}})
	els := hookElems(t, r)
	if len(els) != 2 || els[1]["matcher"] != "Bash" || hookCommand(els[1]) != "notify-send 'claude needs you'" {
		t.Fatalf("after overwrite: %v", els)
	}
	// The hand edit was never approved: undo refuses to put an executable
	// edit back (spec 12) and says how to go on.
	after := readS(t, r.claudeJSON())
	if _, err := r.undo(); err == nil || !strings.Contains(err.Error(), "not approved now") {
		t.Fatalf("undo: %v", err)
	}
	if got := readS(t, r.claudeJSON()); got != after {
		t.Fatalf("after undo:\n%s", got)
	}
}

// Several elements could be cairn's: nothing is overwritten.
func TestHookSeveralCandidatesOverwriteNothing(t *testing.T) {
	r := trustRig(t)
	r.write(r.claudeJSON(), hookSettings)
	r.hub(hookHub, nil)
	r.applyTrusting(confighub.Filter{})
	edited := strings.Replace(readS(t, r.claudeJSON()), "claude needs you", "edited", 1)
	edited = strings.Replace(edited, `"matcher": "Edit"`, `"matcher": ""`, 1)
	r.write(r.claudeJSON(), edited)
	h, _ := confighub.Load(r.loadedEnv())
	if s := oneStep(t, r.plan(h, confighub.Filter{}), "hook.claude.notify", "claude"); s.Rendering.State != confighub.StateEdited ||
		!strings.Contains(s.Rendering.Fix, "adopt") {
		t.Fatalf("state %+v", s.Rendering)
	}
	res, err := r.apply(confighub.Filter{Overwrite: []string{r.claudeJSON()}}, &trustApprover{yes: true})
	if err != nil && len(res.Written) != 0 {
		t.Fatal(err)
	}
	if got := readS(t, r.claudeJSON()); got != edited {
		t.Fatalf("overwritten:\n%s", got)
	}
}

func TestHookUndoAfterToolChangedUnrelatedKey(t *testing.T) {
	r := trustRig(t)
	r.write(r.claudeJSON(), hookSettings)
	r.hub(hookHub, nil)
	r.applyTrusting(confighub.Filter{})
	r.write(r.claudeJSON(), strings.Replace(readS(t, r.claudeJSON()), `"opus"`, `"sonnet"`, 1))
	if _, err := r.undo(); err != nil {
		t.Fatal(err)
	}
	got := readS(t, r.claudeJSON())
	if strings.Contains(got, "notify-send") || !strings.Contains(got, `"sonnet"`) || !strings.Contains(got, "user-before") {
		t.Fatalf("after undo:\n%s", got)
	}
}

func TestHookCreatesSettingsAndUndoRemovesIt(t *testing.T) {
	r := trustRig(t)
	r.hub(hookHub, nil)
	r.applyTrusting(confighub.Filter{})
	if got := commands(t, r); len(got) != 1 {
		t.Fatalf("%v", got)
	}
	if _, err := r.undo(); err != nil {
		t.Fatal(err)
	}
	if exists(r.claudeJSON()) {
		t.Fatalf("settings.json left: %s", readS(t, r.claudeJSON()))
	}
}

func TestHookCodexUnsupportedAgyDisabled(t *testing.T) {
	r := trustRig(t)
	h := r.hub(`version = 1
[hook.codex.n]
event = "Stop"
command = ["true"]
[hook.agy.n]
event = "Stop"
command = ["true"]
`, nil)
	p := r.plan(h, confighub.Filter{})
	for _, tool := range []string{"codex", "agy"} {
		ref := "hook." + tool + ".n"
		if s := oneStep(t, p, ref, tool); s.Rendering.State != confighub.StateUnsupported {
			t.Fatalf("%s: %+v", ref, s.Rendering)
		}
	}
	if _, err := confighub.Apply(context.Background(), p, r.hs, &trustApprover{yes: true}); err == nil {
		t.Fatal("apply wrote something")
	}
}
