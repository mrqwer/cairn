package confighub

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/mrqwer/cairn/internal/confighub/mdblock"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/history"
	"github.com/mrqwer/cairn/internal/inventory"
	"github.com/mrqwer/cairn/internal/ui"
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
// layer's hub.toml (the block-of-lines remover, checked by parsing before
// and after), the hub is reloaded and planned, and every target the item
// owned is brought in line: created files and skill directories deleted,
// blocks removed (or rewritten without the item's section), adopted output
// only released, edited output skipped. One config.rm event records
// hub.toml and the targets, so undo puts both back.
func Remove(ctx context.Context, h Hub, ref Ref, hs history.Store) (Result, error) {
	var res Result
	if err := ctx.Err(); err != nil {
		return res, err
	}
	var layer Layer
	for _, it := range h.Items {
		if it.Ref.String() == ref.String() {
			for _, l := range h.Layers {
				if l.Name == it.Layer {
					layer = l
				}
			}
		}
	}
	if h.Broken {
		return res, ErrHubInvalid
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
	if err := writeAtomic(layer.Dir, hubFileName, edited); err != nil {
		return res, fmt.Errorf("write %s: %s", cleanLine(layer.File), safeMsg(err))
	}
	files := []written{{base: layer.Dir, rel: hubFileName,
		fc: history.FileChange{Path: layer.File, Before: data, After: edited, BeforeExists: true, AfterExists: true}}}
	ops := []Op{{Item: layer.Name + ":" + ref.String(), Path: layer.File, Ownership: OwnHub,
		BeforeHash: ContentHash(data), AfterHash: ContentHash(edited), BeforeExists: true, AfterExists: true}}

	affected := map[string]bool{}
	for _, en := range inv.Entries {
		if isHubClass(en.Class) && policyHas(en.Policy, ref.String()) {
			affected[en.Path+"\x00"+en.Key] = true
		}
	}
	if len(affected) > 0 {
		nh, _ := Load(e)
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

// RemoveHubItem cuts item ref out of a hub.toml: a table item is its
// header line through the line before the next header, together with its
// sub-tables; a setting is its single key line in [setting.<tool>]. Every
// other byte stays. The result must parse to the original document minus
// exactly that item, else nothing is changed (ErrNotSurgical): an item
// declared inline, by dotted keys or across lines is not cut.
func RemoveHubItem(data []byte, ref Ref) ([]byte, error) {
	lines := bytes.SplitAfter(data, []byte("\n"))
	var path []string
	setting := ref.Kind == KindSetting
	switch {
	case setting:
		path = []string{KindSetting, ref.Tool}
	case IsPerTool(ref.Kind):
		path = []string{ref.Kind, ref.Tool, ref.ID}
	default:
		path = []string{ref.Kind, ref.ID}
	}
	var out [][]byte
	cut := false
	inTable, inTarget := false, false
	for _, l := range lines {
		if hdr, isHdr := tableHeader(l); isHdr {
			inTarget = hdr != nil && hasPrefix(hdr, path) && (setting && len(hdr) == len(path) || !setting)
			inTable = inTarget
		}
		switch {
		case inTable && !setting:
			cut = true
			continue
		case inTarget && setting:
			if k, ok := keyOf(l); ok && k == ref.ID {
				cut = true
				continue
			}
		}
		out = append(out, l)
	}
	if !cut {
		return nil, ErrNotSurgical
	}
	res := bytes.Join(out, nil)
	var before, after map[string]any
	if toml.Unmarshal(data, &before) != nil || toml.Unmarshal(res, &after) != nil {
		return nil, ErrNotSurgical
	}
	full := append(append([]string(nil), path...), ref.ID)
	if setting {
		path = full
	}
	if !deleteAt(before, path) {
		return nil, ErrNotSurgical
	}
	// A table left empty by the cut exists only if a header of its own
	// still declares it.
	for i := len(path) - 1; i > 0 && !reflect.DeepEqual(before, after); i-- {
		if m, ok := lookupMap(before, path[:i]); !ok || len(m) > 0 || !deleteAt(before, path[:i]) {
			break
		}
	}
	if !reflect.DeepEqual(before, after) {
		return nil, ErrNotSurgical
	}
	return res, nil
}

// lookupMap is the table at path.
func lookupMap(m map[string]any, path []string) (map[string]any, bool) {
	for _, p := range path {
		next, ok := m[p].(map[string]any)
		if !ok {
			return nil, false
		}
		m = next
	}
	return m, true
}

// tableHeader parses a "[a.b.c]" line (a trailing comment allowed);
// isHdr is true for any table or array-of-tables header line, segs nil
// for an array of tables or one it cannot read.
func tableHeader(l []byte) (segs []string, isHdr bool) {
	s := strings.TrimSpace(string(l))
	if !strings.HasPrefix(s, "[") {
		return nil, false
	}
	if strings.HasPrefix(s, "[[") {
		return nil, true
	}
	end := strings.IndexByte(s, ']')
	if end < 0 {
		return nil, true
	}
	if rest := strings.TrimSpace(s[end+1:]); rest != "" && !strings.HasPrefix(rest, "#") {
		return nil, true
	}
	for _, p := range strings.Split(s[1:end], ".") {
		p = strings.TrimSpace(p)
		if len(p) >= 2 && (p[0] == '"' && p[len(p)-1] == '"' || p[0] == '\'' && p[len(p)-1] == '\'') {
			p = p[1 : len(p)-1]
		}
		segs = append(segs, p)
	}
	return segs, true
}

// keyOf is the bare or quoted key of a "key = value" line.
func keyOf(l []byte) (string, bool) {
	s := strings.TrimSpace(string(l))
	k, _, ok := strings.Cut(s, "=")
	if !ok {
		return "", false
	}
	k = strings.TrimSpace(k)
	if len(k) >= 2 && (k[0] == '"' && k[len(k)-1] == '"' || k[0] == '\'' && k[len(k)-1] == '\'') {
		k = k[1 : len(k)-1]
	}
	return k, true
}

func hasPrefix(s, p []string) bool {
	if len(s) < len(p) {
		return false
	}
	for i := range p {
		if s[i] != p[i] {
			return false
		}
	}
	return true
}

// deleteAt removes the value at path from nested tables.
func deleteAt(m map[string]any, path []string) bool {
	for i, p := range path {
		if i == len(path)-1 {
			if _, ok := m[p]; !ok {
				return false
			}
			delete(m, p)
			return true
		}
		next, ok := m[p].(map[string]any)
		if !ok {
			return false
		}
		m = next
	}
	return false
}

// hubMissing reports whether the user layer's hub.toml is absent.
func hubMissing(h Hub) bool {
	if len(h.Layers) == 0 {
		return false
	}
	_, err := os.Lstat(h.Layers[0].File)
	return errors.Is(err, fs.ErrNotExist)
}

// itemPresent reports whether the hub still has item ref for tool.
func (pl *planner) itemPresent(ref, tool string) bool {
	for _, it := range pl.h.Items {
		if it.Ref.String() == ref && slices.Contains(it.Tools, tool) {
			return true
		}
	}
	return false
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
	total, gone := map[string]bool{}, map[string]bool{}
	var held []string
	for _, en := range pl.owned.Entries {
		if !isHubClass(en.Class) {
			continue
		}
		for _, rt := range policyRefs(en.Policy) {
			total[rt[0]] = true
		}
		if produced[en.Path+"\x00"+en.Key] {
			continue
		}
		present := false
		for _, rt := range policyRefs(en.Policy) {
			present = present || pl.itemPresent(rt[0], rt[1])
		}
		if present {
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
				for _, rt := range policyRefs(en.Policy) {
					if !pl.itemPresent(rt[0], rt[1]) {
						gone[rt[0]] = true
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
	if n := len(gone); n > 0 && !pl.f.PruneAll && (n == len(total) || 2*n > len(total)) {
		msg := fmt.Sprintf("apply would remove the output of %d of %d managed items at once; nothing is removed without --prune-all (was hub.toml emptied or replaced by mistake?)", n, len(total))
		for i := range out {
			if out[i].Action == ActionRemove || out[i].Action == ActionRelease {
				out[i].Action = ActionSkip
				out[i].Rendering.Fix = "cairn config apply --prune-all"
			}
		}
		pl.p.Problems = append(pl.p.Problems, Problem{File: hubFileName, Msg: msg})
		if pl.p.refuse == nil {
			pl.p.refuse = fmt.Errorf("%w: %s", ErrMassRemoval, msg)
		}
	}
	return out
}

// missingLayer is the first layer named by a policy that the hub does not
// have with an existing hub.toml ("" when all are there).
func (pl *planner) missingLayer(policy string) string {
	for _, k := range strings.Fields(policy) {
		name, _, _ := strings.Cut(k, ":")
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
		switch {
		case strings.HasPrefix(en.Key, "native:"):
			s.Rendering.Ownership = "native"
		case en.Key != "":
			s.Rendering.Ownership = "entry"
		}
		s.Action = ActionRelease
		return set(StatePending, "", "")
	case inventory.HubFile:
		s.Rendering.Ownership = "file"
	case inventory.HubBlock:
		s.Rendering.Ownership = "block"
	default:
		return s, false // entries and native values: later tasks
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
	inv, err := loadOwned(e)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrInventoryCorrupt, safeMsg(err))
	}
	var out []string
	for _, en := range inv.Entries {
		if isHubClass(en.Class) && policyHas(en.Policy, ref.String()) {
			p := en.Path
			if en.Key != "" {
				p += "#" + en.Key
			}
			out = append(out, p)
		}
	}
	return out, nil
}
