package confighub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/confighub/jsonedit"
	"github.com/mrqwer/cairn/v3/internal/confighub/mdblock"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/pelletier/go-toml/v2"
	"golang.org/x/sys/unix"
)

// States of one rendering (item, tool, scope), spec section 9.
const (
	StateInSync         = "in-sync"
	StatePending        = "pending"
	StateEdited         = "edited"
	StateMissing        = "missing"
	StateConflict       = "conflict"
	StateUntrusted      = "untrusted"
	StateProposed       = "proposed"
	StateUnsupported    = "unsupported"
	StateMalformed      = "malformed"
	StateReadOnly       = "read-only"
	StateSymlinked      = "symlinked"
	StateTooLarge       = "too-large"
	StateBaseMissing    = "base-missing"
	StateNativeMismatch = "native-mismatch"
	StateRaced          = "raced"
	StateChanged        = "changed"
	// StateOutsideRoots: the target's base resolves outside $HOME, the
	// project roots, cairn's XDG directories and the follow roots (spec 14).
	StateOutsideRoots = "outside-roots"
	// StateReleased: a context file that was adopted whole and then
	// released; it holds exactly the item's text and is not managed, so
	// nothing is written until the hub item changes.
	StateReleased = "released"
)

// ErrInventoryCorrupt is returned by BuildPlan, together with a read-only
// plan, when managed.json cannot be read or parsed: without it no byte
// can be known to be cairn's, so apply and diff refuse and status reports
// it as a problem.
var ErrInventoryCorrupt = errors.New("ownership inventory unreadable")

const readOnlyReason = "read-only; cairn never changes permissions"

// Step actions.
const (
	ActionNone   = "none"
	ActionWrite  = "write"
	ActionRemove = "remove"
	ActionNative = "native"
	ActionSkip   = "skip"
	// ActionRelease drops an ownership record and leaves the output as it
	// is (an orphaned item that was adopted).
	ActionRelease = "release"
)

// Rendering is one (item, tool, scope) in plan, status and --json.
type Rendering struct {
	Tool         string `json:"tool"`
	Scope        string `json:"scope"`
	Path         string `json:"path"`
	Key          string `json:"key"`
	Ownership    string `json:"ownership"`
	State        string `json:"state"`
	Executable   bool   `json:"executable"`
	Trusted      bool   `json:"trusted"`
	TrackedByGit bool   `json:"tracked_by_git"`
	Diff         string `json:"diff"`
	Fix          string `json:"fix"`
}

// ItemReport is one item and its renderings.
type ItemReport struct {
	ID         string      `json:"id"`
	Kind       string      `json:"kind"`
	Layer      string      `json:"layer"`
	Source     string      `json:"source"`
	Renderings []Rendering `json:"renderings"`
}

// Skipped is a path the plan cannot touch, with the reason and the fix.
type Skipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	Fix    string `json:"fix"`
}

// Report is the --json shape of plan, status and diff (spec section 13).
type Report struct {
	Items   []ItemReport `json:"items"`
	Skipped []Skipped    `json:"skipped"`
}

// Step is one rendering with what the plan read and would do. Action is
// none, write, remove, native or skip.
type Step struct {
	Item      Item
	Desired   Desired
	Current   FileState
	Rendering Rendering
	Action    string
	// ElementIndex is, for an owned array element (a Claude hook), the
	// index of cairn's element in the current array; -1 means none, so a
	// write appends. See SpliceElement.
	ElementIndex int

	// trustKey and trustHash name the approval an executable step needs
	// (trust.json key and the hash of its canonical trust value); gated is
	// an executable step held back only for want of that approval, with
	// the state and action it has once approved.
	trustKey, trustHash     string
	gated                   bool
	gatedState, gatedAction string
	// elemHash is the value hash of the hook element ElementIndex names.
	elemHash string
	// readBack is, for a native target, the file and key its effect is
	// read back from (Rendering.Path and Key); nativeBin is the tool's
	// binary from the descriptor the plan was built with, so apply runs
	// exactly the commands the plan resolved.
	readBack  Resolved
	nativeBin string

	noOverwrite         bool
	curHash             string           // dir: DirHash of the tree read ("" none)
	orphan              *inventory.Entry // the record of an orphan step
	diffLabel           string
	before, after       []byte
	hasBefore, hasAfter bool
}

// Filter narrows a plan: one project (user items stay), some items, some
// tools. Overwrite lists paths whose edited or missing renderings may be
// written.
type Filter struct {
	Project   string
	Items     []Ref
	Tools     []string
	Overwrite []string
	// PruneAll lets apply remove the output of every managed item, or of
	// more than half of them, at once (the mass-removal safety net).
	PruneAll bool
	// NoOrphans leaves the removal of items gone from the hub out of the
	// plan (set when the caller narrows by target path).
	NoOrphans bool
}

// Plan is the read-only result of BuildPlan.
type Plan struct {
	Hub      Hub
	Steps    []Step
	Skipped  []Skipped
	Problems []Problem

	// descs are the descriptors the plan was built with (apply uses them,
	// never a reload).
	descs []Descriptor
	// refuse is why Apply must not run this plan at all (orphans held back
	// by a missing layer or the mass-removal safety net).
	refuse error
}

// managedFile is the ownership inventory below the state directory.
func managedFile(e Env) string { return filepath.Join(e.XDG.State, "confighub", "managed.json") }

// loadOwned reads managed.json through inventory.Load (read only); a
// missing file is an empty inventory.
func loadOwned(e Env) (*inventory.Inventory, error) {
	inv, err := inventory.Load(fsx.Root{}, managedFile(e))
	if err != nil {
		return &inventory.Inventory{}, err
	}
	return inv, nil
}

// unit is one (item, tool, scope) being planned.
type unit struct {
	it       Item
	tool     string
	d        Descriptor
	t        *Target
	scope    string
	project  string
	fold     bool
	unsup    string // the shape has no key for a field of the item
	r        Resolved
	rerr     error
	desired  *Desired
	derr     string
	readFrom Resolved // native: the read-back file
	readErr  error
	// whole: a context section adopted whole (spec 10): its target file is
	// owned as a file, rendered verbatim. blockedBy: another context
	// section of a file adopted whole by that item (a conflict).
	whole     bool
	blockedBy string
	// released: a context file that holds exactly this item's text and no
	// record (adopted whole, then released): left alone (StateReleased);
	// blockedReleased marks the other sections of such a file.
	released, blockedReleased bool
}

type planner struct {
	e      Env
	h      Hub
	f      Filter
	owned  *inventory.Inventory
	files  map[string]fileRead
	bodies map[string]bodyRead
	p      *Plan
	// hookWant: file+event → key → desired hash of each cairn hook there.
	hookWant map[string]map[string]string
	// trust is trust.json as read once (nil: unreadable, nothing trusted).
	trust map[string]string
	ctx   context.Context
	// tracked caches tracked_by_git per path; gitWarned the projects whose
	// git could not answer (warned once); r8 the repo file approvals.
	tracked   map[string]bool
	gitWarned map[string]bool
	r8        map[string]bool
}

// repoHash is the hash of the repo file item it was read from.
func (pl *planner) repoHash(it Item) string {
	l, _ := pl.h.layerOf(it)
	return l.RepoHash
}

// repoAccepted reports whether a repo item may render: an executable one
// approved with trust --from-repo at its current hash (which includes the
// repo file), any other once the repo file is approved in the task (R8)
// trust store.
func (pl *planner) repoAccepted(u *unit, s Step) bool {
	if s.Rendering.Executable {
		return s.Rendering.Trusted
	}
	h := pl.repoHash(u.it)
	k := u.project + "\x00" + h
	if ok, seen := pl.r8[k]; seen {
		return ok
	}
	ok := repoFileTrusted(pl.e, u.project, h)
	pl.r8[k] = ok
	return ok
}

// trackedByGit labels a project file git tracks (spec 13); git failing
// is one warning per project and no label.
func (pl *planner) trackedByGit(project, path string) bool {
	if v, ok := pl.tracked[path]; ok {
		return v
	}
	root := pl.e.projectRoot(project)
	rel, err := filepath.Rel(root, path)
	if root == "" || err != nil || !within(path, root) || rel == "." {
		return false
	}
	ok, err := TrackedByGit(pl.ctx, root, rel)
	if err != nil && !pl.gitWarned[project] {
		pl.gitWarned[project] = true
		pl.p.Problems = append(pl.p.Problems, Problem{File: ui.SafeLine(root), Warn: true,
			Msg: "project " + cleanLine(project) + ": tracked_by_git unknown, files git tracks are not labelled or asked about: " + safeMsg(err)})
	}
	pl.tracked[path] = ok
	return ok
}

type fileRead struct {
	st  FileState
	err error
}

type bodyRead struct {
	data []byte
	err  error
}

// BuildPlan computes, read only, the state of every (item, tool, scope)
// of h: desired renderings, the target bytes, and the ownership inventory.
// It never writes and never starts a process; a target it cannot read or
// parse gets a state, not an error. The result is sorted. When managed.json
// cannot be read the plan is still returned (states only, every action
// skip) together with an error wrapping ErrInventoryCorrupt.
func BuildPlan(ctx context.Context, h Hub, f Filter) (Plan, error) {
	return buildPlan(ctx, h, f, nil)
}

// buildPlan is BuildPlan over the given inventory (nil: managed.json as
// read now); adopt checks a plan of the records it is about to save.
func buildPlan(ctx context.Context, h Hub, f Filter, inv *inventory.Inventory) (Plan, error) {
	if err := ctx.Err(); err != nil {
		return Plan{}, err
	}
	p := Plan{Hub: h}
	ds, dps, notes := LoadDescriptorsNotes(h.Env)
	p.descs = ds
	p.Problems = append(p.Problems, dps...)
	for _, n := range notes {
		p.Problems = append(p.Problems, Problem{File: n.File, Msg: "descriptor override: " + n.Msg, Warn: true})
	}
	byTool := map[string]Descriptor{}
	for _, d := range ds {
		byTool[d.Tool] = d
	}
	owned, err := inv, error(nil)
	if owned == nil {
		owned, err = loadOwned(h.Env)
	}
	var invErr error
	if err != nil {
		invErr = fmt.Errorf("%w: %s: %s", ErrInventoryCorrupt, ui.SafeLine(managedFile(h.Env)), safeMsg(err))
		p.Problems = append(p.Problems, Problem{File: ui.SafeLine(managedFile(h.Env)),
			Msg: "ownership inventory unreadable, nothing will be written until it is repaired: " + safeMsg(err)})
	}
	if invErr == nil && hubMissing(h) && slices.ContainsFunc(owned.Entries, func(en inventory.Entry) bool { return isHubClass(en.Class) }) {
		return Plan{Hub: h}, ErrHubMissing
	}
	pl := &planner{e: h.Env, h: h, f: f, owned: owned, files: map[string]fileRead{}, bodies: map[string]bodyRead{}, p: &p,
		ctx: ctx, tracked: map[string]bool{}, gitWarned: map[string]bool{}, r8: map[string]bool{}}
	if pl.trust, err = NewTrustStore(h.Env).All(); err != nil {
		p.Problems = append(p.Problems, Problem{File: ui.SafeLine(TrustFile(h.Env)),
			Msg: "trust store unreadable, nothing executable is trusted until it is repaired: " + safeMsg(err)})
	}

	units := pl.units(byTool)
	for _, u := range units {
		if err := ctx.Err(); err != nil {
			return Plan{}, err
		}
		pl.resolve(u)
	}
	pl.renderBlocks(units)
	for _, u := range units {
		if u.desired == nil {
			pl.render(u)
		}
	}
	pl.hookWant = hookWants(units)
	for _, u := range units {
		s := pl.state(u)
		if invErr != nil && s.Action != ActionNone {
			s.Action = ActionSkip
		}
		p.Steps = append(p.Steps, s)
	}
	sort.Slice(p.Problems, func(i, j int) bool { return p.Problems[i].String() < p.Problems[j].String() })
	p.Problems = slices.Compact(p.Problems)
	sort.SliceStable(p.Steps, func(i, j int) bool { return stepLess(p.Steps[i], p.Steps[j]) })
	switch {
	case h.Broken:
		p.Problems = append(p.Problems, Problem{File: hubFileName,
			Msg: "the hub has errors; nothing is removed and nothing is applied until they are fixed (cairn config validate)"})
	case invErr == nil:
		p.Steps = append(pl.orphans(ds), p.Steps...)
	}
	sort.Slice(p.Skipped, func(i, j int) bool {
		a, b := p.Skipped[i], p.Skipped[j]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Reason < b.Reason
	})
	return p, invErr
}

// hookWants records the desired value hash of every array-element hook by
// file and event, so one hook's lookup does not take another's element.
func hookWants(units []*unit) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, u := range units {
		if u.t == nil || u.t.Shape != "claude-hook" || u.desired == nil || !u.desired.Exists {
			continue
		}
		k := u.r.Abs + "\x00" + u.it.Event
		if out[k] == nil {
			out[k] = map[string]string{}
		}
		out[k][u.r.Key] = ValueHash(u.desired.Value)
	}
	return out
}

// SpliceElement is arr with s's desired value in place of cairn's element
// (s.ElementIndex) or, when there is none, appended. Apply uses it, so an
// overwrite never leaves a second copy beside a hand-edited element.
func SpliceElement(arr []any, s Step) []any {
	out := append([]any(nil), arr...)
	if s.ElementIndex >= 0 && s.ElementIndex < len(out) {
		out[s.ElementIndex] = s.Desired.Value
		return out
	}
	return append(out, s.Desired.Value)
}

func stepLess(a, b Step) bool {
	ka := []string{a.Item.Ref.String(), a.Item.Scope, a.Rendering.Tool, a.Rendering.Path, a.Rendering.Key}
	kb := []string{b.Item.Ref.String(), b.Item.Scope, b.Rendering.Tool, b.Rendering.Path, b.Rendering.Key}
	return slices.Compare(ka, kb) < 0
}

// itemScope splits "user" / "project:<id>".
func itemScope(s string) (scope, project string) {
	if id, ok := strings.CutPrefix(s, "project:"); ok {
		return "project", id
	}
	return "user", ""
}

func (pl *planner) units(byTool map[string]Descriptor) []*unit {
	var out []*unit
	for _, it := range pl.h.Items {
		if len(pl.f.Items) > 0 && !slices.ContainsFunc(pl.f.Items, func(r Ref) bool { return r.String() == it.Ref.String() }) {
			continue
		}
		scope, project := itemScope(it.Scope)
		if pl.f.Project != "" && project != "" && project != pl.f.Project {
			continue
		}
		tools := append([]string(nil), it.Tools...)
		sort.Strings(tools)
		tools = slices.Compact(tools)
		for _, tool := range tools {
			if len(pl.f.Tools) > 0 && !slices.Contains(pl.f.Tools, tool) {
				continue
			}
			u := &unit{it: it, tool: tool, scope: scope, project: project}
			if d, ok := byTool[tool]; ok {
				u.d = d
				u.t, u.fold = findTarget(d, it.Ref.Kind, scope)
			}
			out = append(out, u)
		}
	}
	return out
}

// findTarget is the target of (kind, scope); a tool without any rule
// target gets its rules folded into its Markdown context block.
func findTarget(d Descriptor, kind, scope string) (*Target, bool) {
	for i := range d.Targets {
		if d.Targets[i].Kind == kind && d.Targets[i].Scope == scope {
			return &d.Targets[i], false
		}
	}
	if kind != KindRule || slices.ContainsFunc(d.Targets, func(t Target) bool { return t.Kind == KindRule }) {
		return nil, false
	}
	for i := range d.Targets {
		t := &d.Targets[i]
		if t.Kind == KindContext && t.Scope == scope && t.Format == "markdown" && t.Ownership == "block" {
			return t, true
		}
	}
	return nil, false
}

func (pl *planner) resolve(u *unit) {
	if u.t == nil {
		return
	}
	u.r, u.rerr = Resolve(pl.e, u.d, *u.t, u.it, u.project)
	if u.rerr == nil && u.t.Shape == "claude-hook" {
		u.r.Key = u.r.Key + "." + u.it.Event + "[" + u.it.Ref.ID + "]"
	}
	if u.rerr == nil && u.t.Ownership == "native" {
		rb := *u.t
		rb.Base, rb.Path, rb.Key = u.t.ReadBack.Base, u.t.ReadBack.Path, u.t.ReadBack.Key
		u.readFrom, u.readErr = Resolve(pl.e, u.d, rb, u.it, u.project)
	}
}

// body reads an item's file below its layer's hub directory.
func (pl *planner) body(it Item) ([]byte, error) {
	k := it.LayerKey() + "\x00" + it.Body
	if b, ok := pl.bodies[k]; ok {
		return b.data, b.err
	}
	var dir string
	if l, ok := pl.h.layerOf(it); ok {
		dir = l.Dir
	}
	var data []byte
	var err error
	switch {
	case dir == "":
		err = fmt.Errorf("no hub directory for layer %q", it.Layer)
	case it.Body == "":
		err = errors.New("no file")
	default:
		data, _, err = fsx.Root{}.ReadFileBeneath(dir, it.Body, maxRendered)
		if err != nil {
			err = fmt.Errorf("cannot read %s: %s", it.Body, safeMsg(err))
		}
	}
	pl.bodies[k] = bodyRead{data, err}
	return data, err
}

func (pl *planner) skillSource(it Item) (map[string][]byte, error) {
	if l, ok := pl.h.layerOf(it); ok {
		src, err := readTree(l.Dir, "skills/"+it.Ref.ID)
		if err != nil {
			return nil, fmt.Errorf("cannot read skills/%s: %s", it.Ref.ID, safeMsg(err))
		}
		return src, nil
	}
	return nil, fmt.Errorf("no hub directory for layer %q", it.Layer)
}

// renderBlocks gives every unit of one block file one shared Desired: the
// union of the context sections (and folded rules) of all tools that map
// to that file.
func (pl *planner) renderBlocks(units []*unit) {
	groups := map[string][]*unit{}
	var order []string
	for _, u := range units {
		if u.t == nil || !u.t.Enabled || u.rerr != nil || u.t.Ownership != "block" {
			continue
		}
		if _, ok := groups[u.r.Abs]; !ok {
			order = append(order, u.r.Abs)
		}
		groups[u.r.Abs] = append(groups[u.r.Abs], u)
	}
	for _, abs := range order {
		g := groups[abs]
		if pl.adoptedWhole(abs, g) {
			continue
		}
		var secs []section
		seen := map[string]bool{}
		fail := map[string]string{}
		for _, u := range g {
			id := u.it.Ref.ID
			if u.fold {
				id = foldedRuleSect + id
				if len(u.it.Paths) > 0 {
					pl.warn(u.it, widenWarning(u.it, u.tool))
				}
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			b, err := pl.body(u.it)
			if err == nil && !utf8.Valid(b) {
				err = fmt.Errorf("%s is not UTF-8", u.it.Body)
			}
			if err != nil {
				fail[u.it.Ref.String()] = err.Error()
				pl.p.Problems = append(pl.p.Problems, Problem{File: u.it.File, Line: u.it.Line, Msg: ui.SafeLine(u.it.Ref.String() + ": " + err.Error())})
				continue
			}
			if u.fold && len(u.it.Paths) > 0 {
				fm, rest := splitFrontmatter(textBody(b))
				b = append(append(append([]byte(nil), fm...), appliesTo(u.it.Paths)...), rest...)
			}
			secs = append(secs, section{id: id, order: u.it.Order, body: b, rule: u.fold})
		}
		block, inner := renderBlock(secs)
		warned := map[string]bool{}
		for _, u := range g {
			if msg, bad := fail[u.it.Ref.String()]; bad {
				u.derr = msg
				u.desired = &Desired{Resolved: u.r}
				continue
			}
			u.desired = &Desired{Resolved: u.r, Bytes: block, Inner: inner, Block: true, Exists: true}
			if mx := u.t.ContextMaxBytes; mx > 0 && len(block) > mx && !warned[u.tool] {
				warned[u.tool] = true
				pl.p.Problems = append(pl.p.Problems, Problem{File: ui.SafeLine(u.r.Abs), Warn: true,
					Msg: fmt.Sprintf("rendered context block is %d bytes, over %s's context_max_bytes %d; %s truncates it", len(block), u.tool, mx, u.tool)})
			}
		}
	}
}

// unitKey is the ownership record's item key of a unit.
func unitKey(u *unit) string { return u.it.LayerKey() + ":" + u.it.Ref.String() + "@" + u.tool }

// policyHasKey reports whether a record's policy holds item key k.
func policyHasKey(policy, k string) bool { return slices.Contains(strings.Fields(policy), k) }

// adopted reports whether u's target is output that existed before cairn
// and was adopted for u's item (a hub-adopted record of the whole file or
// directory): it renders as its hub source is, without cairn's header.
func (pl *planner) adopted(u *unit) bool {
	en, ok := pl.owned.GetKey(u.r.Abs, "")
	return ok && en.Class == inventory.HubAdopted && policyHasKey(en.Policy, unitKey(u))
}

// adoptedWhole handles a block file adopted whole (spec 10: a hand-written
// context file becomes section <tool>-<scope>, owned as a file): the
// adopted item renders the whole file verbatim from its source; every
// other section mapped to that file is a conflict, never appended as a
// block. It reports whether abs is such a file.
func (pl *planner) adoptedWhole(abs string, g []*unit) bool {
	en, ok := pl.owned.GetKey(abs, "")
	if !ok {
		return pl.releasedWhole(g)
	}
	if en.Class != inventory.HubAdopted {
		return false
	}
	_, owner, _ := parsePolicy(en.Policy)
	for _, u := range g {
		if !policyHasKey(en.Policy, unitKey(u)) {
			u.blockedBy = owner
			u.desired = &Desired{Resolved: u.r}
			continue
		}
		u.whole = true
		u.desired = &Desired{Resolved: u.r}
		b, err := pl.body(u.it)
		if err != nil {
			u.derr = err.Error()
			pl.p.Problems = append(pl.p.Problems, Problem{File: u.it.File, Line: u.it.Line, Msg: ui.SafeLine(u.it.Ref.String() + ": " + err.Error())})
			continue
		}
		u.desired.Bytes, u.desired.Exists = b, true
	}
	return true
}

// releasedWhole handles a file without ownership record and without
// cairn's block that holds exactly one context item's text (a whole-file
// adoption that was released): appending the item as a block would put a
// second copy into the file, so that item is left alone (released) and
// every other section of the file is a conflict, until the item changes.
func (pl *planner) releasedWhole(g []*unit) bool {
	st, err := pl.inspect(g[0].r)
	if err != nil || !st.Exists || st.Problem != "" && st.Problem != "read-only" {
		return false
	}
	if b, err := mdblock.Find(Normalize(st.Data)); err != nil || b.Found {
		return false
	}
	var owner *unit
	for _, u := range g {
		if u.fold || u.it.Ref.Kind != KindContext {
			continue
		}
		if b, err := pl.body(u.it); err == nil && ContentHash(b) == ContentHash(st.Data) {
			owner = u
			break
		}
	}
	if owner == nil {
		return false
	}
	for _, u := range g {
		u.desired = &Desired{Resolved: u.r}
		if u == owner {
			b, _ := pl.body(u.it)
			u.released = true
			u.desired.Bytes, u.desired.Exists = b, true
			continue
		}
		u.blockedBy, u.blockedReleased = owner.it.Ref.String(), true
	}
	return true
}

// render computes the Desired of a non-block unit.
func (pl *planner) render(u *unit) {
	u.desired = &Desired{Resolved: u.r}
	if u.t == nil || !u.t.Enabled || u.rerr != nil {
		return
	}
	d := u.desired
	switch {
	case u.t.Format == "dir":
		src, err := pl.skillSource(u.it)
		if err != nil {
			u.derr = err.Error()
			return
		}
		d.Dir, d.Exists = renderSkill(src), true
		if pl.adopted(u) {
			// Output that existed before cairn renders as its source is.
			d.Dir = src
		}
	case u.t.Ownership == "entry" || u.t.Ownership == "native":
		v, why, err := renderValue(u.it, *u.t, u.tool)
		if err != nil {
			u.derr = err.Error()
			return
		}
		if why != "" {
			u.unsup = why
			return
		}
		if u.t.Ownership == "native" && u.it.Ref.Kind == KindPlugin {
			// A plugin's read-back is its state in the tool's plugin file:
			// enabled, installed from the approved source and marketplace
			// (which the install command is given).
			v = pluginValue(u.it)
		}
		d.Value, d.Exists = v, true
	default:
		b, err := pl.body(u.it)
		if err == nil && u.t.Format == "markdown" && !utf8.Valid(b) {
			err = fmt.Errorf("%s is not UTF-8", u.it.Body)
		}
		if err != nil {
			u.derr = err.Error()
			return
		}
		if pl.adopted(u) {
			// Output that existed before cairn renders as its source is.
			d.Bytes, d.Exists = b, true
			return
		}
		var warn string
		d.Bytes, warn = renderFile(u.it, *u.t, u.tool, u.r.Rel, b)
		d.Exists = true
		pl.warn(u.it, warn)
	}
}

// warn adds a warning about item it (none for an empty msg).
func (pl *planner) warn(it Item, msg string) {
	if msg != "" {
		pl.p.Problems = append(pl.p.Problems, Problem{File: it.File, Line: it.Line, Warn: true, Msg: ui.SafeLine(msg)})
	}
}

func (pl *planner) inspect(r Resolved) (FileState, error) {
	if fr, ok := pl.files[r.Abs]; ok {
		return fr.st, fr.err
	}
	st, err := Inspect(pl.e, r)
	pl.files[r.Abs] = fileRead{st, err}
	return st, err
}

func (pl *planner) skip(path, reason, fix string) {
	s := Skipped{Path: ui.SafeLine(path), Reason: ui.SafeLine(reason), Fix: fix}
	if !slices.Contains(pl.p.Skipped, s) {
		pl.p.Skipped = append(pl.p.Skipped, s)
	}
}

func (pl *planner) isOwned(path, key string) (inventory.Entry, bool) {
	return pl.owned.GetKey(path, key)
}

const fixDoctor = "cairn config doctor"

// state computes the Step of one unit; an existing project file git
// tracks is labelled (apply asks once before writing it).
func (pl *planner) state(u *unit) Step {
	s := pl.stateOf(u)
	if u.scope == "project" && s.Current.Exists && s.Rendering.Path != "" {
		s.Rendering.TrackedByGit = pl.trackedByGit(u.project, s.Rendering.Path)
	}
	return s
}

func (pl *planner) stateOf(u *unit) Step {
	s := Step{Item: u.it, Desired: *u.desired, Action: ActionSkip, ElementIndex: -1}
	s.Rendering = Rendering{Tool: u.tool, Scope: u.scope}
	execKeys := u.d.ExecKeys
	s.Rendering.Executable = u.it.Executable(execKeys)
	s.Rendering.Trusted = !s.Rendering.Executable
	if s.Rendering.Executable {
		s.trustKey = TrustKey(u.it, u.tool)
		// Only a rendering that exists has something to approve.
		renderable := u.t != nil && u.t.Enabled && u.rerr == nil && u.desired != nil && u.desired.Exists && u.unsup == "" && u.derr == ""
		var tv []byte
		if renderable {
			tv = RenderTrustValue(u.it, u.r, *u.desired)
			s.trustHash = TrustHash(tv)
		}
		if u.it.Layer == LayerRepo {
			// A repo item's approval covers the whole repo file too, and is
			// only ever read from trust.json (never a test seam).
			if !renderable {
				tv = RenderTrustValue(u.it, u.r, Desired{})
			}
			s.trustHash = repoTrustHash(tv, pl.repoHash(u.it))
			s.Rendering.Trusted = s.trustHash != "" && pl.trust != nil && pl.trust[s.trustKey] == s.trustHash
		} else {
			s.Rendering.Trusted = pl.trusted(u.it, u.tool, s.trustKey, s.trustHash)
		}
	}
	ref := u.it.Ref.String()
	label := u.tool + " " + u.it.Ref.Kind + "/" + u.scope
	set := func(state, fix string) Step {
		s.Rendering.State, s.Rendering.Fix = state, fix
		return s
	}
	// A repo proposal (spec 12) is shown, never rendered, until approved:
	// an executable one with trust --from-repo (at a hash that includes the
	// repo file), any other once the repo file is approved (R8).
	if u.it.Layer == LayerRepo && !pl.repoAccepted(u, s) {
		if u.t != nil {
			s.Rendering.Ownership = u.t.Ownership
			s.Rendering.Path, s.Rendering.Key = u.r.Abs, u.r.Key
		}
		return set(StateProposed, "cairn config trust "+ref+" --from-repo")
	}

	if u.t == nil {
		return set(StateUnsupported, "")
	}
	s.Rendering.Ownership = u.t.Ownership
	if u.whole {
		s.Rendering.Ownership = "file"
	}
	s.Rendering.Path, s.Rendering.Key = u.r.Abs, u.r.Key
	if !u.t.Enabled {
		if u.r.Abs == "" {
			if r, err := Resolve(pl.e, u.d, *u.t, u.it, u.project); err == nil {
				s.Rendering.Path, s.Rendering.Key = r.Abs, r.Key
			}
		}
		where := s.Rendering.Path
		if where == "" {
			where = label
		}
		pl.skip(where, DisabledNote, fixDoctor)
		return set(StateUnsupported, fixDoctor)
	}
	if u.rerr != nil {
		where := label
		if u.r.Abs != "" {
			where = u.r.Abs
		}
		switch {
		case errors.Is(u.rerr, ErrBaseMissing), errors.Is(u.rerr, ErrProjectUnknown):
			pl.skip(where, "base missing: "+safeMsg(u.rerr), fixDoctor)
			return set(StateBaseMissing, fixDoctor)
		case errors.Is(u.rerr, ErrBaseOutside):
			pl.skip(where, safeMsg(u.rerr), fixDoctor)
			return set(StateOutsideRoots, fixDoctor)
		default:
			pl.skip(where, safeMsg(u.rerr), fixDoctor)
			return set(StateMalformed, fixDoctor)
		}
	}
	if u.unsup != "" {
		where := u.r.Abs
		if u.r.Key != "" {
			where += "#" + u.r.Key
		}
		pl.skip(where, u.unsup, fixDoctor)
		return set(StateUnsupported, fixDoctor)
	}
	if u.derr != "" {
		where := u.r.Abs
		if where == "" {
			where = label
		}
		pl.skip(where, u.derr, "cairn config validate")
		return set(StateMalformed, "cairn config validate")
	}
	if u.released {
		s.Rendering.Ownership = "file"
		s.Action = ActionNone
		return set(StateReleased, "edit the hub item to manage the file again, or cairn config rm "+ref+" (the file stays)")
	}
	if u.blockedBy != "" {
		// Never release here: a released whole-file item would come back as
		// a block holding a second copy of the file.
		fix := "add this section to the source of " + u.blockedBy + ", or cairn config rm " + u.blockedBy + " (the file stays as it is)"
		why := "the file is adopted whole as " + u.blockedBy + "; no managed block is added to it"
		if u.blockedReleased {
			why = "the file holds the text of " + u.blockedBy + ", which is not managed; no managed block is added to it"
		}
		pl.skip(u.r.Abs, why, fix)
		return set(StateConflict, fix)
	}

	read := u.r
	if u.t.Ownership == "native" {
		if u.readErr != nil {
			pl.skip(label, "read-back file: "+safeMsg(u.readErr), fixDoctor)
			if errors.Is(u.readErr, ErrBaseMissing) {
				return set(StateBaseMissing, fixDoctor)
			}
			return set(StateMalformed, fixDoctor)
		}
		read = u.readFrom
		s.readBack, s.nativeBin = read, u.d.Binary
		s.Rendering.Path, s.Rendering.Key = read.Abs, read.Key
	}

	var state, reason string
	readOnly := false
	if u.t.Format == "dir" {
		state, reason, readOnly = pl.dirState(u, &s)
	} else {
		st, err := pl.inspect(read)
		s.Current = st
		switch {
		case err != nil:
			state, reason = StateMalformed, "cannot read: "+safeMsg(err)
		case st.Problem == "base missing":
			state, reason = StateBaseMissing, "base missing"
		case st.Problem == "symlinked":
			state, reason = StateSymlinked, "symlinked; add the link's root to confighub.follow_roots"
		case st.Problem == "too-large":
			state, reason = StateTooLarge, "larger than 8 MiB"
		case st.Problem == "not-a-file":
			state, reason = StateMalformed, "not a regular file (directory, FIFO or device)"
		default:
			switch {
			case u.whole:
				state, reason = pl.fileState(u, &s, st)
			case u.t.Ownership == "block":
				state, reason = pl.blockState(u, &s, st)
			case u.t.Ownership == "file":
				state, reason = pl.fileState(u, &s, st)
			default:
				state, reason = pl.entryState(u, &s, st, read)
			}
			readOnly = st.Problem == "read-only" && reason == ""
		}
	}
	path := s.Rendering.Path
	// Read-only replaces only the states apply would write; edited and
	// conflict stay visible and the path is listed as read-only beside them.
	if readOnly && state != StateInSync {
		if state == StatePending || state == StateMissing {
			state, reason = StateReadOnly, readOnlyReason
		} else {
			pl.skip(path, readOnlyReason, fixDoctor)
		}
	}
	switch state {
	case StateInSync:
		s.Action = ActionNone
	case StatePending:
		s.Action = ActionWrite
		if u.t.Ownership == "native" {
			s.Action = ActionNative
		}
	case StateEdited, StateMissing:
		s.Rendering.Fix = "cairn config apply --overwrite " + path
		if slices.Contains(pl.f.Overwrite, path) && !s.noOverwrite && !readOnly {
			s.Action = ActionWrite
			if u.t.Ownership == "native" {
				s.Action = ActionNative
			}
		}
		if s.noOverwrite {
			pl.skip(path, "cannot tell which element is cairn's; edit it by hand or adopt it", "cairn config adopt --from "+path)
			s.Rendering.Fix = "cairn config adopt --from " + path
		}
	case StateConflict:
		s.Rendering.Fix = "cairn config adopt --from " + path
		if u.t.Ownership == "block" {
			s.Rendering.Fix = blockUnownedFix
		}
	case StateReleased:
		s.Action = ActionNone
		s.Rendering.Fix = blockUnownedFix
	default:
		fix := fixDoctor
		switch {
		case state == StateSymlinked && u.scope == "project":
			// follow_roots never apply inside a project.
			reason = "symlinked; a link inside a project is never followed"
		case state == StateSymlinked:
			fix = followFix(read)
		}
		pl.skip(path, reason, fix)
		s.Rendering.Fix = fix
	}
	if s.Rendering.Executable && !s.Rendering.Trusted {
		switch {
		case state == StateInSync:
			// Live in the tool's file with no current approval (revoked, or
			// approved for other content): shown, never silently in sync.
			s.gated, s.gatedState, s.gatedAction = true, state, s.Action
			state, s.Action = StateUntrusted, ActionSkip
			s.Rendering.Fix = "cairn config trust " + ref
		case state == StatePending || state == StateMissing:
			s.gated, s.gatedState, s.gatedAction = true, state, s.Action
			state, s.Action = StateUntrusted, ActionSkip
			s.Rendering.Fix = "cairn config trust " + ref
		case s.Action == ActionWrite:
			// An overwrite of an executable still needs approval.
			s.gated, s.gatedState, s.gatedAction = true, state, s.Action
			s.Action = ActionSkip
			s.Rendering.Fix = "cairn config trust " + ref
		}
		s.gated = s.gated && s.trustHash != ""
	}
	s.Rendering.State = state
	return s
}

// trustedSeam, when set (tests only), decides trust instead of trust.json.
var trustedSeam func(Item, string) bool

// trusted reports whether trust.json approves key at exactly hash (spec
// 12): any change of the rendered value, the target or the item's name
// needs a new approval. An unreadable store trusts nothing.
func (pl *planner) trusted(it Item, tool, key, hash string) bool {
	if trustedSeam != nil {
		return trustedSeam(it, tool)
	}
	return hash != "" && pl.trust != nil && pl.trust[key] == hash
}

func (s *Step) setDiff(label string, before []byte, hasBefore bool, after []byte, hasAfter bool) {
	s.diffLabel, s.before, s.hasBefore, s.after, s.hasAfter = label, before, hasBefore, after, hasAfter
}

// ownedState is the shared decision: equal → in-sync; ours (current hash =
// inventory) → pending; ours and changed → edited; present and not ours →
// conflict.
// A hash of "" (a value with no canonical form, such as nan) never equals
// anything.
func ownedState(curHash, desiredHash string, inv inventory.Entry, owned bool) string {
	switch {
	case curHash != "" && curHash == desiredHash:
		return StateInSync
	case owned && curHash != "" && curHash == inv.SHA256:
		return StatePending
	case owned:
		return StateEdited
	}
	return StateConflict
}

func (pl *planner) blockState(u *unit, s *Step, st FileState) (string, string) {
	want := s.Desired.Bytes
	inv, owned := pl.isOwned(u.r.Abs, "")
	if !st.Exists {
		s.setDiff(u.r.Abs, nil, false, want, true)
		if owned {
			return StateMissing, ""
		}
		return StatePending, ""
	}
	if !utf8.Valid(st.Data) {
		return StateMalformed, "not UTF-8"
	}
	norm := Normalize(st.Data)
	start, end, found, err := findBlock(norm)
	if err != nil {
		return StateMalformed, err.Error()
	}
	if !found {
		s.setDiff(u.r.Abs, norm, true, appendBlock(norm, want), true)
		if owned {
			return StateMissing, ""
		}
		return StatePending, ""
	}
	w := want
	if !bytes.HasSuffix(norm[start:end], []byte("\n")) {
		w = bytes.TrimSuffix(want, []byte("\n")) // as mdblock.Put writes it
	}
	after := append(append(append([]byte(nil), norm[:start]...), w...), norm[end:]...)
	s.setDiff(u.r.Abs, norm, true, after, true)
	blk := norm[start:end]
	if !bytes.HasSuffix(blk, []byte("\n")) {
		// The end marker is the last line and an editor dropped its
		// newline: the block's content is unchanged.
		blk = append(append([]byte(nil), blk...), '\n')
	}
	state := ownedState(ContentHash(blk), ContentHash(want), inv, owned)
	if !owned && state == StateInSync {
		// Markers with no record (released, or copied from another
		// machine): the text matches but the block is not cairn's.
		state = StateReleased
	}
	return state, ""
}

// blockUnownedFix is the fix of a managed block in a file with no record
// of it: adopt --from refuses a block conflict, so the way out is by hand.
const blockUnownedFix = "cairn undo (of the release), or delete the <!-- cairn:begin hub --> and <!-- cairn:end hub --> lines by hand: " +
	"cairn has no record of this block (released, or copied from elsewhere), so apply then adds a managed one"

// appendBlock is the file with the block appended the way mdblock.Put
// appends it (after exactly one blank line).
func appendBlock(cur, block []byte) []byte {
	out := append(append([]byte(nil), cur...), mdblock.Separator(cur)...)
	return append(out, block...)
}

// findBlock locates the managed block in normalized text with the editor's
// own parser, so the plan and the write agree: [start, end) spans the
// begin line through the end line; duplicated, unbalanced or fenced
// markers are an error (malformed).
func findBlock(b []byte) (start, end int, found bool, err error) {
	blk, err := mdblock.Find(b)
	if err != nil {
		return 0, 0, false, err
	}
	return blk.Start, blk.End, blk.Found, nil
}

func (pl *planner) fileState(u *unit, s *Step, st FileState) (string, string) {
	want := s.Desired.Bytes
	inv, owned := pl.isOwned(u.r.Abs, "")
	if !st.Exists {
		s.setDiff(u.r.Abs, nil, false, want, true)
		if owned {
			return StateMissing, ""
		}
		return StatePending, ""
	}
	if u.t.Format == "markdown" && !utf8.Valid(st.Data) {
		return StateMalformed, "not UTF-8"
	}
	s.setDiff(u.r.Abs, Normalize(st.Data), true, Normalize(want), true)
	return ownedState(ContentHash(st.Data), ContentHash(want), inv, owned), ""
}

func (pl *planner) dirState(u *unit, s *Step) (state, reason string, readOnly bool) {
	want := s.Desired.Dir
	inv, owned := pl.isOwned(u.r.Abs, "")
	cur, err := readTree(u.r.Base, u.r.Rel)
	if err == nil && len(cur) == 0 {
		err = fs.ErrNotExist // an empty directory holds nothing to own
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		s.setDiff(u.r.Abs, nil, false, treeText(want), true)
		if owned {
			return StateMissing, "", !dirWritable(u.r)
		}
		return StatePending, "", !dirWritable(u.r)
	case errors.Is(err, fsx.ErrSymlink):
		return StateSymlinked, "symlinked; add the link's root to confighub.follow_roots", false
	case errors.Is(err, errTreeLimit):
		return StateTooLarge, err.Error(), false
	case err != nil:
		return StateMalformed, "cannot read: " + safeMsg(err), false
	}
	s.Current = FileState{Exists: true}
	s.curHash = DirHash(cur)
	s.setDiff(u.r.Abs, treeText(cur), true, treeText(want), true)
	if sameTree(cur, want) {
		return StateInSync, "", false
	}
	return ownedState(DirHash(cur), DirHash(want), inv, owned), "", unix.Access(u.r.Abs, unix.W_OK) != nil
}

// treeText is a directory as text for diffs: each file under a header.
func treeText(files map[string][]byte) []byte {
	var b bytes.Buffer
	for _, n := range sortedKeys(files) {
		b.WriteString("== " + n + " ==\n")
		data := Normalize(files[n])
		if !utf8.Valid(data) {
			b.WriteString("(binary, " + ContentHash(data)[:12] + ")\n")
			continue
		}
		b.Write(textBody(data))
	}
	return b.Bytes()
}

// parseDoc parses a JSON or TOML target. JSON with comments, trailing
// commas, duplicate keys or trailing data is refused (JSONC is not guessed
// at); an empty file is an empty document.
func parseDoc(format string, data []byte) (map[string]any, error) {
	norm := Normalize(data)
	if len(bytes.TrimSpace(norm)) == 0 {
		return map[string]any{}, nil
	}
	if format == "toml" {
		var m map[string]any
		if err := toml.Unmarshal(norm, &m); err != nil {
			return nil, errors.New("TOML does not parse: " + firstLine(err.Error()))
		}
		return m, nil
	}
	if err := checkJSON(norm); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(norm))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, errors.New("JSON does not parse: " + firstLine(err.Error()))
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("JSON top level is not an object")
	}
	return m, nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// checkJSON walks the tokens: one value, no duplicate object key, nothing
// after it.
func checkJSON(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var walk func(depth int) error
	walk = func(depth int) error {
		if depth > 10000 {
			return errors.New("JSON nested too deeply")
		}
		tok, err := dec.Token()
		if err != nil {
			return errors.New("JSON does not parse: " + firstLine(err.Error()))
		}
		d, ok := tok.(json.Delim)
		if !ok {
			return nil
		}
		switch d {
		case '{':
			seen := map[string]bool{}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return errors.New("JSON does not parse: " + firstLine(err.Error()))
				}
				k, _ := kt.(string)
				if seen[k] {
					return fmt.Errorf("JSON has duplicate key %q", k)
				}
				seen[k] = true
				if err := walk(depth + 1); err != nil {
					return err
				}
			}
		case '[':
			for dec.More() {
				if err := walk(depth + 1); err != nil {
					return err
				}
			}
		}
		if _, err := dec.Token(); err != nil {
			return errors.New("JSON does not parse: " + firstLine(err.Error()))
		}
		return nil
	}
	if err := walk(0); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("JSON has data after the top-level value")
	}
	return nil
}

// lookup walks a dotted key through nested tables.
func lookup(doc map[string]any, key string) (any, bool, error) {
	var cur any = doc
	parts := strings.Split(key, ".")
	for i, p := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false, fmt.Errorf("%s is not a table", strings.Join(parts[:i], "."))
		}
		v, ok := m[p]
		if !ok {
			return nil, false, nil
		}
		cur = v
	}
	return cur, true, nil
}

func docFormat(t Target, rel string) string {
	if t.Format == "toml" || strings.HasSuffix(rel, ".toml") {
		return "toml"
	}
	return "json"
}

func pretty(v any) []byte {
	c, err := CanonicalJSON(v)
	if err != nil {
		return nil
	}
	var out bytes.Buffer
	if json.Indent(&out, c, "", "  ") != nil {
		return c
	}
	out.WriteByte('\n')
	return out.Bytes()
}

func (pl *planner) entryState(u *unit, s *Step, st FileState, read Resolved) (string, string) {
	doc := map[string]any{}
	if st.Exists {
		var err error
		if doc, err = parseDoc(docFormat(*u.t, read.Rel), st.Data); err != nil {
			return StateMalformed, err.Error()
		}
	}
	label := read.Abs + "#" + read.Key
	inv, owned := pl.isOwned(read.Abs, read.Key)
	wantHash := ValueHash(s.Desired.Value)

	if u.t.Shape == "claude-hook" {
		arr, present, err := lookup(doc, "hooks."+u.it.Event)
		if err != nil {
			return StateMalformed, err.Error()
		}
		elems, ok := arr.([]any)
		if present && !ok {
			return StateMalformed, "hooks." + u.it.Event + " is not an array"
		}
		return pl.hookElementState(u, s, elems, read, label, inv, owned, wantHash)
	}

	cur, present, err := lookup(doc, read.Key)
	if err != nil {
		return StateMalformed, err.Error()
	}
	after := pretty(s.Desired.Value)
	var state string
	if !present {
		// An entry added to an existing file is no new file.
		s.setDiff(label, nil, st.Exists, after, true)
		state = StatePending
		if owned {
			state = StateMissing
		}
	} else {
		s.setDiff(label, pretty(cur), true, after, true)
		state = ownedState(ValueHash(cur), wantHash, inv, owned)
	}
	// What apply would write must be writable surgically: a table defined
	// inline or by dotted keys, JSONC and the like are malformed here, so
	// the plan and the write agree.
	if u.t.Ownership == "entry" && (state == StatePending || state == StateMissing || state == StateEdited) {
		if _, _, _, err := entryPut(docFormat(*u.t, read.Rel), st.Data, read.Key, s.Desired.Value); err != nil {
			return StateMalformed, entryReason(err)
		}
	}
	return state, ""
}

// hookElementState finds cairn's element of a hook array. With an
// inventory record (key hooks.<Event>[<id>]) the element is located first:
// the one whose hash is the recorded one (of several, the one with the
// bytes cairn wrote), else the one element with the matcher cairn wrote
// (recorded with the element; the item's matcher for an older record)
// that no other cairn hook claims. Only then is it compared with the
// desired value: equal → in-sync, the recorded hash → pending, otherwise
// edited. Several candidates: edited, and nothing is ever overwritten.
// Without a record an equal element is in sync and anything else is a new
// element (pending, appended).
func (pl *planner) hookElementState(u *unit, s *Step, elems []any, read Resolved, label string,
	inv inventory.Entry, owned bool, wantHash string) (string, string) {
	want := pretty(s.Desired.Value)
	hashes := make([]string, len(elems))
	for i, el := range elems {
		hashes[i] = ValueHash(el)
	}
	at := func(i int) {
		s.ElementIndex, s.elemHash = i, hashes[i]
	}
	if !owned {
		if i := slices.Index(hashes, wantHash); i >= 0 {
			at(i)
			return StateInSync, ""
		}
		s.setDiff(label, nil, false, want, true)
		return StatePending, ""
	}
	rec := parseEntryRec(inv.Sep)
	if inv.SHA256 != "" && slices.Contains(hashes, inv.SHA256) {
		i, ok, err := jsonedit.FindElemWritten(s.Current.Data, hookPointer(u.it.Event), inv.SHA256, []byte(rec.Wrote))
		if err != nil || !ok {
			i = slices.Index(hashes, inv.SHA256)
		}
		at(i)
		if hashes[i] == wantHash {
			return StateInSync, ""
		}
		s.setDiff(label, pretty(elems[i]), true, want, true)
		return StatePending, ""
	}
	claimed := map[string]bool{}
	for k, h := range pl.hookWant[read.Abs+"\x00"+u.it.Event] {
		if k != read.Key {
			claimed[h] = true
		}
	}
	prefix := "hooks." + u.it.Event + "["
	for _, e := range pl.owned.Entries {
		if e.Path == read.Abs && strings.HasPrefix(e.Key, prefix) && e.Key != read.Key {
			claimed[e.SHA256] = true
		}
	}
	matcher := u.it.Matcher
	if rec.Matcher != nil {
		matcher = *rec.Matcher
	}
	// An element that was already there when cairn wrote its own is never
	// taken for cairn's (spec 8: only bytes cairn owns); without that
	// record no element is taken by matcher at all.
	seen := map[string]bool{}
	if rec.Seen != nil {
		for _, h := range *rec.Seen {
			seen[h] = true
		}
	}
	var cand []int
	for i, el := range elems {
		m, ok := el.(map[string]any)
		if !ok || claimed[hashes[i]] || seen[hashes[i]] || rec.Seen == nil {
			continue
		}
		if mt, _ := m["matcher"].(string); mt == matcher {
			cand = append(cand, i)
		}
	}
	switch len(cand) {
	case 0:
		if i := slices.Index(hashes, wantHash); i >= 0 {
			at(i)
			return StateInSync, ""
		}
		s.setDiff(label, nil, false, want, true)
		return StateMissing, ""
	case 1:
		i := cand[0]
		at(i)
		if hashes[i] == wantHash {
			return StateInSync, ""
		}
		s.setDiff(label, pretty(elems[i]), true, want, true)
		return StateEdited, ""
	}
	if i := slices.Index(hashes, wantHash); i >= 0 {
		at(i)
		return StateInSync, ""
	}
	s.noOverwrite = true
	s.setDiff(label, nil, false, want, true)
	return StateEdited, ""
}

// hookPointer is the JSON pointer of a Claude hook event's array.
func hookPointer(event string) string {
	return "/hooks/" + strings.ReplaceAll(strings.ReplaceAll(event, "~", "~0"), "/", "~1")
}

// safeMsg is an error message fit for one line of output.
func safeMsg(err error) string { return ui.SafeLine(index.Redact(err.Error())) }

// cleanLine is a one-line report string: controls stripped, redacted.
func cleanLine(s string) string { return ui.SafeLine(index.Redact(ui.SafeLine(s))) }

// cleanText is a multi-line report string: controls other than \n and \t
// stripped (before redaction too, so an escape sequence cannot split a
// token past the redactor), then redacted.
func cleanText(s string) string { return ui.SafeText(index.Redact(ui.SafeText(s))) }

// Report is the plan as status and --json show it: items in id order with
// their renderings, every string redacted and stripped of control
// characters (diffs keep \n and \t). Diffs are only computed with withDiff.
func (p Plan) Report(withDiff bool) Report {
	r := Report{Items: []ItemReport{}, Skipped: []Skipped{}}
	idx := map[string]int{}
	for _, s := range p.Steps {
		k := s.Item.Ref.String() + "\x00" + s.Item.Scope + "\x00" + s.Item.Layer
		i, ok := idx[k]
		if !ok {
			i = len(r.Items)
			idx[k] = i
			r.Items = append(r.Items, ItemReport{
				ID: cleanLine(s.Item.Ref.String()), Kind: cleanLine(s.Item.Ref.Kind),
				Layer: cleanLine(s.Item.Layer), Source: cleanLine(s.Item.Source()), Renderings: []Rendering{},
			})
		}
		rd := s.Rendering
		for _, f := range []*string{&rd.Tool, &rd.Scope, &rd.Key, &rd.Ownership, &rd.State} {
			*f = cleanLine(*f)
		}
		// Paths and fix hints are built by cairn from the descriptors and
		// directories: stripped of control characters, never masked, so a
		// hint stays copy-pasteable. File contents (diffs) stay redacted.
		rd.Path, rd.Fix = ui.SafeLine(rd.Path), ui.SafeLine(rd.Fix)
		rd.Diff = ""
		same := s.hasBefore == s.hasAfter && bytes.Equal(s.before, s.after)
		if withDiff && (s.hasBefore || s.hasAfter) && rd.State != StateInSync && !same {
			rd.Diff = cleanText(history.Diff(history.FileChange{
				Path: s.diffLabel, Before: s.before, After: s.after, BeforeExists: s.hasBefore, AfterExists: s.hasAfter,
			}))
		}
		r.Items[i].Renderings = append(r.Items[i].Renderings, rd)
	}
	sort.SliceStable(r.Items, func(i, j int) bool { return r.Items[i].ID < r.Items[j].ID })
	for _, sk := range p.Skipped {
		r.Skipped = append(r.Skipped, Skipped{Path: ui.SafeLine(sk.Path), Reason: cleanLine(sk.Reason), Fix: ui.SafeLine(sk.Fix)})
	}
	return r
}
