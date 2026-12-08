package confighub_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/confighub"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/history"
	"github.com/mrqwer/cairn/internal/inventory"
)

// rig is a fake home with a hub, a history store wired the way the CLI
// wires it (tool and hub bases for config.* only, the per-target path
// check, the per-entry undo hook, the confighub lock) and helpers.
type rig struct {
	t  *testing.T
	e  confighub.Env
	fh *fakeHome
	hs history.Store
}

const rigHub = `version = 1
# my hub
[context.base]
tools = ["claude"]

[rule.style]
tools = ["agy"]

[skill.demo]
tools = ["claude"]
`

var rigFiles = map[string]string{
	"context/base.md":         "Base v1\n",
	"rules/style.md":          "Style v1\n",
	"skills/demo/SKILL.md":    "---\nname: demo\ndescription: d\n---\nDemo body\n",
	"skills/demo/ref/note.md": "Note body\n",
}

func newRig(t *testing.T) *rig {
	t.Helper()
	e, fh := newFakeHome(t)
	r := &rig{t: t, e: e, fh: fh}
	descs := func() []confighub.Descriptor { ds, _ := confighub.LoadDescriptors(r.e); return ds }
	r.hs = history.Store{
		Root: fsx.Root{},
		Path: filepath.Join(e.XDG.State, "history.jsonl"),
		KindRoots: map[string]history.RootsFunc{"config.": func() ([]string, error) {
			return append(confighub.HistoryBases(r.e, descs()), confighub.HubDirs(r.e)...), nil
		}},
		KindGuards: map[string]history.GuardFunc{"config.": func() func(string) error {
			ds := descs()
			return func(p string) error { return confighub.CheckUndoPath(r.e, ds, p) }
		}},
		RestoreChecks: map[string]func(history.Event) error{"config.": func(ev history.Event) error {
			return confighub.RestoreCheck(r.e, descs())(ev)
		}},
		Lock: confighub.WriterLock(e.XDG, time.Second),
		UndoHooks: map[string]history.UndoHook{"config.": func(ev history.Event, cur func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
			return confighub.UndoHook(r.e, descs())(ev, cur)
		}},
	}
	return r
}

func (r *rig) hub(hubTOML string, files map[string]string) confighub.Hub {
	r.t.Helper()
	return loadHubT(r.t, r.e, hubTOML, files)
}

func (r *rig) plan(h confighub.Hub, f confighub.Filter) confighub.Plan {
	r.t.Helper()
	return buildPlan(r.t, h, f)
}

// apply builds the plan of the hub on disk and applies it.
func (r *rig) apply(f confighub.Filter, a confighub.Approver) (confighub.Result, error) {
	r.t.Helper()
	h, ps := confighub.Load(r.loadedEnv())
	if len(ps) != 0 {
		r.t.Fatalf("hub problems:\n%s", problems(ps))
	}
	return confighub.Apply(context.Background(), r.plan(h, f), r.hs, a)
}

func (r *rig) loadedEnv() confighub.Env {
	e := r.e
	e.KnownTool = confighub.KnownTools(loadDescs(r.t, e))
	return e
}

func (r *rig) claudeMD() string { return r.fh.path(".claude/CLAUDE.md") }
func (r *rig) ruleFile() string { return r.fh.path(".gemini/config/rules/style.md") }
func (r *rig) skillDir() string { return r.fh.path(".claude/skills/demo") }
func (r *rig) managed() string  { return filepath.Join(r.e.XDG.State, "confighub", "managed.json") }

func (r *rig) inv() *inventory.Inventory {
	r.t.Helper()
	inv, err := inventory.Load(fsx.Root{}, r.managed())
	if err != nil {
		r.t.Fatal(err)
	}
	return inv
}

func (r *rig) events() []history.Event {
	r.t.Helper()
	evs, err := r.hs.List(0)
	if err != nil {
		r.t.Fatal(err)
	}
	return evs
}

func readS(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// approver answers every confirmation with yes (or no) and records them.
type approver struct {
	yes    bool
	asked  []string
	during func()
}

func (a *approver) Trust(context.Context, confighub.Step, string) (bool, error) { return false, nil }

func (a *approver) Confirm(_ context.Context, q string) (bool, error) {
	a.asked = append(a.asked, q)
	if a.during != nil {
		a.during()
	}
	return a.yes, nil
}

func states(rs []confighub.Rendering) map[string]string {
	out := map[string]string{}
	for _, r := range rs {
		out[r.Path] = r.State
	}
	return out
}

func TestApplyTwiceSecondIsErrUnchanged(t *testing.T) {
	r := newRig(t)
	r.hub(rigHub, rigFiles)
	res, err := r.apply(confighub.Filter{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Written) != 3 || len(r.events()) != 1 {
		t.Fatalf("written %v events %d", res.Written, len(r.events()))
	}
	st, err := os.Stat(r.managed())
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	_, err = r.apply(confighub.Filter{}, nil)
	if !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatalf("second apply: %v", err)
	}
	if len(r.events()) != 1 {
		t.Fatal("second event recorded")
	}
	st2, err := os.Stat(r.managed())
	if err != nil || !st2.ModTime().Equal(st.ModTime()) {
		t.Fatalf("managed.json touched: %v", err)
	}
}

func TestApplyOneEventSnapshotsAndOps(t *testing.T) {
	r := newRig(t)
	r.hub(rigHub, rigFiles)
	res, err := r.apply(confighub.Filter{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	evs := r.events()
	if len(evs) != 1 || evs[0].Kind != "config.apply" || res.Event.ID != evs[0].ID {
		t.Fatalf("events %+v", evs)
	}
	ev := evs[0]
	byPath := map[string]history.FileChange{}
	for _, f := range ev.Files {
		byPath[f.Path] = f
	}
	for _, p := range []string{r.claudeMD(), r.ruleFile(), filepath.Join(r.skillDir(), "SKILL.md"), filepath.Join(r.skillDir(), "ref", "note.md")} {
		f, ok := byPath[p]
		if !ok || f.BeforeExists || !f.AfterExists || string(f.After) != readS(t, p) {
			t.Fatalf("snapshot of %s: %+v", p, f)
		}
	}
	if len(ev.Files) != 4 {
		t.Fatalf("files %d", len(ev.Files))
	}
	var ops []confighub.Op
	if err := json.Unmarshal(ev.Ops, &ops); err != nil || len(ops) != 3 {
		t.Fatalf("ops %s: %v", ev.Ops, err)
	}
	own := map[string]string{}
	for _, o := range ops {
		own[o.Path] = o.Ownership
		if o.BeforeExists || !o.AfterExists || o.AfterHash == "" || o.BeforeHash != "" {
			t.Fatalf("op %+v", o)
		}
	}
	if own[r.claudeMD()] != "block" || own[r.ruleFile()] != "file" || own[r.skillDir()] != "dir" {
		t.Fatalf("ownership %v", own)
	}
	for _, p := range []string{r.hs.Path, r.managed()} {
		st, err := os.Stat(p)
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode: %v %v", p, st.Mode(), err)
		}
	}
	inv := r.inv()
	blk, ok := inv.GetKey(r.claudeMD(), "")
	if !ok || blk.Class != inventory.HubBlock || blk.Sep != "v1::" || !blk.Created || blk.Policy != "user:context.base@claude" {
		t.Fatalf("block record %+v", blk)
	}
	dir, ok := inv.GetKey(r.skillDir(), "")
	if !ok || dir.Class != inventory.HubFile || dir.Policy != "user:skill.demo@claude" {
		t.Fatalf("dir record %+v", dir)
	}
	p := r.plan(r.hub(rigHub, rigFiles), confighub.Filter{})
	for _, s := range p.Steps {
		if s.Rendering.State != confighub.StateInSync && s.Rendering.State != confighub.StateUnsupported {
			t.Fatalf("after apply: %s", dumpSteps(p))
		}
	}
}

// Review Focus 4: ops carry targets and hashes, never a rendered value.
func TestOpsCarryHashesOnly(t *testing.T) {
	r := newRig(t)
	token := "gh" + "p_" + strings.Repeat("Ab1", 12)
	files := map[string]string{}
	for k, v := range rigFiles {
		files[k] = v
	}
	files["context/base.md"] = "Base v1\nexport GITHUB_TOKEN=" + token + "\n"
	r.hub(rigHub, files)
	res, err := r.apply(confighub.Filter{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(res.Event.Ops))
	dec.DisallowUnknownFields()
	var ops []confighub.Op
	if err := dec.Decode(&ops); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, v := range files {
		for _, l := range strings.Split(v, "\n") {
			if len(l) > 3 && !strings.HasPrefix(l, "---") {
				lines = append(lines, l)
			}
		}
	}
	for _, l := range append(lines, token) {
		if bytes.Contains(res.Event.Ops, []byte(l)) {
			t.Fatalf("ops contain %q: %s", l, res.Event.Ops)
		}
	}
}

// Review Focus 2: another writer between the plan and the write keeps its
// bytes; the other targets are written and the skip is in the result.
func TestApplyCASKeepsConcurrentWriterBytes(t *testing.T) {
	r := newRig(t)
	r.hub(rigHub, rigFiles)
	defer confighub.SetBeforeWrite(func(p string) {
		if p == r.ruleFile() {
			writeFile(t, p, "writer\n")
		}
	})()
	res, err := r.apply(confighub.Filter{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if readS(t, r.ruleFile()) != "writer\n" {
		t.Fatal("writer's bytes lost")
	}
	if states(res.Skipped)[r.ruleFile()] != confighub.StateChanged {
		t.Fatalf("skipped %+v", res.Skipped)
	}
	if !exists(r.claudeMD()) || !exists(filepath.Join(r.skillDir(), "SKILL.md")) || len(res.Written) != 2 {
		t.Fatalf("others not written: %+v", res.Written)
	}
	for _, f := range res.Event.Files {
		if f.Path == r.ruleFile() {
			t.Fatal("skipped file in the event")
		}
	}
	if _, ok := r.inv().GetKey(r.ruleFile(), ""); ok {
		t.Fatal("skipped file owned")
	}
}

func TestApplyCrashBeforeRenameKeepsOldBytes(t *testing.T) {
	r := newRig(t)
	r.hub(rigHub, rigFiles)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	old := readS(t, r.claudeMD())
	files := map[string]string{"context/base.md": "Base v2\n", "rules/style.md": "Style v2\n"}
	r.hub(rigHub, files)
	defer confighub.SetRenameFail(r.claudeMD())()
	res, err := r.apply(confighub.Filter{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if readS(t, r.claudeMD()) != old {
		t.Fatal("old bytes lost")
	}
	if _, ok := states(res.Skipped)[r.claudeMD()]; !ok || !strings.Contains(readS(t, r.ruleFile()), "Style v2") {
		t.Fatalf("skipped %+v", res.Skipped)
	}
	ents, _ := os.ReadDir(filepath.Dir(r.claudeMD()))
	for _, e := range ents {
		if strings.Contains(e.Name(), ".tmp") {
			t.Fatalf("temp left: %s", e.Name())
		}
	}
	for _, f := range res.Event.Files {
		if f.Path == r.claudeMD() {
			t.Fatal("failed file in the event")
		}
	}
	if s := oneStep(t, r.plan(r.hub(rigHub, files), confighub.Filter{}), "context.base", "claude"); s.Rendering.State != confighub.StatePending {
		t.Fatalf("state after failed write: %s", s.Rendering.State)
	}
}

// Review Focus 2: an interrupt during the first target lets it finish; the
// rest does not start and the event names only what was written.
func TestApplyInterruptFinishesCurrentTarget(t *testing.T) {
	r := newRig(t)
	r.hub(rigHub, rigFiles)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := ""
	defer confighub.SetBeforeWrite(func(p string) {
		if first == "" {
			first = p
			cancel()
		}
	})()
	h, _ := confighub.Load(r.loadedEnv())
	res, err := confighub.Apply(ctx, r.plan(h, confighub.Filter{}), r.hs, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Interrupted || first != r.claudeMD() || !exists(r.claudeMD()) {
		t.Fatalf("interrupted %v first %s", res.Interrupted, first)
	}
	if exists(r.ruleFile()) || exists(r.skillDir()) {
		t.Fatal("later targets started")
	}
	if len(res.Event.Files) != 1 || res.Event.Files[0].Path != r.claudeMD() {
		t.Fatalf("event files %+v", res.Event.Files)
	}
}

// Review Focus 3: markers copied from another machine never make a block
// cairn's.
func TestMarkerWithoutInventoryIsConflict(t *testing.T) {
	r := newRig(t)
	r.hub(rigHub, rigFiles)
	copied := "Mine.\n\n" + strings.Replace(block1, "Base v1", "From another machine", 1)
	writeFile(t, r.claudeMD(), copied)
	res, err := r.apply(confighub.Filter{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if readS(t, r.claudeMD()) != copied {
		t.Fatal("copied block overwritten")
	}
	if states(res.Skipped)[r.claudeMD()] != confighub.StateConflict {
		t.Fatalf("skipped %+v", res.Skipped)
	}
}

// Review Focus 3: apply, hand edit, apply skips edited, --overwrite, undo:
// the hand edit is back byte for byte.
func TestHandEditSkipOverwriteUndoRestoresHandEdit(t *testing.T) {
	r := newRig(t)
	r.hub(rigHub, rigFiles)
	writeFile(t, r.claudeMD(), "Mine.\r\n")
	if _, err := r.apply(confighub.Filter{}, &approver{yes: true}); err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(readS(t, r.claudeMD()), "Base v1", "Base mine", 1) + "Tail.\r\n"
	writeFile(t, r.claudeMD(), edited)
	res, err := r.apply(confighub.Filter{}, nil)
	if !errors.Is(err, confighub.ErrUnchanged) || states(res.Skipped)[r.claudeMD()] != confighub.StateEdited {
		t.Fatalf("edited: %v %+v", err, res.Skipped)
	}
	if readS(t, r.claudeMD()) != edited {
		t.Fatal("hand edit overwritten without --overwrite")
	}
	res, err = r.apply(confighub.Filter{Overwrite: []string{r.claudeMD()}}, nil)
	if err != nil || len(res.Written) != 1 {
		t.Fatalf("overwrite: %v %+v", err, res)
	}
	if got := readS(t, r.claudeMD()); strings.Contains(got, "Base mine") || !strings.HasSuffix(got, "Tail.\r\n") {
		t.Fatalf("overwrite result %q", got)
	}
	if _, err := r.hs.Undo(res.Event.ID); err != nil {
		t.Fatal(err)
	}
	if readS(t, r.claudeMD()) != edited {
		t.Fatalf("undo: %q want %q", readS(t, r.claudeMD()), edited)
	}
	if s := oneStep(t, r.plan(r.hub(rigHub, rigFiles), confighub.Filter{}), "context.base", "claude"); s.Rendering.State != confighub.StateEdited {
		t.Fatalf("after undo: %s", s.Rendering.State)
	}
}

func TestFirstAppendToHandWrittenFileAsksOnce(t *testing.T) {
	const twoCtx = rigHub + "[context.more]\ntools = [\"claude\"]\n"
	files := map[string]string{"context/more.md": "More\n"}
	for k, v := range rigFiles {
		files[k] = v
	}
	r := newRig(t)
	r.hub(twoCtx, files)
	writeFile(t, r.claudeMD(), "Mine.\n")
	no := &approver{}
	res, err := r.apply(confighub.Filter{}, no)
	if err != nil || len(no.asked) != 1 || !strings.Contains(no.asked[0], r.claudeMD()) {
		t.Fatalf("asked %v: %v", no.asked, err)
	}
	if readS(t, r.claudeMD()) != "Mine.\n" || states(res.Skipped)[r.claudeMD()] == "" {
		t.Fatalf("declined but written: %+v", res.Skipped)
	}
	if _, err := r.apply(confighub.Filter{}, nil); !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatalf("non-interactive: %v", err)
	}
	if readS(t, r.claudeMD()) != "Mine.\n" {
		t.Fatal("written without a confirmation")
	}
	yes := &approver{yes: true}
	if _, err := r.apply(confighub.Filter{}, yes); err != nil || len(yes.asked) != 1 {
		t.Fatalf("asked %v: %v", yes.asked, err)
	}
	got := readS(t, r.claudeMD())
	if !strings.HasPrefix(got, "Mine.\n\n"+confighub.BeginMarker) {
		t.Fatalf("appended %q", got)
	}
	rec, _ := r.inv().GetKey(r.claudeMD(), "")
	if rec.Sep != "v1:n:" || rec.Created || rec.Policy != "user:context.base@claude user:context.more@claude" {
		t.Fatalf("record %+v", rec)
	}
	files["context/more.md"] = "More v2\n"
	r.hub(twoCtx, files)
	again := &approver{yes: true}
	if _, err := r.apply(confighub.Filter{}, again); err != nil || len(again.asked) != 0 {
		t.Fatalf("asked again %v: %v", again.asked, err)
	}
	if rec2, _ := r.inv().GetKey(r.claudeMD(), ""); rec2.Sep != "v1:n:" {
		t.Fatalf("separator lost on replace: %+v", rec2)
	}
}

// Review Focus 5: a read-only target is skipped and never chmod-ed.
func TestReadOnlyTargetSkippedNeverChmod(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permissions")
	}
	r := newRig(t)
	r.hub(rigHub, rigFiles)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(r.ruleFile(), 0o444); err != nil {
		t.Fatal(err)
	}
	old := readS(t, r.ruleFile())
	r.hub(rigHub, map[string]string{"rules/style.md": "Style v2\n"})
	res, err := r.apply(confighub.Filter{}, nil)
	if !errors.Is(err, confighub.ErrUnchanged) || states(res.Skipped)[r.ruleFile()] != confighub.StateReadOnly {
		t.Fatalf("%v %+v", err, res.Skipped)
	}
	st, _ := os.Stat(r.ruleFile())
	if st.Mode().Perm() != 0o444 || readS(t, r.ruleFile()) != old {
		t.Fatalf("mode %v", st.Mode())
	}
}

func TestLockNotHeldDuringConfirm(t *testing.T) {
	r := newRig(t)
	r.hub(rigHub, rigFiles)
	writeFile(t, r.claudeMD(), "Mine.\n")
	checked := false
	a := &approver{yes: true, during: func() {
		release, err := confighub.WriterLock(r.e.XDG, 0)()
		if err != nil {
			t.Errorf("lock held while asking: %v", err)
			return
		}
		release()
		checked = true
	}}
	if _, err := r.apply(confighub.Filter{}, a); err != nil || !checked {
		t.Fatalf("%v checked=%v", err, checked)
	}
}

func TestSkillDirLimits(t *testing.T) {
	r := newRig(t)
	files := map[string]string{
		"skills/many/SKILL.md": "---\nname: many\ndescription: d\n---\nx\n",
		"skills/big/SKILL.md":  "---\nname: big\ndescription: d\n---\nx\n",
		"skills/big/blob.bin":  strings.Repeat("a", 4<<20),
	}
	for i := range 200 {
		files[fmt.Sprintf("skills/many/f%03d.md", i)] = "x\n"
	}
	h := r.hub("version = 1\n[skill.many]\ntools = [\"claude\"]\n[skill.big]\ntools = [\"claude\"]\n", files)
	p := r.plan(h, confighub.Filter{})
	for _, ref := range []string{"skill.many", "skill.big"} {
		if s := oneStep(t, p, ref, "claude"); s.Action != confighub.ActionSkip {
			t.Fatalf("%s: %s", ref, dumpSteps(p))
		}
	}
	reasons := 0
	for _, sk := range p.Skipped {
		if strings.Contains(sk.Reason, "limits") {
			reasons++
		}
	}
	if reasons != 2 {
		t.Fatalf("reasons:\n%s", dumpSteps(p))
	}
	if _, err := confighub.Apply(context.Background(), p, r.hs, nil); !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatal(err)
	}
	if exists(r.fh.path(".claude/skills/many")) || exists(r.fh.path(".claude/skills/big")) {
		t.Fatal("over-limit skill written")
	}
}

// A corrupt ownership inventory refuses apply: nothing is written.
func TestApplyRefusesCorruptInventory(t *testing.T) {
	r := newRig(t)
	h := r.hub(rigHub, rigFiles)
	put(t, filepath.Join(r.e.XDG.State, "confighub"), "managed.json", "{not json")
	p, err := confighub.BuildPlan(context.Background(), h, confighub.Filter{})
	if !errors.Is(err, confighub.ErrInventoryCorrupt) {
		t.Fatal(err)
	}
	if _, err := confighub.Apply(context.Background(), p, r.hs, nil); !errors.Is(err, confighub.ErrInventoryCorrupt) {
		t.Fatalf("apply: %v", err)
	}
	if exists(r.claudeMD()) || exists(r.ruleFile()) || len(r.events()) != 0 {
		t.Fatal("written")
	}
}

// The recorded separator makes removing an appended block exact.
func TestRemovedBlockGivesFileBackExactly(t *testing.T) {
	for _, orig := range []string{"Mine.", "Mine.\n", "Mine.\r\n\r\n", "\xef\xbb\xbfMine.\r\n"} {
		r := newRig(t)
		r.hub(rigHub, rigFiles)
		writeFile(t, r.claudeMD(), orig)
		if _, err := r.apply(confighub.Filter{}, &approver{yes: true}); err != nil {
			t.Fatal(err)
		}
		r.hub("version = 1\n[rule.style]\ntools = [\"agy\"]\n[skill.demo]\ntools = [\"claude\"]\n", nil)
		if _, err := r.apply(confighub.Filter{}, nil); err != nil {
			t.Fatal(err)
		}
		if got := readS(t, r.claudeMD()); got != orig {
			t.Fatalf("%q: got %q", orig, got)
		}
	}
}
