package confighub

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/confighub/tomledit"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/pelletier/go-toml/v2"
)

// ErrNotOneToOne: a target whose bytes map back to more than one hub
// source (Codex rules folded into its context block, an AGENTS.md block
// shared by Codex and agy) cannot be captured back.
var ErrNotOneToOne = errors.New("not a one-to-one mapping")

// capture is the hub side of a capture back: hub files to rewrite per
// layer directory (nil: delete) and the hub.toml documents edited.
type capture struct {
	h     Hub
	files map[[2]string][]byte // {layer dir, rel} → new bytes, nil deletes
	docs  map[string][]byte    // layer dir → hub.toml
	order [][2]string
}

func (c *capture) layer(name string) (Layer, error) {
	for _, l := range c.h.Layers {
		if l.Name == name {
			return l, nil
		}
	}
	return Layer{}, fmt.Errorf("no hub layer %q", name)
}

func (c *capture) set(dir, rel string, data []byte) {
	k := [2]string{dir, rel}
	if _, ok := c.files[k]; !ok {
		c.order = append(c.order, k)
	}
	c.files[k] = data
}

func (c *capture) doc(l Layer) ([]byte, error) {
	if d, ok := c.docs[l.Dir]; ok {
		return d, nil
	}
	data, _, err := fsx.Root{}.ReadFileBeneath(l.Dir, hubFileName, maxHubFile)
	if err != nil {
		return nil, fmt.Errorf("read %s: %s", ui.SafeLine(l.File), safeMsg(err))
	}
	c.docs[l.Dir] = data
	return data, nil
}

// CaptureBack makes the present content of a target the hub's source
// (cairn config adopt --from, spec 9): an edited block (each section back
// into its context file), file, skill directory or entry (also one that is
// a conflict: the tool's own value under the hub item's name). The hub
// sources are rewritten (hub.toml with tomledit), the ownership records
// take the present hash, and no tool file is touched. Refused for a block
// that is not one-to-one (folded rules, a block shared by two tools) and
// for a value cairn would render differently. Under the confighub lock;
// one config.adopt event.
func CaptureBack(ctx context.Context, h Hub, path string, hs history.Store) (Result, error) {
	var res Result
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if h.Broken {
		return res, ErrHubInvalid
	}
	path = filepath.Clean(path)
	p, err := BuildPlan(ctx, h, Filter{NoOrphans: true})
	if err != nil {
		return res, err
	}
	var at, todo []Step
	for _, s := range p.Steps {
		if s.Rendering.Path != path {
			continue
		}
		at = append(at, s)
		st := s.Rendering.State
		if st == StateEdited || st == StateConflict && s.Rendering.Ownership != "block" {
			todo = append(todo, s)
		}
	}
	switch {
	case len(at) == 0:
		return res, fmt.Errorf("no hub item renders %s (see: cairn config status)", ui.SafeLine(path))
	case len(todo) == 0:
		return res, fmt.Errorf("nothing to capture at %s: it is not edited (see: cairn config status)", ui.SafeLine(path))
	}
	if err := captureCheck(at, todo); err != nil {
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
	s0 := todo[0]
	if !captureUnchanged(s0) {
		return res, fmt.Errorf("%s: %w", ui.SafeLine(path), ErrChanged)
	}
	c := &capture{h: h, files: map[[2]string][]byte{}, docs: map[string][]byte{}}
	var recs []inventory.Entry
	switch {
	case s0.Rendering.Ownership == "block":
		rec, err := c.block(at, inv)
		if err != nil {
			return res, err
		}
		recs = append(recs, rec)
	case s0.Desired.Resolved.Target.Format == "dir", s0.Rendering.Ownership == "file":
		rec, err := c.file(s0, inv)
		if err != nil {
			return res, err
		}
		recs = append(recs, rec)
	default:
		for _, s := range todo {
			rec, err := c.entry(s, p.descs, inv)
			if err != nil {
				return res, err
			}
			recs = append(recs, rec)
		}
	}

	var wr []written
	var ops []Op
	fail := func(err error) (Result, error) {
		if theirs, ours := rollback(wr); len(theirs)+len(ours) > 0 {
			return Result{}, fmt.Errorf("%w; and these hub files could not be put back: %s", err, strings.Join(append(theirs, ours...), ", "))
		}
		return Result{}, err
	}
	item := s0.Item.Layer + ":" + s0.Item.Ref.String()
	write := func(dir, rel string, data []byte) error {
		before, ok, st, why := readState(dir, rel)
		if st != "" {
			return fmt.Errorf("%s: %s", ui.SafeLine(filepath.Join(dir, rel)), why)
		}
		if ok == (data != nil) && bytes.Equal(before, data) {
			return nil
		}
		var err error
		top := ""
		switch {
		case data == nil:
			err = fsx.Root{}.RemoveBeneath(dir, rel)
		case !ok:
			top = newDirs(dir, rel)
			err = createHub(dir, rel, data)
		default:
			err = writeAtomic(dir, rel, data)
		}
		if err != nil {
			return fmt.Errorf("write %s: %s", ui.SafeLine(filepath.Join(dir, rel)), safeMsg(err))
		}
		p := filepath.Join(dir, rel)
		wr = append(wr, written{base: dir, rel: rel, top: top, topNew: top != "",
			fc: history.FileChange{Path: p, Before: before, After: data, BeforeExists: ok, AfterExists: data != nil}})
		ops = append(ops, Op{Item: item, Path: p, Ownership: OwnHub, BeforeHash: fileHash(before, ok), BeforeExists: ok,
			AfterHash: fileHash(data, data != nil), AfterExists: data != nil})
		return nil
	}
	for _, k := range c.order {
		if err := write(k[0], k[1], c.files[k]); err != nil {
			return fail(err)
		}
	}
	for _, dir := range sortedKeys(c.docs) {
		if err := write(dir, hubFileName, c.docs[dir]); err != nil {
			return fail(err)
		}
	}
	if len(wr) == 0 && !slices.ContainsFunc(recs, func(r inventory.Entry) bool {
		prev, ok := inv.GetKey(r.Path, r.Key)
		return !ok || prev != r
	}) {
		return res, ErrUnchanged
	}
	nh, ps := Load(e)
	if nh.Broken {
		var msgs []string
		for _, p := range ps {
			if !p.Warn {
				msgs = append(msgs, p.String())
			}
		}
		return fail(fmt.Errorf("the captured hub does not load (%s); nothing was changed", strings.Join(msgs, "; ")))
	}
	for _, rec := range recs {
		prev, owned := inv.GetKey(rec.Path, rec.Key)
		inv.Upsert(rec)
		ops = append(ops, Op{Item: rec.Policy, Tool: s0.Rendering.Tool, Path: rec.Path, Key: rec.Key, Ownership: OwnAdopt,
			BeforeHash: rec.SHA256, AfterHash: rec.SHA256, BeforeExists: true, AfterExists: true,
			InvBefore: recordOf(prev, owned), InvAfter: recordOf(rec, true)})
	}
	np, err := buildPlan(context.WithoutCancel(ctx), nh, Filter{NoOrphans: true}, inv)
	if err != nil {
		return fail(err)
	}
	for _, s := range todo {
		var got *Step
		for i := range np.Steps {
			n := &np.Steps[i]
			if n.Item.Ref == s.Item.Ref && n.Rendering.Tool == s.Rendering.Tool && n.Rendering.Path == s.Rendering.Path && n.Rendering.Key == s.Rendering.Key {
				got = n
			}
		}
		ok := func(st string) bool { return st == StateInSync || st == StatePending }
		if got == nil || !ok(got.Rendering.State) && (!got.gated || !ok(got.gatedState)) {
			state := "gone"
			if got != nil {
				state = got.Rendering.State
			}
			return fail(fmt.Errorf("%s: after capturing it would be %s; nothing was changed", cleanLine(s.Item.Ref.String()), state))
		}
		res.Written = append(res.Written, got.Rendering)
	}
	return commit(e, hs, inv, KindAdopt, "adopt --from "+path, wr, ops, &res)
}

// captureCheck refuses what is not one-to-one.
func captureCheck(at, todo []Step) error {
	var tools []string
	for _, s := range at {
		if s.Rendering.Ownership == "block" {
			tools = append(tools, s.Rendering.Tool)
		}
	}
	slices.Sort(tools)
	tools = slices.Compact(tools)
	for _, s := range todo {
		switch {
		case s.Rendering.Ownership == "block" && slices.ContainsFunc(at, func(x Step) bool { return x.Item.Ref.Kind == KindRule }):
			return fmt.Errorf("%w: %s holds rules folded into its block, which map back to no one file; edit the hub's rules/<id>.md instead",
				ErrNotOneToOne, ui.SafeLine(s.Rendering.Path))
		case s.Rendering.Ownership == "block" && (len(tools) > 1 || len(s.Desired.Resolved.Target.SharedWith) > 0):
			return fmt.Errorf("%w: the block in %s is shared by several tools; edit the hub's context files instead",
				ErrNotOneToOne, ui.SafeLine(s.Rendering.Path))
		case s.noOverwrite:
			return fmt.Errorf("%w: cannot tell which hook element in %s is cairn's; edit the hub instead", ErrNotOneToOne, ui.SafeLine(s.Rendering.Path))
		case s.Item.Layer == LayerRepo:
			return fmt.Errorf("%s is proposed by a repository; it is not captured back", cleanLine(s.Item.Ref.String()))
		case s.Item.Layer == LayerProject:
			return fmt.Errorf("%w: %s is a project override; edit its source below the hub's projects directory instead",
				ErrNotOneToOne, cleanLine(s.Item.Ref.String()))
		}
	}
	return nil
}

// captureUnchanged re-reads the target and compares it with what the plan
// read (compare-and-swap).
func captureUnchanged(s Step) bool {
	r := s.Desired.Resolved
	if s.readBack.Abs != "" {
		r = s.readBack
	}
	if r.Target.Format == "dir" {
		tree, err := readTree(r.Base, r.Rel)
		return err == nil && treeHash(tree) == s.curHash
	}
	data, ok, st, _ := readState(r.Base, r.Rel)
	return st == "" && ok == s.Current.Exists && bytes.Equal(data, s.Current.Data)
}

// record is the ownership record of a captured target: the one there with
// the present hash, or a new adopted one (the tool's own bytes).
func record(inv *inventory.Inventory, s Step, hash string) inventory.Entry {
	prev, owned := inv.GetKey(s.Rendering.Path, s.Rendering.Key)
	if !owned {
		return inventory.Entry{Path: s.Rendering.Path, Key: s.Rendering.Key, Class: inventory.HubAdopted, Policy: itemKey(s), SHA256: hash}
	}
	prev.SHA256 = hash
	if strings.HasPrefix(prev.Sep, entrySepPrefix) {
		// The bytes written and the approval they were written under
		// describe the old value, not the captured one.
		r := parseEntryRec(prev.Sep)
		r.Wrote, r.Trust = "", ""
		prev.Sep = r.String()
	}
	return prev
}

// block captures every section of an edited block into its context file.
func (c *capture) block(at []Step, inv *inventory.Inventory) (inventory.Entry, error) {
	s0 := at[0]
	secs, order, ok := blockSections(s0.Current.Data)
	if !ok {
		return inventory.Entry{}, fmt.Errorf("%s: the block cannot be split into its sections; edit the hub instead", ui.SafeLine(s0.Rendering.Path))
	}
	_, want, ok := blockSections(s0.Desired.Bytes)
	if !ok || !slices.Equal(order, want) {
		return inventory.Entry{}, fmt.Errorf("%w: sections of the block in %s were added, removed or reordered by hand; edit the hub instead",
			ErrNotOneToOne, ui.SafeLine(s0.Rendering.Path))
	}
	done := map[string]bool{}
	for _, s := range at {
		it := s.Item
		if it.Ref.Kind != KindContext || done[it.Ref.ID] {
			continue
		}
		done[it.Ref.ID] = true
		l, err := c.layer(it.Layer)
		if err != nil {
			return inventory.Entry{}, err
		}
		c.set(l.Dir, it.Body, textBody(secs[it.Ref.ID]))
	}
	h, _, err := blockHash(s0.Current.Data)
	if err != nil {
		return inventory.Entry{}, err
	}
	return record(inv, s0, h), nil
}

// stripHeader takes cairn's managed-by line out of a file it rendered.
func stripHeader(b []byte, rel string) []byte {
	fm, rest := splitFrontmatter(Normalize(b))
	rest = bytes.TrimPrefix(rest, []byte(headerFor(rel)))
	return append(append([]byte(nil), fm...), rest...)
}

// file captures an edited file or skill directory into its source.
func (c *capture) file(s Step, inv *inventory.Inventory) (inventory.Entry, error) {
	it := s.Item
	l, err := c.layer(it.Layer)
	if err != nil {
		return inventory.Entry{}, err
	}
	prev, owned := inv.GetKey(s.Rendering.Path, "")
	adopted := owned && prev.Class == inventory.HubAdopted
	r := s.Desired.Resolved
	if r.Target.Format == "dir" {
		tree, err := readTree(r.Base, r.Rel)
		if err != nil {
			return inventory.Entry{}, fmt.Errorf("%s: %s", ui.SafeLine(s.Rendering.Path), safeMsg(err))
		}
		src := map[string][]byte{}
		for n, b := range tree {
			if n == "SKILL.md" && !adopted {
				b = stripHeader(b, n)
			}
			src[n] = b
		}
		old, err := readTree(l.Dir, "skills/"+it.Ref.ID)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return inventory.Entry{}, fmt.Errorf("hub skills/%s: %s", ui.SafeLine(it.Ref.ID), safeMsg(err))
		}
		for _, n := range sortedKeys(src) {
			c.set(l.Dir, "skills/"+it.Ref.ID+"/"+n, src[n])
		}
		for _, n := range sortedKeys(old) {
			if _, ok := src[n]; !ok {
				c.set(l.Dir, "skills/"+it.Ref.ID+"/"+n, nil)
			}
		}
		return record(inv, s, DirHash(tree)), nil
	}
	if len(it.Paths) > 0 {
		return inventory.Entry{}, fmt.Errorf("%w: %s gets the rule's paths rendered into it; edit the hub's %s instead",
			ErrNotOneToOne, ui.SafeLine(s.Rendering.Path), ui.SafeLine(it.Body))
	}
	body := s.Current.Data
	if !adopted {
		body = stripHeader(body, r.Rel)
	}
	c.set(l.Dir, it.Body, body)
	return record(inv, s, ContentHash(s.Current.Data)), nil
}

// tableFields are the keys of an item table that capture back rewrites;
// tools, order, file and anything else stay as the user wrote them.
var tableFields = []string{"command", "args", "env", "url", "headers", "event", "matcher", "source", "marketplace"}

// entry captures an edited or conflicting entry into its item's
// declaration in hub.toml.
func (c *capture) entry(s Step, ds []Descriptor, inv *inventory.Inventory) (inventory.Entry, error) {
	label := ui.SafeLine(s.Rendering.Path + "#" + s.Rendering.Key)
	var d Descriptor
	for _, x := range ds {
		if x.Tool == s.Rendering.Tool {
			d = x
		}
	}
	t := s.Desired.Resolved.Target
	var v any
	var present bool
	if event, _, hook := parseHookKey(s.Rendering.Key); hook {
		hooks, err := memberOf("json", s.Current.Data, "hooks")
		arr, _ := hooks[event].([]any)
		if err != nil || s.ElementIndex < 0 || s.ElementIndex >= len(arr) {
			return inventory.Entry{}, fmt.Errorf("%s: the element is not there; edit the hub instead", label)
		}
		v, present = arr[s.ElementIndex], true
	} else {
		r := s.Desired.Resolved
		if s.readBack.Abs != "" {
			r = s.readBack
		}
		var err error
		if v, present, err = entryValue(docFormat(r.Target, r.Rel), s.Current.Data, s.Rendering.Key); err != nil {
			return inventory.Entry{}, fmt.Errorf("%s: %s", label, entryReason(err))
		}
	}
	if !present {
		return inventory.Entry{}, fmt.Errorf("%s: nothing there to capture", label)
	}
	f := Found{Tool: s.Rendering.Tool, Kind: s.Item.Ref.Kind, ID: s.Item.Ref.ID, ref: s.Item.Ref, src: scanSource{event: s.Item.Event}}
	it, is := inverseOf(d, t, s.Desired.Resolved, &f, v)
	switch {
	case is.secret != "":
		return inventory.Entry{}, fmt.Errorf("cannot capture %s: %s: %s", label, VerdictSecret, cleanLine(is.secret))
	case is.unsup != "":
		return inventory.Entry{}, fmt.Errorf("cannot capture %s: %s", label, cleanLine(is.unsup))
	}
	l, err := c.layer(s.Item.Layer)
	if err != nil {
		return inventory.Entry{}, err
	}
	doc, err := c.doc(l)
	if err != nil {
		return inventory.Entry{}, err
	}
	if doc, err = redeclare(doc, *it); err != nil {
		return inventory.Entry{}, fmt.Errorf("cannot rewrite %s in %s: %s", cleanLine(s.Item.Ref.String()), ui.SafeLine(l.File), safeMsg(err))
	}
	c.docs[l.Dir] = doc
	return record(inv, s, ValueHash(v)), nil
}

// redeclare replaces the fields of it's declaration in a hub.toml with
// tomledit (checked by its invariant), keeping the keys capture does not
// own (tools, order, ...).
func redeclare(doc []byte, it Item) ([]byte, error) {
	tablePath, body, err := hubTable(it)
	if err != nil {
		return nil, err
	}
	if it.Ref.Kind == KindSetting {
		out, err := tomledit.SetKey(doc, tablePath, tomledit.Path(it.Ref.ID), body)
		if errors.Is(err, tomledit.ErrUnchanged) {
			return doc, nil
		}
		return out, err
	}
	var top map[string]any
	if err := toml.Unmarshal(doc, &top); err != nil {
		return nil, err
	}
	segs := []string{it.Ref.Kind, it.Ref.ID}
	if IsPerTool(it.Ref.Kind) {
		segs = []string{it.Ref.Kind, it.Ref.Tool, it.Ref.ID}
	}
	var cur any = top
	for _, s := range segs {
		m, _ := cur.(map[string]any)
		cur = m[s]
	}
	old, ok := cur.(map[string]any)
	if !ok {
		return nil, errors.New("the item is not declared as a table")
	}
	var fresh map[string]any
	if err := toml.Unmarshal(body, &fresh); err != nil {
		return nil, err
	}
	m := map[string]any{}
	for k, v := range old {
		if !slices.Contains(tableFields, k) {
			m[k] = v
		}
	}
	for _, k := range tableFields {
		if v, ok := fresh[k]; ok {
			m[k] = v
		}
	}
	nb, err := tomledit.RenderTable(tablePath, m, hubTableOrder)
	if err != nil {
		return nil, err
	}
	out, err := tomledit.SetTable(doc, tablePath, nb)
	if errors.Is(err, tomledit.ErrUnchanged) {
		return doc, nil
	}
	return out, err
}
