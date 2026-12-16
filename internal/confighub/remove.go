package confighub

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/confighub/jsonedit"
	"github.com/mrqwer/cairn/v3/internal/confighub/mdblock"
	"github.com/mrqwer/cairn/v3/internal/confighub/tomledit"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// policyHas reports whether a record's policy names ref (any layer, any
// tool).
func policyHas(policy, ref string) bool {
	for _, rt := range policyRefs(policy) {
		if rt[0] == ref {
			return true
		}
	}
	return false
}

// Remove is config rm: under the confighub lock the item is cut from its
// layer's hub.toml in memory (tomledit, checked by its invariant), the hub
// is planned as it will be, and every target the item owned is brought in
// line (tool files first, then trust.json, then hub.toml, then the event): created files and skill directories deleted, blocks removed (or
// rewritten without the item's section), adopted output only released,
// edited output skipped. One config.rm event records
// hub.toml and the targets, so undo puts both back.
func Remove(ctx context.Context, h Hub, ref Ref, hs history.Store) (Result, error) {
	var res Result
	if err := ctx.Err(); err != nil {
		return res, err
	}
	var layer Layer
	var projectItem *Item
	for _, it := range h.Items {
		if it.Ref.String() != ref.String() {
			continue
		}
		if it.Scope != "user" {
			// A project override is the user's own file, edited by hand;
			// a repo proposal belongs to the repository and is never
			// written by cairn.
			c := it
			projectItem = &c
			continue
		}
		if l, ok := h.layerOf(it); ok {
			layer = l
		}
	}
	if h.Broken {
		return res, ErrHubInvalid
	}
	if layer.File == "" && projectItem != nil {
		if l, ok := h.layerOf(*projectItem); ok && projectItem.Layer == LayerRepo {
			return res, fmt.Errorf("%s is proposed by the repository file %s; cairn never edits it", cleanLine(ref.String()), ui.SafeLine(l.File))
		} else if ok {
			return res, fmt.Errorf("%s is a project override; remove it from %s by hand, then cairn config apply", cleanLine(ref.String()), ui.SafeLine(l.File))
		}
	}
	if layer.File == "" {
		return res, fmt.Errorf("no item %s in the hub", cleanLine(ref.String()))
	}
	e := h.Env
	if _, err := loadOwned(e); err != nil {
		return res, fmt.Errorf("%w: %s", ErrInventoryCorrupt, safeMsg(err))
	}
	release, err := WriterLockCtx(ctx, e.XDG, applyLockWait)()
	if err != nil {
		res.Interrupted = ctx.Err() != nil
		return res, err
	}
	defer release()
	inv, err := loadOwned(e)
	if err != nil {
		return res, fmt.Errorf("%w: %s", ErrInventoryCorrupt, safeMsg(err))
	}
	data, _, err := fsx.Root{}.ReadFileBeneath(layer.Dir, hubFileName, maxHubFile)
	if err != nil {
		return res, fmt.Errorf("read %s: %s", cleanLine(layer.File), safeMsg(err))
	}
	edited, err := RemoveHubItem(data, ref)
	if err != nil {
		return res, fmt.Errorf("%s: %w", cleanLine(layer.File), err)
	}
	if err := ctx.Err(); err != nil {
		res.Interrupted = true
		return res, err
	}
	// Write order, so a crash at any point leaves a state the next command
	// recovers from: the tool files first (the item is still declared and
	// approved, so the next apply puts them back), then trust.json, then
	// hub.toml, then the history event (only the undo record can be lost).
	hubFC := written{base: layer.Dir, rel: hubFileName,
		fc: history.FileChange{Path: layer.File, Before: data, After: edited, BeforeExists: true, AfterExists: true}}
	hubOp := Op{Item: layer.Name + ":" + ref.String(), Path: layer.File, Ownership: OwnHub,
		BeforeHash: ContentHash(data), AfterHash: ContentHash(edited), BeforeExists: true, AfterExists: true}
	var files []written
	var ops []Op

	affected := map[string]bool{}
	for _, en := range inv.Entries {
		if isHubClass(en.Class) && policyHas(en.Policy, ref.String()) {
			affected[en.Path+"\x00"+en.Key] = true
		}
	}
	if len(affected) > 0 {
		// The hub as it is once hub.toml holds the edit, planned before
		// that file is written.
		pe := e
		pe.hubBytes = map[string][]byte{layer.File: edited}
		nh, _ := Load(pe)
		nh.Env.hubBytes = nil
		// rm is explicit: its own removals are never a mistaken mass removal.
		p, err := BuildPlan(context.WithoutCancel(ctx), nh, Filter{PruneAll: true})
		if err != nil {
			res.warn("output left as it is: " + safeMsg(err))
		} else {
			var steps []Step
			for _, s := range p.Steps {
				if affected[s.Rendering.Path+"\x00"+s.Rendering.Key] {
					steps = append(steps, s)
				}
			}
			var gs []*group
			for _, g := range groupSteps(steps, &res) {
				if firstAppend(g, inv) {
					res.skip(g, StatePending)
					continue
				}
				gs = append(gs, g)
			}
			// An interrupt stops between targets; what is left over is an
			// orphan of the edited hub, removed by the next apply.
			f, o := run(ctx, e, inv, gs, &res)
			files, ops = append(files, f...), append(ops, o...)
		}
	}
	// The item's approvals go with it (undo brings them back): an item of
	// that name added later is asked about again.
	if fc, tops, err := revokeItemTrust(e, layer.Name, ref); err != nil {
		res.warn("approvals kept: " + safeMsg(err))
	} else if fc != nil {
		files = append(files, written{base: TrustDir(e), rel: filepath.Base(fc.Path), fc: *fc})
		ops = append(ops, tops...)
	}
	// The item is gone from the hub: apply --overwrite is no way out for
	// its edited output.
	for i, r := range res.Skipped {
		if r.State == StateEdited || r.State == StateMissing {
			res.Skipped[i].Fix = "your edits are kept: delete them by hand, or cairn config release " + ref.String() + " to stop tracking them"
		}
	}
	if err := writeAtomic(layer.Dir, hubFileName, edited); err != nil {
		res.warn("hub.toml not changed: " + safeMsg(err))
		// Nothing recorded yet: put back what was written (the item is
		// still in the hub).
		rollback(files)
		res.Written = nil
		return res, fmt.Errorf("write %s: %s; the rest was rolled back", cleanLine(layer.File), safeMsg(err))
	}
	files, ops = append(files, hubFC), append(ops, hubOp)
	return commit(e, hs, inv, KindRm, "rm "+ref.String(), files, ops, &res)
}

// Release is config release: every ownership record of the item is
// dropped and its files are left as they are. One config.release event
// records the dropped records in its ops, so undo takes them back. With
// nothing owned it returns ErrUnchanged.
func Release(ctx context.Context, h Hub, ref Ref, hs history.Store) (Result, error) {
	var res Result
	if err := ctx.Err(); err != nil {
		return res, err
	}
	e := h.Env
	release, err := WriterLockCtx(ctx, e.XDG, applyLockWait)()
	if err != nil {
		res.Interrupted = ctx.Err() != nil
		return res, err
	}
	defer release()
	inv, err := loadOwned(e)
	if err != nil {
		return res, fmt.Errorf("%w: %s", ErrInventoryCorrupt, safeMsg(err))
	}
	var ops []Op
	var drop []inventory.Entry
	for _, en := range inv.Entries {
		if isHubClass(en.Class) && policyHas(en.Policy, ref.String()) {
			ops = append(ops, *releaseOp(en))
			drop = append(drop, en)
		}
	}
	if len(ops) == 0 {
		return res, ErrUnchanged
	}
	for _, en := range drop {
		if len(policyRefs(en.Policy)) > 1 {
			res.warn(cleanLine(en.Path) + " is shared with other items; cairn no longer manages it for any of them")
		}
		inv.DeleteKey(en.Path, en.Key)
	}
	return commit(e, hs, inv, KindRelease, "release "+ref.String(), nil, ops, &res)
}

// ErrNotSurgical is returned by RemoveHubItem when the item is not
// declared in a form it can cut out line by line.
var ErrNotSurgical = errors.New("cannot remove the item surgically; remove it from the file by hand")

// RemoveHubItem cuts item ref out of a hub.toml with tomledit: a table
// item is its run (header line through its sub-tables, with the blank
// lines after it; comments directly above the next header stay); a
// setting is its key/value lines in [setting.<tool>]. Every other byte
// stays, and tomledit's invariant (parse before and after, nothing else
// changed) holds, else nothing is changed (ErrNotSurgical): an item
// declared inline, by dotted keys or split across the file is not cut.
func RemoveHubItem(data []byte, ref Ref) ([]byte, error) {
	var out []byte
	var err error
	switch {
	case ref.Kind == KindSetting:
		out, err = tomledit.DeleteKey(data, tomledit.Path(KindSetting, ref.Tool), tomledit.Path(ref.ID))
	case IsPerTool(ref.Kind):
		out, err = tomledit.DeleteTable(data, tomledit.Path(ref.Kind, ref.Tool, ref.ID))
	default:
		out, err = tomledit.DeleteTable(data, tomledit.Path(ref.Kind, ref.ID))
	}
	var ns *tomledit.NotSurgical
	switch {
	case errors.As(err, &ns):
		return nil, fmt.Errorf("%w (line %d)", ErrNotSurgical, ns.Line)
	case err != nil:
		return nil, fmt.Errorf("%w: %v", ErrNotSurgical, err)
	}
	return out, nil
}

// hubMissing reports whether the user layer's hub.toml is absent.
func hubMissing(h Hub) bool {
	if len(h.Layers) == 0 {
		return false
	}
	_, err := os.Lstat(h.Layers[0].File)
	return errors.Is(err, fs.ErrNotExist)
}

// policyPresent reports whether any item key of a record's policy is still
// in the hub in the record's own scope: a project layer's key
// (project/<id>, repo/<id>) needs the item in that project's scope, a user
// or profile key a user-scope item of that name for that tool (a project
// item of the same name never keeps the user item's output alive).
func (pl *planner) policyPresent(policy string) bool {
	for _, k := range strings.Fields(policy) {
		layer, ref, tool := parsePolicy(k)
		_, pid, scoped := strings.Cut(layer, "/")
		for _, it := range pl.h.Items {
			if it.Ref.String() != ref || !slices.Contains(it.Tools, tool) {
				continue
			}
			if !scoped && it.Scope == "user" || scoped && it.Scope == "project:"+pid {
				return true
			}
		}
	}
	return false
}

// guardGroup is the source file a layer's records count against in the
// mass-removal guard; a repo layer counts against none.
func guardGroup(layer string) (string, bool) {
	kind, pid, scoped := strings.Cut(layer, "/")
	switch {
	case !scoped:
		return hubFileName, true
	case kind == LayerProject:
		return "projects/" + pid + ".toml", true
	}
	return "", false
}

// projectHeld is why the output of a project layer's record is kept rather
// than removed when its item is gone ("" when it may be removed): the
// project is no longer registered (its layers are not read), or its repo
// file had problems (its items are not the whole truth). Unlike a missing
// profile this never refuses the whole apply: a cloned repo must not block
// the user's own configuration.
func (pl *planner) projectHeld(policy string) string {
	for _, k := range strings.Fields(policy) {
		layer, _, _ := parsePolicy(k)
		if !strings.Contains(layer, "/") {
			continue
		}
		found := false
		for _, l := range pl.h.Layers {
			if l.Key() != layer {
				continue
			}
			found = true
			if l.broken {
				return "kept: the repository file of project " + l.Project + " has problems (cairn config validate)"
			}
		}
		if !found {
			return "kept: its hub layer " + layer + " is not read (is the project still registered?)"
		}
	}
	return ""
}

// orphans plans the output of items gone from the hub: every hub record
// (file, block, skill directory) no step of the plan produces and none of
// whose items is still in the hub is planned for removal, an adopted one
// for release. A record whose path no currently enabled target produces is
// skipped, never written: managed.json alone never licenses a write. Only
// an unfiltered plan has orphans. They come first.
func (pl *planner) orphans(ds []Descriptor) []Step {
	if pl.f.NoOrphans || pl.f.Project != "" || len(pl.f.Items) > 0 || len(pl.f.Tools) > 0 {
		return nil
	}
	produced := map[string]bool{}
	for _, s := range pl.p.Steps {
		if s.Rendering.Path != "" {
			produced[s.Rendering.Path+"\x00"+s.Rendering.Key] = true
		}
	}
	var out []Step
	// The mass-removal guard counts per source file: the user's hub.toml
	// (user and profile layers) and each project override. A repository's
	// items are never counted: a repo dropping its [hub] items only removes
	// cairn's own output from that repo, and must never block the user's
	// apply.
	total, gone := map[string]map[string]bool{}, map[string]map[string]bool{}
	mark := func(m map[string]map[string]bool, g, ref string) {
		if m[g] == nil {
			m[g] = map[string]bool{}
		}
		m[g][ref] = true
	}
	var held []string
	for _, en := range pl.owned.Entries {
		if !isHubClass(en.Class) {
			continue
		}
		for _, k := range strings.Fields(en.Policy) {
			layer, ref, _ := parsePolicy(k)
			if g, ok := guardGroup(layer); ok {
				mark(total, g, ref)
			}
		}
		if produced[en.Path+"\x00"+en.Key] {
			continue
		}
		if pl.policyPresent(en.Policy) {
			continue
		}
		if why := pl.projectHeld(en.Policy); why != "" {
			pl.skip(en.Path, why, "cairn config release <item>")
			continue
		}
		// An item of a layer that is not there (a profile renamed, not
		// synced, misspelt) is unknown, not removed.
		if l := pl.missingLayer(en.Policy); l != "" {
			held = append(held, l)
			pl.skip(en.Path, "kept: its hub layer "+l+" has no hub.toml", "restore the layer, or cairn config release <item>")
			continue
		}
		if s, ok := pl.orphan(en, ds); ok {
			out = append(out, s)
			if s.Action == ActionRemove || s.Action == ActionRelease {
				for _, k := range strings.Fields(en.Policy) {
					layer, ref, _ := parsePolicy(k)
					if g, ok := guardGroup(layer); ok && !pl.policyPresent(k) {
						mark(gone, g, ref)
					}
				}
			}
		}
	}
	if len(held) > 0 {
		slices.Sort(held)
		held = slices.Compact(held)
		msg := fmt.Sprintf("output of the hub layer(s) %s is kept: the layer has no hub.toml (profile %q); restore it, or run cairn config release <item> to stop managing it",
			strings.Join(held, ", "), pl.e.Profile)
		pl.p.Problems = append(pl.p.Problems, Problem{File: hubFileName, Msg: ui.SafeLine(msg)})
		pl.p.refuse = fmt.Errorf("%w: %s", ErrHubMissing, ui.SafeLine(msg))
	}
	var mass []string
	for _, g := range sortedKeys(gone) {
		n, all := len(gone[g]), len(total[g])
		if n > 0 && !pl.f.PruneAll && (n == all || 2*n > all) {
			mass = append(mass, g)
			msg := fmt.Sprintf("apply would remove the output of %d of %d managed items of %s at once; nothing is removed without --prune-all (was %s emptied or replaced by mistake?)", n, all, g, g)
			pl.p.Problems = append(pl.p.Problems, Problem{File: g, Msg: msg})
			if pl.p.refuse == nil {
				pl.p.refuse = fmt.Errorf("%w: %s", ErrMassRemoval, msg)
			}
		}
	}
	for i := range out {
		if out[i].Action != ActionRemove && out[i].Action != ActionRelease || out[i].orphan == nil {
			continue
		}
		for _, k := range strings.Fields(out[i].orphan.Policy) {
			layer, _, _ := parsePolicy(k)
			if g, ok := guardGroup(layer); ok && slices.Contains(mass, g) {
				out[i].Action = ActionSkip
				out[i].Rendering.Fix = "cairn config apply --prune-all"
			}
		}
	}
	return out
}

// missingLayer is the first layer named by a policy that the hub does not
// have with an existing hub.toml ("" when all are there).
func (pl *planner) missingLayer(policy string) string {
	for _, k := range strings.Fields(policy) {
		name, _, _ := strings.Cut(k, ":")
		if strings.Contains(name, "/") {
			continue // project layers: projectHeld
		}
		ok := false
		for _, l := range pl.h.Layers {
			if l.Name == name {
				if st, err := os.Stat(l.File); err == nil && st.Mode().IsRegular() {
					ok = true
				}
			}
		}
		if !ok {
			return name
		}
	}
	return ""
}

func (pl *planner) orphan(en inventory.Entry, ds []Descriptor) (Step, bool) {
	layer, ref, tool := parsePolicy(en.Policy)
	r, _ := ParseRef(ref)
	en2 := en
	s := Step{Item: Item{Ref: r, Layer: layer}, Action: ActionSkip, ElementIndex: -1, orphan: &en2}
	s.Rendering = Rendering{Tool: tool, Path: en.Path, Key: en.Key}
	set := func(state, reason, fix string) (Step, bool) {
		s.Rendering.State, s.Rendering.Fix = state, fix
		if reason != "" {
			pl.skip(en.Path, reason, fix)
		}
		return s, true
	}
	switch en.Class {
	case inventory.HubAdopted:
		s.Rendering.Ownership = "file"
		if en.Key != "" {
			// A keyed record is a native value when an enabled native
			// target of its tool reads that key back from that file
			// (the inventory key of a native value is its read-back key).
			s.Rendering.Ownership = "entry"
			if _, err := nativeTargetFor(pl.e, ds, tool, r.Kind, r.ID, en.Path, en.Key); err == nil {
				s.Rendering.Ownership = "native"
			}
		}
		s.Action = ActionRelease
		return set(StatePending, "", "")
	case inventory.HubFile:
		s.Rendering.Ownership = "file"
	case inventory.HubBlock:
		s.Rendering.Ownership = "block"
	case inventory.HubEntry:
		s.Rendering.Ownership = "entry"
		return pl.orphanEntry(s, en, ds)
	case inventory.HubNative:
		s.Rendering.Ownership = "native"
		return pl.orphanNative(s, en, ds)
	default:
		return s, false
	}
	fixRelease := "cairn config release " + ref
	m, err := targetFor(pl.e, ds, en.Path)
	if err != nil || m.Sub != "" || en.Key != "" {
		if err == nil {
			err = errors.New("not a target path")
		}
		return set(StateUnsupported, "orphaned output: "+safeMsg(err), fixRelease)
	}
	s.Desired = Desired{Resolved: m.Resolved}
	overwrite := slices.Contains(pl.f.Overwrite, en.Path)
	decide := func(owned bool, hasOutput bool) (Step, bool) {
		switch {
		case !hasOutput || owned || overwrite:
			s.Action = ActionRemove
			if !owned && hasOutput {
				return set(StateEdited, "", "")
			}
			return set(StatePending, "", "")
		}
		return set(StateEdited, "", "cairn config apply --overwrite "+en.Path)
	}
	if m.Target.Format == "dir" {
		tree, state, why := readDirState(m.Base, m.Rel)
		if state != "" {
			return set(state, why, fixDoctor)
		}
		s.curHash = treeHash(tree)
		s.Current = FileState{Exists: len(tree) > 0}
		if len(tree) > 0 {
			s.setDiff(en.Path, treeText(tree), true, nil, false)
			if !dirWritable(m.Resolved) {
				return set(StateReadOnly, readOnlyReason, fixDoctor)
			}
		}
		return decide(s.curHash == en.SHA256, len(tree) > 0)
	}
	st, err := pl.inspect(m.Resolved)
	s.Current = st
	switch {
	case err != nil:
		return set(StateMalformed, "cannot read: "+safeMsg(err), fixDoctor)
	case st.Problem == "symlinked":
		return set(StateSymlinked, "symlinked; add the link's root to confighub.follow_roots", fixDoctor)
	case st.Problem == "too-large", st.Problem == "not-a-file", st.Problem == "base missing":
		return set(StateMalformed, st.Problem, fixDoctor)
	}
	if !st.Exists {
		return decide(true, false)
	}
	if st.Problem == "read-only" {
		return set(StateReadOnly, readOnlyReason, fixDoctor)
	}
	norm := Normalize(st.Data)
	if en.Class == inventory.HubFile {
		s.setDiff(en.Path, norm, true, nil, false)
		return decide(ContentHash(st.Data) == en.SHA256, true)
	}
	h, found, ferr := blockHash(st.Data)
	if ferr != nil {
		return set(StateMalformed, ferr.Error(), fixDoctor)
	}
	if !found {
		return decide(true, false)
	}
	sep, _ := mdblock.ParseSep(en.Sep)
	after, _ := mdblock.Remove(st.Data, sep)
	s.setDiff(en.Path, norm, true, Normalize(after), len(after) > 0 || !en.Created)
	return decide(h == en.SHA256, true)
}

// OwnedBy lists the targets (path, plus "#key" for an entry) cairn holds an
// ownership record of for item ref, in inventory order. It reads only.
func OwnedBy(e Env, ref Ref) ([]string, error) {
	ts, err := OwnedTargets(e, ref)
	var out []string
	for _, t := range ts {
		out = append(out, t.Target)
	}
	return out, err
}

// OwnedTarget is one target cairn holds a record of for an item; Adopted
// output existed before cairn, so rm only releases it.
type OwnedTarget struct {
	Target  string
	Adopted bool
}

// OwnedTargets is OwnedBy with whether each target was adopted.
func OwnedTargets(e Env, ref Ref) ([]OwnedTarget, error) {
	inv, err := loadOwned(e)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInventoryCorrupt, safeMsg(err))
	}
	var out []OwnedTarget
	for _, en := range inv.Entries {
		if isHubClass(en.Class) && policyHas(en.Policy, ref.String()) {
			p := en.Path
			if en.Key != "" {
				p += "#" + en.Key
			}
			out = append(out, OwnedTarget{Target: p, Adopted: en.Class == inventory.HubAdopted})
		}
	}
	return out, nil
}

// orphanEntry plans the removal of an entry of an item gone from the hub:
// the entry at the recorded hash (or already gone) is removed, one that
// differs is edited (removed only with --overwrite); the key must be one
// a currently enabled entry target produces in that file.
func (pl *planner) orphanEntry(s Step, en inventory.Entry, ds []Descriptor) (Step, bool) {
	set := func(state, reason, fix string) (Step, bool) {
		s.Rendering.State, s.Rendering.Fix = state, fix
		if reason != "" {
			pl.skip(en.Path, reason, fix)
		}
		return s, true
	}
	_, ref, _ := parsePolicy(en.Policy)
	fixRelease := "cairn config release " + ref
	m, err := anyEntryTargetFor(pl.e, ds, en.Path, en.Key)
	if err != nil {
		return set(StateUnsupported, "orphaned output: "+safeMsg(err), fixRelease)
	}
	s.Desired = Desired{Resolved: m.Resolved}
	st, err := pl.inspect(m.Resolved)
	s.Current = st
	switch {
	case err != nil:
		return set(StateMalformed, "cannot read: "+safeMsg(err), fixDoctor)
	case st.Problem == "symlinked":
		return set(StateSymlinked, "symlinked; add the link's root to confighub.follow_roots", fixDoctor)
	case st.Problem == "too-large", st.Problem == "not-a-file", st.Problem == "base missing":
		return set(StateMalformed, st.Problem, fixDoctor)
	}
	if !st.Exists {
		s.Action = ActionRemove
		return set(StatePending, "", "")
	}
	format := docFormat(m.Target, m.Rel)
	label := en.Path + "#" + en.Key
	if event, _, hook := parseHookKey(en.Key); hook {
		// A hook element is found by its recorded hash; one edited by hand
		// is not cairn's any more: the record is dropped, the element kept.
		if _, err := parseDoc(format, st.Data); err != nil {
			return set(StateMalformed, label+": "+err.Error(), fixDoctor)
		}
		rec := parseEntryRec(en.Sep)
		if elemAt(st.Data, hookPointer(event), en.SHA256, rec.Wrote) {
			if st.Problem == "read-only" {
				return set(StateReadOnly, readOnlyReason, fixDoctor)
			}
			if i, ok, _ := jsonedit.FindElemWritten(st.Data, hookPointer(event), en.SHA256, wrote2(rec.Wrote)); ok {
				if raw, ok, _ := jsonedit.Get(st.Data, hookPointer(event)+"/"+strconv.Itoa(i)); ok {
					s.setDiff(label, append(append([]byte(nil), raw...), '\n'), true, nil, false)
				}
			}
		}
		s.Action = ActionRemove
		return set(StatePending, "", "")
	}
	cur, present, err := entryValue(format, st.Data, en.Key)
	if err != nil {
		return set(StateMalformed, label+": "+entryReason(err), fixDoctor)
	}
	if !present {
		s.Action = ActionRemove
		return set(StatePending, "", "")
	}
	if st.Problem == "read-only" {
		return set(StateReadOnly, readOnlyReason, fixDoctor)
	}
	if _, _, err := entryDelete(format, st.Data, en.Key, parseEntryRec(en.Sep)); err != nil {
		return set(StateMalformed, label+": "+entryReason(err), fixDoctor)
	}
	s.setDiff(label, pretty(cur), true, nil, false)
	h := ValueHash(cur)
	switch {
	case h != "" && h == en.SHA256:
		s.Action = ActionRemove
		return set(StatePending, "", "")
	case slices.Contains(pl.f.Overwrite, en.Path):
		s.Action = ActionRemove
		return set(StateEdited, "", "")
	}
	return set(StateEdited, "", "cairn config apply --overwrite "+en.Path)
}

// orphanNative plans the removal of a native value of an item gone from
// the hub: the tool's remove command runs when the value read back is the
// recorded one (a value already gone only drops the record); one that
// differs is edited (removed only with --overwrite). The path and key
// must be what a currently enabled native target of the record's tool
// reads back for that item.
func (pl *planner) orphanNative(s Step, en inventory.Entry, ds []Descriptor) (Step, bool) {
	set := func(state, reason, fix string) (Step, bool) {
		s.Rendering.State, s.Rendering.Fix = state, fix
		if reason != "" {
			pl.skip(en.Path, reason, fix)
		}
		return s, true
	}
	_, ref, tool := parsePolicy(en.Policy)
	fixRelease := "cairn config release " + ref
	n, err := nativeTargetFor(pl.e, ds, tool, s.Item.Ref.Kind, s.Item.Ref.ID, en.Path, en.Key)
	if err != nil {
		return set(StateUnsupported, "orphaned output: "+safeMsg(err), fixRelease)
	}
	s.Desired = Desired{Resolved: n.target}
	s.readBack, s.nativeBin = n.rb, n.bin
	s.Rendering.Scope = n.t.Scope
	st, err := pl.inspect(n.rb)
	s.Current = st
	switch {
	case err != nil:
		return set(StateMalformed, "cannot read: "+safeMsg(err), fixDoctor)
	case st.Problem == "symlinked":
		return set(StateSymlinked, "symlinked; add the link's root to confighub.follow_roots", fixDoctor)
	case st.Problem == "too-large":
		return set(StateTooLarge, "larger than 8 MiB", fixDoctor)
	case st.Problem == "not-a-file", st.Problem == "base missing":
		return set(StateMalformed, st.Problem, fixDoctor)
	}
	label := en.Path + "#" + en.Key
	var cur any
	present := false
	if st.Exists {
		if cur, present, err = entryValue(docFormat(n.rb.Target, n.rb.Rel), st.Data, en.Key); err != nil {
			return set(StateMalformed, label+": "+entryReason(err), fixDoctor)
		}
	}
	if n.gone(cur, present) {
		s.Action = ActionRemove
		return set(StatePending, "", "")
	}
	s.setDiff(label, pretty(cur), true, nil, false)
	switch h := ValueHash(cur); {
	case h != "" && h == en.SHA256:
		s.Action = ActionRemove
		return set(StatePending, "", "")
	case slices.Contains(pl.f.Overwrite, en.Path):
		s.Action = ActionRemove
		return set(StateEdited, "", "")
	}
	return set(StateEdited, "", "cairn config apply --overwrite "+en.Path)
}

// revokeItemTrust deletes every approval of ref in layer (each tool); it
// runs under the confighub lock and returns what to record.
func revokeItemTrust(e Env, layer string, ref Ref) (*history.FileChange, []Op, error) {
	items, err := NewTrustStore(e).All()
	if err != nil {
		return nil, nil, err
	}
	set := map[string]string{}
	for k := range items {
		if l, r, _ := parsePolicy(k); r == ref.String() && (layer == "" || l == layer) {
			set[k] = ""
		}
	}
	return recordTrust(e, set)
}
