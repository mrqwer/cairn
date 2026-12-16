package confighub

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/confighub/tomledit"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/pelletier/go-toml/v2"
)

// Adopt verdicts (spec 10): one per found item.
const (
	VerdictCanAdopt    = "can adopt"
	VerdictManaged     = "already managed"
	VerdictSecret      = "literal secret"
	VerdictExecutable  = "executable"
	VerdictConflict    = "conflict"
	VerdictUnsupported = "unsupported"
	VerdictMalformed   = "malformed"
)

// KindAdopt is the history kind of cairn config adopt (and of its capture
// back, adopt --from).
const KindAdopt = "config.adopt"

// OwnAdopt is the ownership of an op that changed only an ownership record
// (adopt, capture back): no tool file is written for it.
const OwnAdopt = "adopt"

// maxScanEntries bounds one scan (spec 10).
const maxScanEntries = 2000

// ErrAdoptConflict: an item cannot be adopted under its id: the hub has an
// item (or source file) of that id already, or the tools hold different
// content under it and no one tool was chosen.
var ErrAdoptConflict = errors.New("adopt conflict")

// Found is one item a scan found in a tool's own files, with its verdict.
// Value is the entry's parsed value and Bytes a file's content: both may
// hold the user's secrets and are never printed as they are (see
// ShowFound). Detail never holds a value: for a literal secret it names
// the environment variable to export.
type Found struct {
	Tool, Kind, ID, Path, Key, Verdict, Detail string
	Executable                                 bool
	Value                                      any
	Bytes                                      []byte

	ref   Ref
	scope string
	// item is the hub item that renders exactly what was found (nil when
	// it cannot be adopted); tree a skill directory's files.
	item *Item
	tree map[string][]byte
	// hash is what the ownership record holds (content, directory or
	// value hash); fp compares the content of one id across tools.
	hash, fp string
	// target, desired and trustHash are what an approval covers (spec 12).
	target    Resolved
	desired   Desired
	trustHash string
	src       scanSource
	// wrapper: an MCP server whose references need the exec wrapper.
	wrapper bool
}

// scanSource is how a found is read again (compare-and-swap before adopt).
type scanSource struct {
	kind              string // file, dir, entry, hook
	base, rel, format string
	key, prefix       string
	event             string
}

// Ref is the item reference (kind.id or kind.tool.id).
func (f Found) Ref() string { return f.ref.String() }

// Name is "<tool>:<ref>", what --item and --show take.
func (f Found) Name() string { return f.Tool + ":" + f.ref.String() }

// Adoptable reports whether the verdict lets the item be accepted.
func (f Found) Adoptable() bool {
	return f.item != nil && (f.Verdict == VerdictCanAdopt || f.Verdict == VerdictExecutable || f.Verdict == VerdictConflict)
}

// NeedsWrapper reports an MCP server whose env references only the
// cairn config exec wrapper can pass on that target.
func (f Found) NeedsWrapper() bool { return f.wrapper }

// Choice is one item to adopt: Ref, optionally narrowed to one Tool (needed
// when the tools hold different content under the id). Approve records
// trust for an executable item; only a terminal acceptance that showed the
// item in full (AdoptPrompt) sets it.
type Choice struct {
	Tool, Ref string
	Approve   bool
}

// ShowFound is one found item for --show: its name, verdict, location and
// content, with literal secrets masked and everything redacted and
// stripped of control characters (spec 10).
func ShowFound(f Found) string {
	var b strings.Builder
	b.WriteString(cleanLine(f.Name()) + "  " + cleanLine(f.Verdict) + "\n")
	b.WriteString("  path: " + ui.SafeLine(targetLabel(f.Path, f.Key)) + "\n")
	if f.Detail != "" {
		b.WriteString("  detail: " + cleanLine(f.Detail) + "\n")
	}
	var body []byte
	switch {
	case f.tree != nil:
		body = treeText(f.tree)
	case f.Bytes != nil:
		body = Normalize(f.Bytes)
	case f.Value != nil:
		top := strings.ToLower(f.ID)
		body = pretty(maskSecrets(f.Value, f.Kind == KindSetting && (top == "env" || top == "headers"), f.ID))
	}
	b.WriteString(cleanText(string(body)))
	return b.String()
}

// AdoptPrompt is what accepting an executable found approves, shown
// exactly as apply's trust prompt shows it (spec 12): every argument
// quoted, nothing redacted or shortened.
func AdoptPrompt(f Found) string {
	if f.item == nil {
		return ""
	}
	return TrustPrompt(Step{Item: *f.item, Desired: f.desired,
		Rendering: Rendering{Tool: f.Tool, Path: f.Path, Key: f.Key}})
}

// hubValue is a hub env or header value as TOML takes it.
func hubValue(v Value) any {
	if v.Env == "" {
		return v.Literal
	}
	m := map[string]any{"env": v.Env}
	if v.Prefix != "" {
		m["prefix"] = v.Prefix
	}
	return m
}

func hubValues(m map[string]Value) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		out[k] = hubValue(v)
	}
	return out
}

// hubTableOrder is the key order of an item table cairn writes.
var hubTableOrder = []string{"tools", "file", "event", "matcher", "command", "args", "env", "url", "headers", "source", "marketplace"}

// hubTable is the hub.toml declaration of it: the table path and its body,
// or for a setting the [setting.<tool>] table path and the key's value.
func hubTable(it Item) (tablePath string, body []byte, err error) {
	if it.Ref.Kind == KindSetting {
		b, err := tomlValue(it.Setting)
		return tomledit.Path(KindSetting, it.Ref.Tool), b, err
	}
	m := map[string]any{}
	if !IsPerTool(it.Ref.Kind) {
		m["tools"] = strSlice(it.Tools)
	}
	switch it.Ref.Kind {
	case KindMCP:
		if it.Command != "" {
			m["command"] = it.Command
		}
		if len(it.Args) > 0 {
			m["args"] = strSlice(it.Args)
		}
		if len(it.Env) > 0 {
			m["env"] = hubValues(it.Env)
		}
		if it.URL != "" {
			m["url"] = it.URL
		}
		if len(it.Headers) > 0 {
			m["headers"] = hubValues(it.Headers)
		}
	case KindHook:
		m["event"], m["command"] = it.Event, strSlice(it.Argv)
		if it.Matcher != "" {
			m["matcher"] = it.Matcher
		}
	case KindPlugin:
		m["source"] = it.PluginSource
		if it.Marketplace != "" {
			m["marketplace"] = it.Marketplace
		}
	}
	segs := []string{it.Ref.Kind, it.Ref.ID}
	if IsPerTool(it.Ref.Kind) {
		segs = []string{it.Ref.Kind, it.Ref.Tool, it.Ref.ID}
	}
	tablePath = tomledit.Path(segs...)
	body, err = tomledit.RenderTable(tablePath, m, hubTableOrder)
	return tablePath, body, err
}

// hubDeclares reports whether the hub.toml document declares ref (also a
// disabled item, which Load leaves out).
func hubDeclares(doc map[string]any, ref Ref) bool {
	key := ref.Kind + "." + ref.ID
	if IsPerTool(ref.Kind) {
		key = ref.Kind + "." + ref.Tool + "." + ref.ID
	}
	var cur any = doc
	for _, seg := range strings.SplitN(key, ".", 3) {
		m, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		if cur, ok = m[seg]; !ok {
			return false
		}
	}
	return true
}

// declare adds it to the hub.toml bytes doc with tomledit (checked by its
// invariant): a new table, or a key in [setting.<tool>].
func declare(doc []byte, it Item) ([]byte, error) {
	tablePath, body, err := hubTable(it)
	if err != nil {
		return nil, err
	}
	if it.Ref.Kind == KindSetting {
		if _, ok, err := tomledit.GetTable(doc, tablePath); err == nil && ok {
			return tomledit.SetKey(doc, tablePath, tomledit.Path(it.Ref.ID), body)
		}
		tb, err := tomledit.RenderTable(tablePath, map[string]any{it.Ref.ID: it.Setting}, nil)
		if err != nil {
			return nil, err
		}
		return tomledit.SetTable(doc, tablePath, tb)
	}
	return tomledit.SetTable(doc, tablePath, body)
}

// adoptGroup is one hub item to create from the founds of one id.
type adoptGroup struct {
	ref     Ref
	founds  []*Found
	approve map[string]bool
}

// pickAdopt turns choices into hub items to create; nothing chosen that
// cannot be adopted gets through.
func pickAdopt(found []Found, cs []Choice) ([]*adoptGroup, error) {
	byName := map[string]*Found{}
	byRef := map[string][]*Found{}
	for i := range found {
		f := &found[i]
		byName[f.Name()] = f
		byRef[f.Ref()] = append(byRef[f.Ref()], f)
	}
	groups := map[string]*adoptGroup{}
	var order []string
	for _, c := range cs {
		r, err := ParseRef(c.Ref)
		if err != nil {
			return nil, errors.New(cleanLine(err.Error()))
		}
		var sel []*Found
		if c.Tool != "" {
			f := byName[c.Tool+":"+r.String()]
			if f == nil {
				return nil, fmt.Errorf("nothing to adopt found as %s (see: cairn config adopt)", cleanLine(c.Tool+":"+r.String()))
			}
			sel = []*Found{f}
		} else {
			all := byRef[r.String()]
			if len(all) == 0 {
				return nil, fmt.Errorf("nothing to adopt found as %s (see: cairn config adopt)", cleanLine(r.String()))
			}
			for _, f := range all {
				if f.Verdict == VerdictCanAdopt || f.Verdict == VerdictExecutable || f.Verdict == VerdictConflict {
					sel = append(sel, f)
				}
			}
			if len(sel) == 0 {
				sel = all[:1]
			}
		}
		for _, f := range sel {
			switch {
			case f.Verdict == VerdictCanAdopt, f.Verdict == VerdictExecutable:
			case f.Verdict == VerdictConflict && f.item != nil && c.Tool != "":
			case f.Verdict == VerdictConflict:
				return nil, fmt.Errorf("%w: %s: %s", ErrAdoptConflict, cleanLine(f.Name()), cleanLine(f.Detail))
			default:
				return nil, fmt.Errorf("cannot adopt %s: %s: %s", cleanLine(f.Name()), f.Verdict, cleanLine(f.Detail))
			}
			g := groups[r.String()]
			if g == nil {
				g = &adoptGroup{ref: r, approve: map[string]bool{}}
				groups[r.String()] = g
				order = append(order, r.String())
			}
			if !slices.Contains(g.founds, f) {
				g.founds = append(g.founds, f)
			}
			g.approve[f.Name()] = g.approve[f.Name()] || c.Approve
		}
	}
	var out []*adoptGroup
	for _, k := range order {
		g := groups[k]
		for _, f := range g.founds[1:] {
			if f.fp != g.founds[0].fp || f.Tool == g.founds[0].Tool {
				return nil, fmt.Errorf("%w: %s differs between the chosen tools; choose one with --item <tool>:%s", ErrAdoptConflict, cleanLine(k), cleanLine(k))
			}
		}
		out = append(out, g)
	}
	return out, nil
}

// item is the hub item of a group: the first found's, for every tool.
func (g *adoptGroup) item() Item {
	it := *g.founds[0].item
	var tools []string
	for _, f := range g.founds {
		tools = append(tools, f.Tool)
	}
	sort.Strings(tools)
	it.Tools = slices.Compact(tools)
	return it
}

// sources are the hub source files of a group's item, relative to the hub
// directory.
func (g *adoptGroup) sources() map[string][]byte {
	f := g.founds[0]
	switch {
	case f.tree != nil:
		out := map[string][]byte{}
		for n, b := range f.tree {
			out["skills/"+f.ID+"/"+n] = b
		}
		return out
	case f.item.Body != "":
		return map[string][]byte{f.item.Body: f.Bytes}
	}
	return nil
}

// where is the hub declaration file of a group's item and the prefix of
// its source files, both relative to the user hub directory: hub.toml and
// "" for a user item, projects/<id>.toml and projects/<id>/ for a project
// override.
func (g *adoptGroup) where() (docRel, prefix string) {
	it := g.founds[0].item
	if pid, ok := strings.CutPrefix(it.Scope, "project:"); ok && it.Layer == LayerProject {
		return "projects/" + pid + ".toml", "projects/" + pid + "/"
	}
	return hubFileName, ""
}

// adoptDoc is one hub declaration file adopt edits.
type adoptDoc struct {
	key           string
	before, after []byte
	exists        bool
	parsed        map[string]any
}

// readAdoptDoc reads a declaration file below the user hub directory: the
// user's hub.toml must exist; a project override that does not is created.
func readAdoptDoc(dir, docRel string) (*adoptDoc, error) {
	d := &adoptDoc{key: "user"}
	if pid, ok := strings.CutPrefix(docRel, "projects/"); ok {
		d.key = LayerProject + "/" + strings.TrimSuffix(pid, ".toml")
	}
	data, _, err := fsx.Root{}.ReadFileBeneath(dir, docRel, maxHubFile)
	switch {
	case errors.Is(err, fs.ErrNotExist) && docRel == hubFileName:
		return nil, errors.New("there is no hub yet; create it with cairn config init")
	case errors.Is(err, fs.ErrNotExist):
		d.after = []byte("version = 1\n")
		d.parsed = map[string]any{}
		return d, nil
	case err != nil:
		return nil, fmt.Errorf("read %s: %s", ui.SafeLine(filepath.Join(dir, docRel)), safeMsg(err))
	}
	if err := toml.Unmarshal(data, &d.parsed); err != nil {
		return nil, fmt.Errorf("%s does not parse; fix it first (cairn config validate)", ui.SafeLine(filepath.Join(dir, docRel)))
	}
	d.before, d.after, d.exists = data, data, true
	return d, nil
}

// createHub creates a hub source file exclusively: the hub is private
// (directories 0700, files 0600), confined below the hub directory.
var createHub = func(base, rel string, data []byte) error {
	return fsx.Root{}.CreateExclusiveBeneathDirs(base, rel, data, 0o600, 0o700)
}

// afterAdoptPlan, when set (tests only), sees the plan Adopt checks.
var afterAdoptPlan func(p *Plan)

// Adopt creates hub sources for the chosen founds (spec 10), under the
// confighub lock: each found is read again and must be unchanged; an item
// the hub already declares (even disabled) or a source file already there
// is a conflict and nothing is written; sources are created exclusively
// below <Config>/hub and declared in hub.toml with tomledit. The hub is
// then reloaded and planned over the new ownership records (hub-adopted,
// of the bytes found): every adopted rendering must be in sync, else
// everything is put back. Trust is recorded only for an executable found
// whose choice says Approve (and only at the hash that was shown). One
// config.adopt event records it all. No tool file is opened for writing.
func Adopt(ctx context.Context, h Hub, found []Found, cs []Choice, hs history.Store) (Result, error) {
	var res Result
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if h.Broken {
		return res, ErrHubInvalid
	}
	groups, err := pickAdopt(found, cs)
	if err != nil {
		return res, err
	}
	if len(groups) == 0 {
		return res, ErrUnchanged
	}
	e := h.Env
	dir := userHubDir(h)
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
	docs := map[string]*adoptDoc{}
	var refs []Ref
	for _, g := range groups {
		it := g.item()
		docRel, prefix := g.where()
		d := docs[docRel]
		if d == nil {
			if d, err = readAdoptDoc(dir, docRel); err != nil {
				return res, err
			}
			docs[docRel] = d
		}
		for _, f := range g.founds {
			if _, owned := inv.GetKey(f.Path, f.Key); owned {
				return res, fmt.Errorf("cannot adopt %s: %s", cleanLine(f.Name()), VerdictManaged)
			}
			if !f.unchanged() {
				return res, fmt.Errorf("%s: %w", cleanLine(f.Name()), ErrChanged)
			}
		}
		if hubDeclares(d.parsed, g.ref) {
			return res, fmt.Errorf("%w: %s already has %s", ErrAdoptConflict, ui.SafeLine(docRel), cleanLine(g.ref.String()))
		}
		for rel := range g.sources() {
			if pathTaken(dir, prefix+rel) {
				return res, fmt.Errorf("%w: the hub already has a file %s", ErrAdoptConflict, ui.SafeLine(prefix+rel))
			}
		}
		if g.ref.Kind == KindSkill && pathTaken(dir, prefix+"skills/"+g.ref.ID) {
			return res, fmt.Errorf("%w: the hub already has %sskills/%s", ErrAdoptConflict, ui.SafeLine(prefix), ui.SafeLine(g.ref.ID))
		}
		if d.after, err = declare(d.after, it); err != nil {
			return res, fmt.Errorf("cannot declare %s in %s: %s", cleanLine(g.ref.String()), ui.SafeLine(docRel), safeMsg(err))
		}
		refs = append(refs, g.ref)
	}
	if err := ctx.Err(); err != nil {
		res.Interrupted = true
		return res, err
	}

	var wr []written
	var ops []Op
	fail := func(err error) (Result, error) {
		if theirs, ours := rollback(wr); len(theirs)+len(ours) > 0 {
			return Result{}, fmt.Errorf("%w; and these hub files could not be put back: %s", err, strings.Join(append(theirs, ours...), ", "))
		}
		return Result{}, err
	}
	for _, g := range groups {
		srcs := g.sources()
		_, prefix := g.where()
		key := g.item().LayerKey() + ":" + g.ref.String()
		for _, rel := range sortedKeys(srcs) {
			rel2 := prefix + rel
			top := newDirs(dir, rel2)
			if err := createHub(dir, rel2, srcs[rel]); err != nil {
				if errors.Is(err, fs.ErrExist) {
					err = fmt.Errorf("%w: the hub already has a file %s", ErrAdoptConflict, ui.SafeLine(rel2))
				}
				return fail(err)
			}
			p := filepath.Join(dir, rel2)
			wr = append(wr, written{base: dir, rel: rel2, top: top, topNew: top != "",
				fc: history.FileChange{Path: p, After: srcs[rel], AfterExists: true}})
			ops = append(ops, Op{Item: key, Path: p, Ownership: OwnHub, AfterHash: ContentHash(srcs[rel]), AfterExists: true})
		}
	}
	for _, docRel := range sortedKeys(docs) {
		d := docs[docRel]
		hubPath := filepath.Join(dir, docRel)
		var err error
		top := ""
		if d.exists {
			err = writeAtomic(dir, docRel, d.after)
		} else {
			top = newDirs(dir, docRel)
			err = createHub(dir, docRel, d.after)
		}
		if err != nil {
			return fail(fmt.Errorf("write %s: %s", ui.SafeLine(hubPath), safeMsg(err)))
		}
		wr = append(wr, written{base: dir, rel: docRel, top: top, topNew: top != "",
			fc: history.FileChange{Path: hubPath, Before: d.before, After: d.after, BeforeExists: d.exists, AfterExists: true}})
		ops = append(ops, Op{Item: d.key + ":" + refs[0].String(), Path: hubPath, Ownership: OwnHub,
			BeforeHash: fileHash(d.before, d.exists), AfterHash: ContentHash(d.after), BeforeExists: d.exists, AfterExists: true})
	}

	nh, ps := Load(e)
	if nh.Broken {
		var msgs []string
		for _, p := range ps {
			if !p.Warn {
				msgs = append(msgs, p.String())
			}
		}
		return fail(fmt.Errorf("the adopted items do not load (%s); nothing was adopted", strings.Join(msgs, "; ")))
	}
	for _, g := range groups {
		for _, f := range g.founds {
			key := g.item().LayerKey() + ":" + g.ref.String() + "@" + f.Tool
			rec := inventory.Entry{Path: f.Path, Key: f.Key, Class: inventory.HubAdopted, Policy: key, SHA256: f.hash}
			inv.Upsert(rec)
			ops = append(ops, Op{Item: key, Tool: f.Tool, Path: f.Path, Key: f.Key, Ownership: OwnAdopt,
				BeforeHash: f.hash, AfterHash: f.hash, BeforeExists: true, AfterExists: true, InvAfter: recordOf(rec, true)})
		}
	}
	p, err := buildPlan(context.WithoutCancel(ctx), nh, Filter{Items: refs, NoOrphans: true}, inv)
	if err != nil {
		return fail(err)
	}
	if afterAdoptPlan != nil {
		afterAdoptPlan(&p)
	}
	approved := map[string]string{}
	for _, g := range groups {
		for _, f := range g.founds {
			var s *Step
			for i := range p.Steps {
				if p.Steps[i].Item.Ref.String() == g.ref.String() && p.Steps[i].Rendering.Tool == f.Tool {
					s = &p.Steps[i]
				}
			}
			switch {
			case s == nil:
				return fail(fmt.Errorf("%s: the hub does not render it after adopting; nothing was adopted", cleanLine(f.Name())))
			case s.Rendering.Path != f.Path || s.Rendering.Key != f.Key:
				return fail(fmt.Errorf("%s: the hub renders it to another place; nothing was adopted", cleanLine(f.Name())))
			case s.Rendering.State != StateInSync && (!s.gated || s.gatedState != StateInSync):
				return fail(fmt.Errorf("%s: after adopting it would be %s, not in sync; nothing was adopted", cleanLine(f.Name()), s.Rendering.State))
			}
			rd := s.Rendering
			if f.Executable && g.approve[f.Name()] {
				if s.trustKey == "" || s.trustHash == "" || s.trustHash != f.trustHash {
					return fail(fmt.Errorf("%s: what was approved is not what the hub renders; nothing was adopted", cleanLine(f.Name())))
				}
				approved[s.trustKey] = s.trustHash
				rd.State, rd.Trusted, rd.Fix = StateInSync, true, ""
			}
			res.Written = append(res.Written, rd)
		}
	}
	fc, tops, err := recordTrust(e, approved)
	if err != nil {
		return fail(err)
	}
	if fc != nil {
		wr = append(wr, written{base: TrustDir(e), rel: filepath.Base(fc.Path), fc: *fc})
		ops = append(ops, tops...)
	}
	var names []string
	for _, r := range refs {
		names = append(names, r.String())
	}
	sum := "adopt " + strings.Join(names, ", ")
	if len(names) > 5 {
		sum = "adopt " + strings.Join(names[:5], ", ") + fmt.Sprintf(", +%d more", len(names)-5)
	}
	return commit(e, hs, inv, KindAdopt, sum, wr, ops, &res)
}
