package confighub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/confighub/mdblock"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

var (
	// ErrUnchanged is returned by Apply (with the result of what was
	// skipped) when there is nothing to write: no event is recorded and
	// managed.json is not touched.
	ErrUnchanged = errors.New("nothing to apply")
	// ErrChanged is why a target is skipped when its bytes changed between
	// the plan and the write (compare-and-swap).
	ErrChanged = errors.New("changed since read; run again")
	// ErrHubMissing is returned by BuildPlan when the user layer's hub.toml
	// is gone while the inventory records output of cairn's: without the
	// hub nothing may be planned, least of all every output's removal.
	ErrHubMissing = errors.New("hub.toml is missing but cairn manages output; run cairn config init or cairn config release")
	// ErrHubInvalid is returned by Apply and Remove for a hub that did not
	// load cleanly (Hub.Broken): its items are not the whole truth.
	ErrHubInvalid = errors.New("the hub has errors; fix them first (cairn config validate)")
	// ErrMassRemoval is returned by Apply when the plan would remove the
	// output of every managed item, or of more than half, at once and
	// Filter.PruneAll was not given.
	ErrMassRemoval = errors.New("refusing a mass removal")
)

// History event kinds of the config hub.
const (
	KindApply   = "config.apply"
	KindRm      = "config.rm"
	KindRelease = "config.release"
)

// Ownership values of an Op beyond the target ownership modes: "dir" is a
// skill directory (one file record), "hub" a hub.toml edited by rm,
// "release" an ownership record dropped with the files untouched.
const (
	OwnDir     = "dir"
	OwnHub     = "hub"
	OwnRelease = "release"
)

// Approver answers what apply must ask a human. A nil Approver is
// non-interactive: nothing is approved and every confirmation is no.
type Approver interface {
	Trust(ctx context.Context, s Step, shown string) (bool, error)
	Confirm(ctx context.Context, question string) (bool, error)
}

// Op is one target an event changed, as recorded in its ops: the target,
// the hashes of the owned value before and after (never a value) and the
// ownership record before and after, so undo can put the record back.
type Op struct {
	Item         string    `json:"item"`
	Tool         string    `json:"tool"`
	Path         string    `json:"path"`
	Key          string    `json:"key,omitempty"`
	Ownership    string    `json:"ownership"`
	BeforeHash   string    `json:"before_hash,omitempty"`
	AfterHash    string    `json:"after_hash,omitempty"`
	BeforeExists bool      `json:"before_exists"`
	AfterExists  bool      `json:"after_exists"`
	InvBefore    *OpRecord `json:"inv_before,omitempty"`
	InvAfter     *OpRecord `json:"inv_after,omitempty"`
	// Native is set on an op of a native target: what undo runs the
	// tool's commands with.
	Native *NativeOp `json:"native,omitempty"`
}

// OpRecord is an ownership record (inventory entry) as an op keeps it:
// class, item key, hash and the block separator; nothing else.
type OpRecord struct {
	Class   string `json:"class"`
	Policy  string `json:"policy,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
	Sep     string `json:"sep,omitempty"`
	Created bool   `json:"created,omitempty"`
}

// Result is what Apply, Remove and Release did: the recorded event (zero
// when none), the renderings written and skipped (with the state that
// skipped them), warnings, and whether an interrupt stopped the run.
type Result struct {
	Event       history.Event
	Written     []Rendering
	Skipped     []Rendering
	Warnings    []string
	Interrupted bool
	// Removed and Released are the written renderings (also in Written)
	// that were deleted or only released rather than written.
	Removed, Released []Rendering
}

// SetApplyLockWaitForTest is a test seam: only _test.go files may call
// it (a test binary re-run as cairn included). It shortens how long apply
// waits for the confighub lock; it returns a restore func.
func SetApplyLockWaitForTest(d time.Duration) (restore func()) {
	old := applyLockWait
	applyLockWait = d
	return func() { applyLockWait = old }
}

// Test seams.
var (
	applyLockWait = 30 * time.Second
	beforeWrite   func(path string)
	writeAtomic   = func(base, rel string, data []byte) error {
		return fsx.Root{}.WriteAtomicBeneath(base, rel, data, 0o644)
	}
	createExclusive = func(base, rel string, data []byte) error {
		return fsx.Root{}.CreateExclusiveBeneath(base, rel, data, 0o644)
	}
)

// written is one file a run changed, for the rollback when the history
// event cannot be recorded: top is the skill directory (relative to base)
// it lies in, removed when emptied and topNew.
type written struct {
	base, rel string
	fc        history.FileChange
	top       string
	topNew    bool
}

// group is every step of one target (path and key) apply handles together.
type group struct {
	path, key string
	own       string // file, block, dir or release
	action    string // write, remove or release
	r         Resolved
	steps     []Step
	cur       FileState
	curHash   string
	desired   Desired
	orphan    *inventory.Entry
}

// itemKey is the ownership record's item key "<layer>:<ref>@<tool>".
func itemKey(s Step) string {
	return s.Item.LayerKey() + ":" + s.Item.Ref.String() + "@" + s.Rendering.Tool
}

func (g *group) policy() string {
	if g.orphan != nil {
		return g.orphan.Policy
	}
	var keys []string
	for _, s := range g.steps {
		keys = append(keys, itemKey(s))
	}
	sort.Strings(keys)
	return strings.Join(slices.Compact(keys), " ")
}

func (g *group) tools() string {
	var ts []string
	for _, s := range g.steps {
		ts = append(ts, s.Rendering.Tool)
	}
	sort.Strings(ts)
	return strings.Join(slices.Compact(ts), " ")
}

// reportable reports whether a skipped rendering is worth an exit status:
// everything but in-sync, a disabled or missing target and a tool that is
// not set up.
func reportable(state string) bool {
	switch state {
	case StateInSync, StateUnsupported, StateBaseMissing, StateReleased, "":
		return false
	}
	return true
}

func (res *Result) warn(msg string) {
	if msg != "" && !slices.Contains(res.Warnings, msg) {
		res.Warnings = append(res.Warnings, msg)
	}
}

func (res *Result) skip(g *group, state string) {
	for _, s := range g.steps {
		rd := s.Rendering
		rd.State = state
		res.Skipped = append(res.Skipped, rd)
	}
}

// groupSteps collects the steps apply writes, one group per target, in
// plan order (orphans first); the others go to the result as skipped
// when their state is worth reporting.
func groupSteps(steps []Step, res *Result) []*group {
	byKey := map[string]*group{}
	var out []*group
	for _, s := range steps {
		switch s.Action {
		case ActionWrite, ActionRemove, ActionRelease, ActionNative:
		default:
			if reportable(s.Rendering.State) {
				res.Skipped = append(res.Skipped, s.Rendering)
			}
			continue
		}
		own := s.Rendering.Ownership
		if s.Desired.Resolved.Target.Format == "dir" {
			own = OwnDir
		}
		if s.Action == ActionRelease {
			own = OwnRelease
		}
		k := s.Rendering.Path + "\x00" + s.Rendering.Key
		if own == "entry" {
			// Every entry of one file is edited in one read-check-write.
			k = s.Rendering.Path + "\x00\x00entry"
		}
		g, ok := byKey[k]
		if !ok {
			g = &group{path: s.Rendering.Path, key: s.Rendering.Key, own: own, action: s.Action,
				r: s.Desired.Resolved, cur: s.Current, curHash: s.curHash, desired: s.Desired, orphan: s.orphan}
			byKey[k] = g
			out = append(out, g)
		}
		g.steps = append(g.steps, s)
	}
	return out
}

// firstAppend reports whether g appends cairn's block to an existing file
// cairn has no record of (a hand-written file): apply asks first.
func firstAppend(g *group, inv *inventory.Inventory) bool {
	if g.own != "block" || g.action != ActionWrite || !g.cur.Exists {
		return false
	}
	if _, owned := inv.GetKey(g.path, ""); owned {
		return false
	}
	b, err := mdblock.Find(g.cur.Data)
	return err == nil && !b.Found
}

// tracked reports whether a group changes a file git tracks (spec 13).
func (g *group) tracked() bool {
	return slices.ContainsFunc(g.steps, func(s Step) bool { return s.Rendering.TrackedByGit })
}

// confirmQuestion is the one question apply asks before changing g's
// file ("" for none): a file git tracks, and the first append of cairn's
// block to a file cairn did not create, are asked about once per file.
func confirmQuestion(g *group, inv *inventory.Inventory) string {
	path := ui.SafeLine(g.path)
	appendQ := firstAppend(g, inv)
	switch {
	case g.tracked() && appendQ:
		return fmt.Sprintf("%s is tracked by git and cairn did not create it; add cairn's managed block to it?", path)
	case g.tracked():
		return fmt.Sprintf("%s is tracked by git; write cairn's change to it?", path)
	case appendQ:
		return fmt.Sprintf("Add cairn's managed block to %s, a file cairn did not create?", path)
	}
	return ""
}

// Apply writes the plan. Phase 1, without any lock: the confirmations (a
// file git tracks, and the first append of cairn's block to an existing
// hand-written file, ask once per file). Phase 2, under the confighub lock (bounded wait, ErrBusy):
// managed.json is reloaded and every target is re-read and compared with
// the bytes the plan showed (a difference skips it as changed), edited in
// memory, checked, written atomically through the confined fsx helpers,
// re-read and verified (raced otherwise). An interrupt (ctx) lets the
// current target finish and starts no other. One config.apply event
// records the snapshots of the written files and the ops, then
// managed.json (0600) is updated for what was written. With nothing to
// write ErrUnchanged is returned with the skipped renderings, and nothing
// is recorded.
func Apply(ctx context.Context, p Plan, hs history.Store, a Approver) (Result, error) {
	var res Result
	e := p.Hub.Env
	if p.Hub.Broken {
		return res, ErrHubInvalid
	}
	if p.refuse != nil {
		return res, p.refuse
	}
	inv, err := loadOwned(e)
	if err != nil {
		return res, fmt.Errorf("%w: %s", ErrInventoryCorrupt, safeMsg(err))
	}
	steps, approved, err := approveTrust(ctx, p.Steps, a)
	if err != nil {
		return res, err
	}
	groups := groupSteps(steps, &res)
	var todo []*group
	for _, g := range groups {
		if q := confirmQuestion(g, inv); q != "" {
			ok := false
			if a != nil {
				if ok, err = a.Confirm(ctx, q); err != nil {
					return res, err
				}
			}
			if !ok {
				res.skip(g, StatePending)
				res.warn("not confirmed: " + ui.SafeLine(g.path))
				continue
			}
		}
		todo = append(todo, g)
	}
	if len(todo) == 0 && len(approved) == 0 {
		return res, ErrUnchanged
	}
	release, err := WriterLockCtx(ctx, e.XDG, applyLockWait)()
	if err != nil {
		res.Interrupted = ctx.Err() != nil
		return res, err
	}
	defer release()
	if inv, err = loadOwned(e); err != nil {
		return res, fmt.Errorf("%w: %s", ErrInventoryCorrupt, safeMsg(err))
	}
	if len(todo) > 0 {
		warnRunning(p.descs, todo, &res)
	}
	// The approvals given in phase 1 are recorded first, under the lock,
	// in the same event as the writes they allow.
	fc, tops, err := recordTrust(e, approved)
	if err != nil {
		return res, err
	}
	var wr []written
	if fc != nil {
		wr = append(wr, written{base: TrustDir(e), rel: filepath.Base(fc.Path), fc: *fc})
	}
	w, ops := run(ctx, e, inv, todo, &res)
	wr, ops = append(wr, w...), append(tops, ops...)
	sum := summary("apply", todo)
	if len(todo) == 0 {
		sum = "apply: trust " + strings.Join(sortedKeys(approved), ", ")
	}
	return commit(e, hs, inv, KindApply, sum, wr, ops, &res)
}

// approveTrust is apply's phase 1 for executable items (spec 12): every
// step held back only for want of approval is shown to the approver (the
// exact command line and target, TrustPrompt) once per trust key; an
// approved step gets back the state and action it has when trusted. A
// nil approver, or one that says no, approves nothing: the step stays
// untrusted. No lock is held here. approved maps trust keys to hashes.
func approveTrust(ctx context.Context, in []Step, a Approver) ([]Step, map[string]string, error) {
	steps := slices.Clone(in)
	approved := map[string]string{}
	refused := map[string]bool{}
	for i := range steps {
		s := &steps[i]
		if !s.gated || s.trustKey == "" || s.trustHash == "" {
			continue
		}
		id := s.trustKey + "\x00" + s.trustHash
		ok := approved[s.trustKey] == s.trustHash
		if !ok && !refused[id] && a != nil {
			var err error
			if ok, err = a.Trust(ctx, *s, TrustPrompt(*s)); err != nil {
				return nil, nil, err
			}
		}
		if !ok {
			refused[id] = true
			continue
		}
		approved[s.trustKey] = s.trustHash
		s.gated, s.Action, s.Rendering.State, s.Rendering.Trusted = false, s.gatedAction, s.gatedState, true
		s.Rendering.Fix = ""
		if s.gatedState == StateEdited || s.gatedState == StateMissing {
			s.Rendering.Fix = "cairn config apply --overwrite " + s.Rendering.Path
		}
	}
	return steps, approved, nil
}

// summary names the items of the written groups.
func summary(verb string, gs []*group) string {
	var refs []string
	for _, g := range gs {
		for _, s := range g.steps {
			refs = append(refs, s.Item.Ref.String())
		}
	}
	sort.Strings(refs)
	refs = slices.Compact(refs)
	if len(refs) > 5 {
		refs = append(refs[:5], fmt.Sprintf("+%d more", len(refs)-5))
	}
	return verb + " " + strings.Join(refs, ", ")
}

// commit records the event, then saves managed.json; with no change at
// all nothing is recorded. When the event cannot be recorded, every file
// the run wrote is put back (compare-and-swap: only a file still holding
// what was written) and no ownership is claimed, so nothing is ever left
// changed without an undo record unless the error names it. It runs under
// the confighub lock.
func commit(e Env, hs history.Store, inv *inventory.Inventory, kind, sum string, wr []written, ops []Op, res *Result) (Result, error) {
	if len(wr) == 0 && len(ops) == 0 {
		return *res, nil
	}
	files := make([]history.FileChange, len(wr))
	for i, w := range wr {
		files[i] = w.fc
	}
	raw, err := json.Marshal(ops)
	if err == nil {
		res.Event, err = hs.AppendOps(kind, sum, files, raw)
	}
	if err != nil {
		res.Event, res.Written = history.Event{}, nil
		theirs, ours := rollback(wr)
		var why []string
		if len(theirs) > 0 {
			why = append(why, strings.Join(theirs, ", ")+" now hold another writer's bytes and were left as they are")
		}
		if len(ours) > 0 {
			why = append(why, strings.Join(ours, ", ")+" could not be put back: they hold cairn's new bytes and there is no undo record, check them by hand")
		}
		if len(why) > 0 {
			return *res, fmt.Errorf("record history: %w; the rest was rolled back, but %s", err, strings.Join(why, "; "))
		}
		return *res, fmt.Errorf("record history: %w; the changes were rolled back, nothing was applied", err)
	}
	if err := inv.SavePerm(fsx.Root{}, managedFile(e), 0o600); err != nil {
		return *res, fmt.Errorf("save %s: %w (the change is recorded as event %s)", cleanLine(managedFile(e)), err, res.Event.ID)
	}
	return *res, nil
}

// rollback puts back the files of wr in reverse order, each only while it
// still holds what was written (compare-and-swap), and removes the
// directories made for them when emptied. It returns the paths another
// writer changed since (left alone) and those it could not put back.
func rollback(wr []written) (theirs, ours []string) {
	for _, w := range slices.Backward(wr) {
		now, ok, st, _ := readState(w.base, w.rel)
		if st != "" || ok != w.fc.AfterExists || !bytes.Equal(now, w.fc.After) {
			theirs = append(theirs, cleanLine(w.fc.Path))
			continue
		}
		var err error
		switch {
		case !w.fc.BeforeExists:
			err = fsx.Root{}.RemoveBeneath(w.base, w.rel)
			if err == nil && w.top != "" {
				removeEmptyDirs(w.base, w.top, []string{strings.TrimPrefix(w.rel, w.top+"/")}, w.topNew)
			}
		case !ok:
			err = createExclusive(w.base, w.rel, w.fc.Before)
		default:
			err = writeAtomic(w.base, w.rel, w.fc.Before)
		}
		if err != nil {
			ours = append(ours, cleanLine(w.fc.Path))
		}
	}
	return theirs, ours
}

// newDirs is the topmost directory below base that rel's parents lack
// ("" when they all exist): what a create of rel makes.
func newDirs(base, rel string) string {
	top := ""
	for d := path.Dir(rel); d != "." && d != "/"; d = path.Dir(d) {
		if _, err := os.Lstat(filepath.Join(base, d)); err != nil {
			top = d
		}
	}
	return top
}

// run executes the groups in order; after each target an interrupt stops
// the run. The work of one target never sees the cancellation.
func run(ctx context.Context, e Env, inv *inventory.Inventory, gs []*group, res *Result) ([]written, []Op) {
	work := context.WithoutCancel(ctx)
	var files []written
	var ops []Op
	// All native commands of one run share one time budget.
	nwork, ncancel := budgetCtx(ctx)
	defer ncancel()
	for _, g := range gs {
		if ctx.Err() != nil {
			res.Interrupted = true
			break
		}
		if beforeWrite != nil {
			beforeWrite(g.path)
		}
		var o outcome
		switch g.own {
		case "entry":
			o = execEntries(work, e, g, inv)
			f, op := runEntries(g, o, inv, res)
			files, ops = append(files, f...), append(ops, op...)
			continue
		case "native":
			// The interrupt is seen between remove and add only: the value
			// read before is put back then.
			o = execNative(ctx, nwork, e, g, inv, res)
		case OwnDir:
			o = execDir(g, inv)
		case OwnRelease:
			o = execRelease(g, inv)
		default:
			o = execFile(work, e, g, inv)
		}
		res.warn(o.warn)
		if o.state != "" {
			res.skip(g, o.state)
			res.warn(o.reason)
		} else {
			for _, s := range g.steps {
				res.Written = append(res.Written, s.Rendering)
				switch g.action {
				case ActionRemove:
					res.Removed = append(res.Removed, s.Rendering)
				case ActionRelease:
					res.Released = append(res.Released, s.Rendering)
				}
			}
		}
		files = append(files, o.files...)
		if o.op != nil {
			ops = append(ops, *o.op)
			if o.state == "" || o.state == StateRaced {
				if o.rec != nil {
					inv.Upsert(*o.rec)
				} else if o.state == "" {
					inv.DeleteKey(g.path, g.key)
				}
			}
		}
	}
	return files, ops
}

// outcome of one target: the snapshots and op to record, the new
// ownership record (nil: drop it), and the state that skipped it.
type outcome struct {
	files  []written
	op     *Op
	rec    *inventory.Entry
	state  string
	reason string
	warn   string
	// entries are the per-step results of an entry group.
	entries []entryResult
}

func skipped(state, reason string) outcome { return outcome{state: state, reason: reason} }

func recordOf(en inventory.Entry, ok bool) *OpRecord {
	if !ok {
		return nil
	}
	return &OpRecord{Class: string(en.Class), Policy: en.Policy, SHA256: en.SHA256, Sep: en.Sep, Created: en.Created}
}

// entryOf is the inventory entry an op record describes.
func entryOf(path, key string, r *OpRecord) inventory.Entry {
	return inventory.Entry{Path: path, Key: key, Class: inventory.Class(r.Class), Policy: r.Policy, SHA256: r.SHA256, Sep: r.Sep, Created: r.Created}
}

// readState reads a file target confined below its base.
func readState(base, rel string) (data []byte, exists bool, state, reason string) {
	b, _, err := fsx.Root{}.ReadFileBeneath(base, rel, maxConfigFile)
	switch {
	case err == nil:
		return b, true, "", ""
	case errors.Is(err, fs.ErrNotExist):
		return nil, false, "", ""
	case errors.Is(err, fsx.ErrSymlink):
		return nil, false, StateSymlinked, "symlinked; add the link's root to confighub.follow_roots"
	case errors.Is(err, fsx.ErrTooLarge):
		return nil, false, StateTooLarge, "larger than 8 MiB"
	}
	return nil, false, StateMalformed, "cannot read: " + safeMsg(err)
}

// writeErrState maps a failed write to the state that skips the target.
func writeErrState(path string, err error) outcome {
	switch {
	case errors.Is(err, fs.ErrExist):
		return skipped(StateChanged, cleanLine(path)+": "+ErrChanged.Error())
	case errors.Is(err, fsx.ErrSymlink):
		return skipped(StateSymlinked, cleanLine(path)+": symlinked")
	case errors.Is(err, unix.EACCES), errors.Is(err, unix.EPERM), errors.Is(err, unix.EROFS):
		return skipped(StateReadOnly, cleanLine(path)+": "+readOnlyReason)
	}
	return skipped(StateMalformed, cleanLine(path)+": write failed: "+safeMsg(err))
}

// blockHash is the hash of the managed block of doc (begin-marker line
// through end-marker line, an end marker without a final newline counted
// with one) and whether there is one.
func blockHash(doc []byte) (string, bool, error) {
	b, err := mdblock.Find(doc)
	if err != nil || !b.Found {
		return "", false, err
	}
	blk := doc[b.Start:b.End]
	if !bytes.HasSuffix(blk, []byte("\n")) {
		blk = append(append([]byte(nil), blk...), '\n')
	}
	return ContentHash(blk), true, nil
}

func fileHash(b []byte, ok bool) string {
	if !ok {
		return ""
	}
	return ContentHash(b)
}

// checkFormat is the CheckOutput format of a target.
func checkFormat(r Resolved) string {
	switch t := r.Target; {
	case t.Format == "json", t.Format == "toml":
		return t.Format
	case r.Tool == "tmux":
		return "tmux"
	case r.Tool == "nvim" || strings.HasSuffix(r.Rel, ".lua"):
		return "lua"
	}
	return ""
}

// execFile writes, edits or removes one file or block target.
func execFile(ctx context.Context, e Env, g *group, inv *inventory.Inventory) outcome {
	base, rel := g.r.Base, g.r.Rel
	data, exists, st, why := readState(base, rel)
	if st != "" {
		return skipped(st, cleanLine(g.path)+": "+why)
	}
	if exists != g.cur.Exists || !bytes.Equal(data, g.cur.Data) {
		return skipped(StateChanged, cleanLine(g.path)+": "+ErrChanged.Error())
	}
	// Re-checked under the lock: a rename would replace a read-only file.
	if exists && !writable(g.r) || !exists && !dirWritable(g.r) {
		return skipped(StateReadOnly, cleanLine(g.path)+": "+readOnlyReason)
	}
	prev, owned := inv.GetKey(g.path, "")
	if g.orphan != nil {
		prev, owned = *g.orphan, true
	}
	out, outExists := data, exists
	var rec *inventory.Entry
	var o outcome
	switch {
	case g.action == ActionWrite && g.own == "file":
		out, outExists = g.desired.Bytes, true
		rec = &inventory.Entry{Path: g.path, Class: inventory.HubFile, Policy: g.policy(), SHA256: ContentHash(out)}
		keepAdopted(rec, prev, owned)
	case g.action == ActionWrite:
		b, sep, err := PutBlock(data, g.desired)
		if errors.Is(err, mdblock.ErrUnchanged) {
			b = data
		} else if err != nil {
			return skipped(StateMalformed, cleanLine(g.path)+": "+safeMsg(err))
		}
		out, outExists = b, true
		found := false
		if blk, err := mdblock.Find(data); err == nil {
			found = blk.Found
		}
		rec = &inventory.Entry{Path: g.path, Class: inventory.HubBlock, Policy: g.policy(), SHA256: ContentHash(g.desired.Bytes)}
		switch {
		case !found:
			rec.Sep, rec.Created = sep.String(), !exists
		case owned:
			rec.Sep, rec.Created = prev.Sep, prev.Created
		default:
			rec.Sep = mdblock.Sep{}.String()
		}
		keepAdopted(rec, prev, owned)
	case g.own == "file":
		out, outExists = nil, false
	default:
		if exists {
			sep, err := mdblock.ParseSep(prev.Sep)
			if err != nil {
				sep = mdblock.Sep{}
			}
			b, err := mdblock.Remove(data, sep)
			if err != nil && !errors.Is(err, mdblock.ErrUnchanged) {
				return skipped(StateMalformed, cleanLine(g.path)+": "+safeMsg(err))
			}
			out = b
			if len(b) == 0 && prev.Created {
				out, outExists = nil, false
			}
		}
	}
	if outExists {
		warn, err := CheckOutput(ctx, e, checkFormat(g.r), out)
		if err != nil {
			return skipped(StateMalformed, cleanLine(g.path)+": "+safeMsg(err))
		}
		o.warn = warn
	}
	changed := exists != outExists || !bytes.Equal(data, out)
	top := ""
	if changed {
		var err error
		switch {
		case !outExists:
			err = fsx.Root{}.RemoveBeneath(base, rel)
		case !exists:
			top = newDirs(base, rel)
			err = createExclusive(base, rel, out)
		default:
			err = writeAtomic(base, rel, out)
		}
		if err != nil {
			return writeErrState(g.path, err)
		}
		o.files = []written{{base: base, rel: rel, top: top, topNew: top != "",
			fc: history.FileChange{Path: g.path, Before: data, After: out, BeforeExists: exists, AfterExists: outExists}}}
		if now, nowOK, st, _ := readState(base, rel); st != "" || nowOK != outExists || !bytes.Equal(now, out) {
			o.state, o.reason = StateRaced, cleanLine(g.path)+": changed again right after the write"
			rec = nil
			if owned {
				rec = &prev
			}
		}
	}
	op := &Op{Item: g.policy(), Tool: g.tools(), Path: g.path, Key: g.key, Ownership: g.own,
		InvBefore: recordOf(prev, owned), InvAfter: nil}
	if rec != nil {
		op.InvAfter = recordOf(*rec, true)
	}
	if g.own == "block" {
		op.BeforeHash, op.BeforeExists, _ = blockHash(data)
		if outExists {
			op.AfterHash, op.AfterExists, _ = blockHash(out)
		}
	} else {
		op.BeforeHash, op.BeforeExists = fileHash(data, exists), exists
		op.AfterHash, op.AfterExists = fileHash(out, outExists), outExists
	}
	o.op, o.rec = op, rec
	return o
}

// treeHash is DirHash of a non-empty tree, "" for none.
func treeHash(t map[string][]byte) string {
	if len(t) == 0 {
		return ""
	}
	return DirHash(t)
}

// readDirState reads a skill directory target; a missing or empty one is
// an empty tree.
func readDirState(base, rel string) (map[string][]byte, string, string) {
	t, err := readTree(base, rel)
	switch {
	case err == nil:
		return t, "", ""
	case errors.Is(err, fs.ErrNotExist):
		return map[string][]byte{}, "", ""
	case errors.Is(err, fsx.ErrSymlink):
		return nil, StateSymlinked, "symlinked; add the link's root to confighub.follow_roots"
	case errors.Is(err, errTreeLimit):
		return nil, StateTooLarge, err.Error()
	}
	return nil, StateMalformed, "cannot read: " + safeMsg(err)
}

// removeEmptyDirs removes the now empty directories that held names below
// rel, deepest first, and rel itself when all.
func removeEmptyDirs(base, rel string, names []string, all bool) {
	seen := map[string]bool{}
	var dirs []string
	for _, n := range names {
		for d := path.Dir(n); d != "." && d != "/"; d = path.Dir(d) {
			if !seen[d] {
				seen[d] = true
				dirs = append(dirs, d)
			}
		}
	}
	sort.Slice(dirs, func(i, j int) bool { return strings.Count(dirs[i], "/") > strings.Count(dirs[j], "/") })
	for _, d := range dirs {
		_ = fsx.Root{}.RemoveEmptyDirBeneath(base, rel+"/"+d)
	}
	if all {
		_ = fsx.Root{}.RemoveEmptyDirBeneath(base, rel)
	}
}

// execDir writes or removes a skill directory file by file. A failure
// puts back the files already changed and removes the directories it
// created; when that rollback fails too, the directory is reported as half
// changed and what is still changed is recorded, so undo can put it back.
func execDir(g *group, inv *inventory.Inventory) outcome {
	base, rel := g.r.Base, g.r.Rel
	cur, st, why := readDirState(base, rel)
	if st != "" {
		return skipped(st, cleanLine(g.path)+": "+why)
	}
	if treeHash(cur) != g.curHash {
		return skipped(StateChanged, cleanLine(g.path)+": "+ErrChanged.Error())
	}
	if len(cur) > 0 && unix.Access(g.path, unix.W_OK) != nil || len(cur) == 0 && !dirWritable(g.r) {
		return skipped(StateReadOnly, cleanLine(g.path)+": "+readOnlyReason)
	}
	prev, owned := inv.GetKey(g.path, "")
	if g.orphan != nil {
		prev, owned = *g.orphan, true
	}
	want := map[string][]byte{}
	if g.action == ActionWrite {
		want = g.desired.Dir
	}
	names := sortedKeys(cur)
	for _, n := range sortedKeys(want) {
		if _, ok := cur[n]; !ok {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	topNew := len(cur) == 0
	var done []written
	var removed []string
	op := &Op{Item: g.policy(), Tool: g.tools(), Path: g.path, Ownership: OwnDir,
		BeforeHash: treeHash(cur), BeforeExists: len(cur) > 0, InvBefore: recordOf(prev, owned)}
	for _, n := range names {
		have, hok := cur[n]
		w, wok := want[n]
		if hok && wok && bytes.Equal(have, w) {
			continue
		}
		r := rel + "/" + n
		var err error
		switch {
		case !wok:
			err = fsx.Root{}.RemoveBeneath(base, r)
			removed = append(removed, n)
		case !hok:
			err = createExclusive(base, r, w)
		default:
			err = writeAtomic(base, r, w)
		}
		if err != nil {
			o := writeErrState(g.path+"/"+n, err)
			var created []string
			for _, d := range done {
				if !d.fc.BeforeExists {
					created = append(created, strings.TrimPrefix(d.rel, rel+"/"))
				}
			}
			created = append(created, n) // its directories may exist
			if theirs, ours := rollback(done); len(theirs)+len(ours) > 0 {
				o.reason = cleanLine(g.path) + " is half changed (not put back: " + strings.Join(append(theirs, ours...), ", ") +
					"); the change is recorded, cairn undo puts it back"
				o.files = done
				now, _, _ := readDirState(base, rel)
				op.AfterHash, op.AfterExists = treeHash(now), len(now) > 0
				op.InvAfter = op.InvBefore
				o.op = op
				if owned {
					o.rec = &prev
				}
				return o
			}
			removeEmptyDirs(base, rel, created, topNew)
			return o
		}
		done = append(done, written{base: base, rel: r, top: rel, topNew: topNew,
			fc: history.FileChange{Path: g.path + "/" + n, Before: have, After: w, BeforeExists: hok, AfterExists: wok}})
	}
	removeEmptyDirs(base, rel, removed, len(want) == 0)
	var o outcome
	o.files = done
	var rec *inventory.Entry
	if g.action == ActionWrite {
		rec = &inventory.Entry{Path: g.path, Class: inventory.HubFile, Policy: g.policy(), SHA256: DirHash(want)}
		keepAdopted(rec, prev, owned)
	}
	if now, st, _ := readDirState(base, rel); st != "" || treeHash(now) != treeHash(want) {
		o.state, o.reason = StateRaced, cleanLine(g.path)+": changed again right after the write"
		rec = nil
		if owned {
			rec = &prev
		}
	}
	op.AfterHash, op.AfterExists = treeHash(want), len(want) > 0
	if rec != nil {
		op.InvAfter = recordOf(*rec, true)
	}
	o.op, o.rec = op, rec
	return o
}

// keepAdopted keeps an adopted record adopted when cairn rewrites its
// output: that output existed before cairn, so it is only ever released.
func keepAdopted(rec *inventory.Entry, prev inventory.Entry, owned bool) {
	if owned && prev.Class == inventory.HubAdopted {
		rec.Class = inventory.HubAdopted
	}
}

// execRelease drops an ownership record; the files are not touched.
func execRelease(g *group, inv *inventory.Inventory) outcome {
	prev, ok := inv.GetKey(g.path, g.key)
	if !ok {
		return outcome{}
	}
	return outcome{op: releaseOp(prev)}
}

// releaseOp is the op of a dropped record.
func releaseOp(en inventory.Entry) *Op {
	_, _, tool := parsePolicy(en.Policy)
	return &Op{Item: en.Policy, Tool: tool, Path: en.Path, Key: en.Key, Ownership: OwnRelease,
		BeforeHash: en.SHA256, AfterHash: en.SHA256, BeforeExists: true, AfterExists: true,
		InvBefore: recordOf(en, true)}
}

// parsePolicy splits the first item key of a record's policy
// ("<layer>:<ref>@<tool>").
func parsePolicy(policy string) (layer, ref, tool string) {
	first, _, _ := strings.Cut(policy, " ")
	layer, rest, ok := strings.Cut(first, ":")
	if !ok {
		return "", "", ""
	}
	if i := strings.LastIndexByte(rest, '@'); i >= 0 {
		return layer, rest[:i], rest[i+1:]
	}
	return layer, rest, ""
}

// policyRefs lists the (ref, tool) pairs of every item key of a policy.
func policyRefs(policy string) [][2]string {
	var out [][2]string
	for _, k := range strings.Fields(policy) {
		_, rest, ok := strings.Cut(k, ":")
		if !ok {
			continue
		}
		if i := strings.LastIndexByte(rest, '@'); i >= 0 {
			out = append(out, [2]string{rest[:i], rest[i+1:]})
		}
	}
	return out
}

// isHubClass reports whether an inventory entry is the config hub's.
func isHubClass(c inventory.Class) bool {
	switch c {
	case inventory.HubFile, inventory.HubBlock, inventory.HubEntry, inventory.HubNative, inventory.HubAdopted:
		return true
	}
	return false
}
