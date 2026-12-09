package confighub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/mrqwer/cairn/internal/agents/index"
	"github.com/mrqwer/cairn/internal/confighub/jsonedit"
	"github.com/mrqwer/cairn/internal/confighub/mdblock"
	"github.com/mrqwer/cairn/internal/confighub/tomledit"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/history"
	"github.com/mrqwer/cairn/internal/inventory"
	"github.com/mrqwer/cairn/internal/knowledge"
	"github.com/mrqwer/cairn/internal/ui"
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

// Choice is one item to adopt: Ref, optionally narrowed to one Tool (needed
// when the tools hold different content under the id). Approve records
// trust for an executable item; only a terminal acceptance that showed the
// item in full (AdoptPrompt) sets it.
type Choice struct {
	Tool, Ref string
	Approve   bool
}

type scanner struct {
	e        Env
	h        Hub
	f        Filter
	inv      *inventory.Inventory
	reserved map[string]map[string]string
	out      []Found
	skipped  []Skipped
	n        int
	full     bool
}

// Scan finds, read only, the items in every enabled descriptor location
// of the chosen tools (f.Tools, else confighub.tools, else every tool) that
// the hub could adopt (spec 10): at most 8 MiB per file and 2 000 entries,
// skill directories to depth 4, no symlink followed, of ~/.claude.json only
// mcpServers. It starts no process. Project locations are read with
// f.Project. Things it cannot read are listed as skipped.
func Scan(ctx context.Context, h Hub, f Filter) ([]Found, []Skipped, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	e := h.Env
	ds, _ := LoadDescriptors(e)
	inv, err := loadOwned(e)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %s", ErrInventoryCorrupt, safeMsg(err))
	}
	tools := f.Tools
	if len(tools) == 0 {
		tools = e.Tools
	}
	for _, t := range tools {
		if !slices.ContainsFunc(ds, func(d Descriptor) bool { return d.Tool == t }) {
			return nil, nil, fmt.Errorf("unknown tool %s", cleanLine(t))
		}
	}
	sc := &scanner{e: e, h: h, f: f, inv: inv, reserved: ReservedSettings(ds)}
	for _, d := range ds {
		if len(tools) > 0 && !slices.Contains(tools, d.Tool) {
			continue
		}
		for _, t := range d.Targets {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			if !t.Enabled || t.Kind == KindSnippet {
				continue
			}
			switch {
			case t.Scope == "user":
				sc.target(d, t, "")
			case f.Project != "":
				sc.target(d, t, f.Project)
			}
		}
	}
	sc.conflicts()
	sort.SliceStable(sc.out, func(i, j int) bool {
		a, b := sc.out[i], sc.out[j]
		return slices.Compare([]string{a.Ref(), a.Tool, a.Path, a.Key}, []string{b.Ref(), b.Tool, b.Path, b.Key}) < 0
	})
	sort.SliceStable(sc.skipped, func(i, j int) bool { return sc.skipped[i].Path < sc.skipped[j].Path })
	return sc.out, sc.skipped, nil
}

func (sc *scanner) skip(p, reason string) {
	s := Skipped{Path: ui.SafeLine(p), Reason: cleanLine(reason)}
	if !slices.Contains(sc.skipped, s) {
		sc.skipped = append(sc.skipped, s)
	}
}

// room counts one entry; past the limit the scan stops (reported once).
func (sc *scanner) room(where string) bool {
	if sc.n >= maxScanEntries {
		if !sc.full {
			sc.full = true
			sc.skip(where, fmt.Sprintf("scan stopped after %d entries (the limit); narrow it with --tool", maxScanEntries))
		}
		return false
	}
	sc.n++
	return true
}

// readErr lists a file the scan cannot read as skipped; a missing one is
// nothing to adopt.
func (sc *scanner) readErr(p string, err error) {
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case errors.Is(err, fsx.ErrSymlink):
		sc.skip(p, "symlinked; not followed")
	case errors.Is(err, fsx.ErrTooLarge):
		sc.skip(p, "larger than 8 MiB")
	default:
		sc.skip(p, "cannot read: "+safeMsg(err))
	}
}

func (sc *scanner) target(d Descriptor, t Target, project string) {
	tt := t
	if t.Ownership == "native" {
		tt.Base, tt.Path, tt.Key = t.ReadBack.Base, t.ReadBack.Path, t.ReadBack.Key
	}
	r, err := Resolve(sc.e, d, tt, Item{Ref: Ref{Kind: t.Kind, Tool: d.Tool, ID: placeholderID}}, project)
	if err != nil {
		if !errors.Is(err, ErrBaseMissing) && !errors.Is(err, ErrProjectUnknown) {
			sc.skip(d.Tool+" "+t.Kind+"/"+t.Scope, safeMsg(err))
		}
		return
	}
	switch {
	case t.Ownership == "block":
		sc.block(d, t, r)
	case t.Format == "dir", t.Ownership == "file":
		sc.listing(d, t, r, project)
	case t.Shape == "claude-hook":
		sc.claudeHooks(d, t, r, project)
	case t.Ownership == "entry", t.Ownership == "native":
		sc.entries(d, t, r, project)
	}
}

// hubHas reports whether the hub declares ref (in any layer).
func (sc *scanner) hubHas(ref Ref) bool {
	for _, its := range [][]Item{sc.h.Items, sc.h.Replaced} {
		for _, it := range its {
			if it.Ref.String() == ref.String() {
				return true
			}
		}
	}
	return false
}

// newItem is the user-layer item for one tool.
func newItem(ref Ref, tool string) *Item {
	return &Item{Ref: ref, Layer: "user", File: hubFileName, Scope: "user", Tools: []string{tool}}
}

// issues is what decides a found's verdict.
type issues struct {
	managed                  bool
	malformed, secret, unsup string
	hubBody                  string // a hub source file of that name exists
}

func (sc *scanner) decide(f *Found, it *Item, is issues) {
	switch {
	case is.managed:
		f.Verdict, f.Detail = VerdictManaged, "cairn already manages it (cairn config status)"
	case is.malformed != "":
		f.Verdict, f.Detail = VerdictMalformed, is.malformed
	case is.secret != "":
		f.Verdict, f.Detail = VerdictSecret, is.secret
	case f.scope == "project":
		f.Verdict, f.Detail = VerdictUnsupported, "project items need project overrides, which this version does not adopt yet"
	case sc.hubHas(f.ref):
		f.Verdict, f.Detail = VerdictConflict, "the hub already has "+f.ref.String()+"; rename one of them, or make this copy the hub's source with cairn config adopt --from on its path"
	case is.hubBody != "":
		f.Verdict, f.Detail = VerdictConflict, "the hub already has a file "+is.hubBody+"; move it away first"
	case is.unsup != "":
		f.Verdict, f.Detail = VerdictUnsupported, is.unsup
	case f.Executable:
		f.Verdict, f.Detail = VerdictExecutable, "runs code: accepting it on a terminal shows it in full and approves it; with --yes it is adopted untrusted"
		f.item = it
	default:
		f.Verdict = VerdictCanAdopt
		f.item = it
	}
	sc.out = append(sc.out, *f)
}

// userHubDir is the user layer's hub directory.
func userHubDir(h Hub) string {
	if len(h.Layers) > 0 {
		return h.Layers[0].Dir
	}
	return filepath.Join(h.Env.XDG.Config, hubDirName)
}

// hubPathTaken reports whether rel exists below the user hub directory.
func hubPathTaken(h Hub, rel string) bool {
	_, err := fsx.Root{}.ReadDirBeneath(userHubDir(h), rel)
	if err == nil {
		return true
	}
	_, _, err = fsx.Root{}.ReadFileBeneath(userHubDir(h), rel, 1)
	return !errors.Is(err, fs.ErrNotExist)
}

// secretLine names the first line of text that index.Redact would mask.
func secretLine(text []byte) string {
	for i, l := range strings.Split(string(text), "\n") {
		if index.Redact(l) != l {
			return fmt.Sprintf("line %d holds a literal secret; move it into an environment variable and remove it from the file, then adopt again", i+1)
		}
	}
	return ""
}

// block scans a context file (spec 10: a hand-written one is adopted whole
// as section <tool>-<scope>).
func (sc *scanner) block(d Descriptor, t Target, r Resolved) {
	data, _, err := fsx.Root{}.ReadFileBeneath(r.Base, r.Rel, maxConfigFile)
	if err != nil {
		sc.readErr(r.Abs, err)
		return
	}
	if !sc.room(r.Abs) {
		return
	}
	id := d.Tool + "-" + t.Scope
	ref := Ref{Kind: KindContext, ID: id}
	f := Found{Tool: d.Tool, Kind: KindContext, ID: id, Path: r.Abs, Bytes: data, ref: ref, scope: t.Scope,
		hash: ContentHash(data), fp: ContentHash(data), src: scanSource{kind: "file", base: r.Base, rel: r.Rel}}
	it := newItem(ref, d.Tool)
	it.Body = "context/" + id + ".md"
	var is issues
	_, is.managed = sc.inv.GetKey(r.Abs, "")
	if !utf8.Valid(data) {
		is.malformed = "not UTF-8"
	} else if blk, err := mdblock.Find(Normalize(data)); err != nil {
		is.malformed = "cairn markers: " + safeMsg(err)
	} else if blk.Found && !is.managed {
		is.unsup = "it holds cairn's markers but cairn has no record of them (copied from another machine?); remove the markers to adopt the file"
	}
	is.secret = secretLine(data)
	if hubPathTaken(sc.h, it.Body) {
		is.hubBody = it.Body
	}
	sc.decide(&f, it, is)
}

// idPatternOf turns a path's last segment with the {id} placeholder into a
// pattern of item ids; ok is false when the placeholder is elsewhere.
func idPatternOf(rel string) (dir string, re *regexp.Regexp, pre, suf string, ok bool) {
	dir, name := path.Dir(rel), path.Base(rel)
	if strings.Contains(dir, placeholderID) || !strings.Contains(name, placeholderID) {
		return "", nil, "", "", false
	}
	pre, suf, _ = strings.Cut(name, placeholderID)
	return dir, regexp.MustCompile("^" + regexp.QuoteMeta(pre) + "(" + idRe.String()[1:len(idRe.String())-1] + ")" + regexp.QuoteMeta(suf) + "$"), pre, suf, true
}

// listing scans a directory of files (rules, commands, agents) or of skill
// directories: one found per entry named like an item id.
func (sc *scanner) listing(d Descriptor, t Target, r Resolved, project string) {
	dir, re, pre, suf, ok := idPatternOf(r.Rel)
	if !ok {
		return
	}
	ents, err := fsx.Root{}.ReadDirBeneath(r.Base, dir)
	if err != nil {
		sc.readErr(filepath.Join(r.Base, dir), err)
		return
	}
	sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
	for _, ent := range ents {
		name := ent.Name()
		abs := filepath.Join(r.Base, dir, name)
		m := re.FindStringSubmatch(name)
		if m == nil {
			if strings.HasPrefix(name, pre) && strings.HasSuffix(name, suf) && !strings.HasPrefix(name, ".") {
				if !sc.room(abs) {
					return
				}
				sc.skip(abs, "the name is not a valid item id ([a-z0-9][a-z0-9_-]{0,63})")
			}
			continue
		}
		if !sc.room(abs) {
			return
		}
		switch typ := ent.Type(); {
		case typ&fs.ModeSymlink != 0:
			sc.skip(abs, "symlinked; not followed")
			continue
		case t.Format == "dir" && !typ.IsDir(), t.Format != "dir" && !typ.IsRegular():
			sc.skip(abs, "not a "+map[bool]string{true: "directory", false: "regular file"}[t.Format == "dir"])
			continue
		}
		rr, err := Resolve(sc.e, d, t, Item{Ref: Ref{Kind: t.Kind, Tool: d.Tool, ID: m[1]}}, project)
		if err != nil {
			sc.skip(abs, safeMsg(err))
			continue
		}
		if t.Format == "dir" {
			sc.skillDir(d, t, rr, m[1])
		} else {
			sc.file(d, t, rr, m[1])
		}
	}
}

func (sc *scanner) file(d Descriptor, t Target, r Resolved, id string) {
	data, _, err := fsx.Root{}.ReadFileBeneath(r.Base, r.Rel, maxConfigFile)
	if err != nil {
		sc.readErr(r.Abs, err)
		return
	}
	ref := Ref{Kind: t.Kind, ID: id}
	f := Found{Tool: d.Tool, Kind: t.Kind, ID: id, Path: r.Abs, Bytes: data, ref: ref, scope: t.Scope,
		hash: ContentHash(data), fp: ContentHash(data), src: scanSource{kind: "file", base: r.Base, rel: r.Rel}}
	it := newItem(ref, d.Tool)
	it.Body = t.Kind + "s/" + id + ".md"
	var is issues
	_, is.managed = sc.inv.GetKey(r.Abs, "")
	if t.Format == "markdown" && !utf8.Valid(data) {
		is.malformed = "not UTF-8"
	}
	is.secret = secretLine(data)
	if path.Ext(r.Rel) != ".md" {
		is.unsup = "only Markdown files are adopted"
	}
	if hubPathTaken(sc.h, it.Body) {
		is.hubBody = it.Body
	}
	sc.decide(&f, it, is)
}

func (sc *scanner) skillDir(d Descriptor, t Target, r Resolved, id string) {
	tree, err := readTree(r.Base, r.Rel)
	ref := Ref{Kind: KindSkill, ID: id}
	f := Found{Tool: d.Tool, Kind: KindSkill, ID: id, Path: r.Abs, ref: ref, scope: t.Scope,
		src: scanSource{kind: "dir", base: r.Base, rel: r.Rel}}
	it := newItem(ref, d.Tool)
	it.Body = "skills/" + id
	var is issues
	_, is.managed = sc.inv.GetKey(r.Abs, "")
	switch {
	case err == nil && len(tree) == 0:
		return // an empty directory holds nothing
	case errors.Is(err, errTreeLimit):
		is.unsup = errTreeLimit.Error()
	case errors.Is(err, fsx.ErrSymlink):
		is.unsup = "it holds a symlink, which is not followed"
	case err != nil:
		is.malformed = "cannot read: " + safeMsg(err)
	}
	if err == nil {
		f.tree, f.hash, f.fp = tree, DirHash(tree), DirHash(tree)
		fm := knowledge.ParseFrontmatter(tree["SKILL.md"])
		name, _ := fm.Get("name")
		desc, _ := fm.Get("description")
		if _, ok := tree["SKILL.md"]; !ok || !fm.Present || name.IsList || name.Scalar != id || desc.IsList || strings.TrimSpace(desc.Scalar) == "" {
			is.malformed = fmt.Sprintf("SKILL.md needs frontmatter with name: %s and a description", id)
		}
		for _, n := range sortedKeys(tree) {
			if utf8.Valid(tree[n]) {
				if l := secretLine(tree[n]); l != "" && is.secret == "" {
					is.secret = n + ": " + l
				}
			}
		}
	}
	if hubPathTaken(sc.h, it.Body) {
		is.hubBody = it.Body
	}
	sc.decide(&f, it, is)
}

// entries scans a JSON or TOML entry target (MCP servers, settings, agy
// hooks) or a native target's read-back file: one found per member of the
// object the key names. Of a JSON file only that member is decoded.
func (sc *scanner) entries(d Descriptor, t Target, r Resolved, project string) {
	prefix, ok := strings.CutSuffix(r.Key, placeholderID)
	if !ok || strings.Contains(prefix, placeholderID) || prefix != "" && !strings.HasSuffix(prefix, ".") {
		return
	}
	prefix = strings.TrimSuffix(prefix, ".")
	data, _, err := fsx.Root{}.ReadFileBeneath(r.Base, r.Rel, maxConfigFile)
	if err != nil {
		sc.readErr(r.Abs, err)
		return
	}
	format := docFormat(r.Target, r.Rel)
	container, err := memberOf(format, data, prefix)
	if err != nil {
		sc.skip(r.Abs, entryReason(err))
		return
	}
	for _, id := range sortedKeys(container) {
		key := id
		if prefix != "" {
			key = prefix + "." + id
		}
		where := r.Abs + "#" + key
		if t.Kind == KindSetting {
			if _, res := sc.reserved[d.Tool][id]; res {
				continue
			}
		}
		if !sc.room(where) {
			return
		}
		ref := Ref{Kind: t.Kind, ID: id}
		if IsPerTool(t.Kind) {
			ref.Tool = d.Tool
		}
		if _, err := ParseRef(ref.String()); err != nil || strings.Contains(id, ".") {
			sc.skip(where, "the name is not a valid item id")
			continue
		}
		rt, err := Resolve(sc.e, d, t, Item{Ref: ref}, project)
		if err != nil {
			sc.skip(where, safeMsg(err))
			continue
		}
		v := container[id]
		f := Found{Tool: d.Tool, Kind: t.Kind, ID: id, Path: r.Abs, Key: key, Value: v, ref: ref, scope: t.Scope,
			hash: ValueHash(v), src: scanSource{kind: "entry", base: r.Base, rel: r.Rel, format: format, key: key, prefix: prefix}}
		it, is := inverseOf(d, t, rt, &f, v)
		_, is.managed = sc.inv.GetKey(r.Abs, key)
		sc.decide(&f, it, is)
	}
}

// memberOf is the object at prefix ("" the root) of a JSON or TOML
// document; a missing one is empty. Of JSON only that member is decoded.
func memberOf(format string, data []byte, prefix string) (map[string]any, error) {
	norm := Normalize(data)
	if len(bytes.TrimSpace(norm)) == 0 {
		return map[string]any{}, nil
	}
	var v any
	if format == "json" && prefix != "" {
		if err := checkJSON(norm); err != nil {
			return nil, err
		}
		raw, ok, err := jsonedit.Get(norm, jsonPointer(prefix))
		if err != nil {
			return nil, err
		}
		if !ok {
			return map[string]any{}, nil
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&v); err != nil {
			return nil, errors.New("JSON does not parse: " + firstLine(err.Error()))
		}
	} else {
		doc, err := parseDoc(format, data)
		if err != nil {
			return nil, err
		}
		if prefix == "" {
			return doc, nil
		}
		var present bool
		if v, present, err = lookup(doc, prefix); err != nil || !present {
			return map[string]any{}, err
		}
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s is not an object", prefix)
	}
	return m, nil
}

// hookIDRe is what a generated hook id may hold.
var hookIDRe = regexp.MustCompile(`[^a-z0-9_-]+`)

// claudeHooks scans the hooks of Claude's settings.json: one found per
// element of each event's array, named <event>-<n>.
func (sc *scanner) claudeHooks(d Descriptor, t Target, r Resolved, project string) {
	data, _, err := fsx.Root{}.ReadFileBeneath(r.Base, r.Rel, maxConfigFile)
	if err != nil {
		sc.readErr(r.Abs, err)
		return
	}
	hooks, err := memberOf("json", data, "hooks")
	if err != nil {
		sc.skip(r.Abs, entryReason(err))
		return
	}
	for _, ev := range sortedKeys(hooks) {
		arr, ok := hooks[ev].([]any)
		if !ok || !hookKeyRe.MatchString("hooks."+ev+"[x]") {
			sc.skip(r.Abs+"#hooks."+ev, "not an array of hooks under a plain event name")
			continue
		}
		for i, el := range arr {
			base := strings.Trim(hookIDRe.ReplaceAllString(strings.ToLower(ev), "-"), "-_")
			if len(base) > 50 {
				base = base[:50]
			}
			id := fmt.Sprintf("%s-%d", base, i+1)
			key := "hooks." + ev + "[" + id + "]"
			where := r.Abs + "#" + key
			if !sc.room(where) {
				return
			}
			ref := Ref{Kind: KindHook, Tool: d.Tool, ID: id}
			if !ValidID(id) {
				sc.skip(where, "the event name makes no valid item id")
				continue
			}
			rt, err := Resolve(sc.e, d, t, Item{Ref: ref}, project)
			if err != nil {
				sc.skip(where, safeMsg(err))
				continue
			}
			rt.Key = rt.Key + "." + ev + "[" + id + "]"
			h := ValueHash(el)
			f := Found{Tool: d.Tool, Kind: KindHook, ID: id, Path: r.Abs, Key: key, Value: el, ref: ref, scope: t.Scope,
				hash: h, src: scanSource{kind: "hook", base: r.Base, rel: r.Rel, event: ev}}
			it, is := inverseOf(d, t, rt, &f, el)
			for _, en := range sc.inv.Entries {
				if en.Path == r.Abs && strings.HasPrefix(en.Key, "hooks."+ev+"[") && en.SHA256 == h {
					is.managed = true
				}
			}
			sc.decide(&f, it, is)
		}
	}
}

// inverseOf is the hub item that renders exactly v at target rt, or why
// there is none: the value is mapped back field by field, then rendered
// again; only an identical rendering is adoptable (spec 10: adopting never
// changes a tool file).
func inverseOf(d Descriptor, t Target, rt Resolved, f *Found, v any) (*Item, issues) {
	var is issues
	it := newItem(f.ref, d.Tool)
	var unsup string
	switch f.Kind {
	case KindMCP:
		unsup = inverseMCP(it, v)
		f.fp = mcpPrint(it)
	case KindSetting:
		conv, err := tomlCompatible(v)
		if err != nil {
			unsup = err.Error()
			break
		}
		it.Setting = conv
		if m, ok := conv.(map[string]any); ok && hasRefShape(m) {
			unsup = "the value looks like a hub reference table, which a setting cannot hold"
		}
	case KindPlugin:
		unsup = inversePlugin(it, v)
	case KindHook:
		if t.Shape == "claude-hook" {
			unsup = inverseClaudeHook(it, f.src.event, v)
		} else {
			unsup = inverseAgyHook(it, v)
		}
	default:
		unsup = "this kind is not adopted from an entry"
	}
	f.Executable = it.Executable(d.ExecKeys)
	if unsup != "" {
		is.unsup = unsup
		return it, is
	}
	if names := secretNames(*it); len(names) > 0 {
		is.secret = fmt.Sprintf("holds a literal secret; export it as the environment variable %s, reference that variable in the file instead and adopt again",
			strings.Join(names, ", "))
		if f.Kind == KindSetting {
			is.secret = fmt.Sprintf("holds a literal secret; a setting cannot reference one: export %s in your shell instead, remove it from the file and adopt again",
				strings.Join(names, ", "))
		}
		return it, is
	}
	var got any
	if t.Ownership == "native" && f.Kind == KindPlugin {
		got = pluginValue(*it)
	} else {
		var why string
		var err error
		got, why, err = renderValue(*it, t, d.Tool)
		switch {
		case err != nil:
			is.unsup = safeMsg(err)
			return it, is
		case why != "":
			is.unsup = why
			return it, is
		}
	}
	if h := ValueHash(got); h == "" || h != ValueHash(v) {
		is.unsup = "cairn would write it differently, so adopting it would change the file"
		if f.Kind == KindMCP && refMode(*it, t) == "wrapper" {
			is.unsup = "cairn writes its env references through the cairn config exec wrapper here, so adopting it would change the file"
		}
		return it, is
	}
	if _, _, err := hubTable(*it); err != nil {
		is.unsup = "it cannot be written to hub.toml: " + safeMsg(err)
		return it, is
	}
	f.target = rt
	f.desired = Desired{Resolved: rt, Value: got, Exists: true}
	if f.Executable {
		f.trustHash = TrustHash(RenderTrustValue(*it, rt, f.desired))
	}
	return it, is
}

// refRe is a value a tool expands: an optional prefix, then ${NAME}.
var refRe = regexp.MustCompile(`^(.*)\$\{([A-Za-z_][A-Za-z0-9_]*)\}$`)

// valueOf maps a rendered env or header string back to a hub value.
func valueOf(s string) Value {
	if m := refRe.FindStringSubmatch(s); m != nil && !strings.Contains(m[1], "${") {
		return Value{Env: m[2], Prefix: m[1]}
	}
	return Value{Literal: s}
}

func stringList(v any) ([]string, bool) {
	arr, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(arr))
	for _, x := range arr {
		s, ok := x.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

func valueMap(v any) (map[string]Value, bool) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, false
	}
	out := map[string]Value{}
	for k, x := range m {
		s, ok := x.(string)
		if !ok {
			return nil, false
		}
		out[k] = valueOf(s)
	}
	if len(out) == 0 {
		return nil, true
	}
	return out, true
}

// inverseMCP fills it from an MCP server value of any shape; the render
// check decides whether the shape matches.
func inverseMCP(it *Item, v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return "not an object"
	}
	for _, k := range sortedKeys(m) {
		x := m[k]
		bad := false
		switch k {
		case "type":
		case "command":
			it.Command, ok = x.(string)
			bad = !ok
		case "args":
			it.Args, ok = stringList(x)
			bad = !ok
		case "env":
			var vals map[string]Value
			vals, ok = valueMap(x)
			bad = !ok
			for n, val := range vals {
				if it.Env == nil {
					it.Env = map[string]Value{}
				}
				it.Env[n] = val
			}
		case "headers":
			it.Headers, ok = valueMap(x)
			bad = !ok
		case "url", "serverUrl":
			it.URL, ok = x.(string)
			bad = !ok
		case "env_vars":
			names, ok := stringList(x)
			bad = !ok
			for _, n := range names {
				if it.Env == nil {
					it.Env = map[string]Value{}
				}
				it.Env[n] = Value{Env: n}
			}
		case "bearer_token_env_var":
			s, ok := x.(string)
			bad = !ok
			it.Headers = map[string]Value{"Authorization": {Env: s, Prefix: "Bearer "}}
		default:
			return "field " + k + " has no hub equivalent"
		}
		if bad {
			return "field " + k + " has an unexpected type"
		}
	}
	if it.Command == "" && it.URL == "" {
		return "it has neither a command nor a url"
	}
	if it.Command != "" && it.URL != "" {
		return "it has both a command and a url"
	}
	return ""
}

// mcpPrint identifies an MCP server's content for the cross-tool
// comparison (values included; never printed).
func mcpPrint(it *Item) string {
	vals := func(m map[string]Value) map[string]any {
		out := map[string]any{}
		for k, v := range m {
			out[k] = map[string]any{"l": v.Literal, "e": v.Env, "p": v.Prefix}
		}
		return out
	}
	return ValueHash(map[string]any{"command": it.Command, "args": strSlice(it.Args), "url": it.URL,
		"env": vals(it.Env), "headers": vals(it.Headers)})
}

func inversePlugin(it *Item, v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return "not an object"
	}
	for k, x := range m {
		switch k {
		case "enabled":
			if x != true {
				return "the plugin is not enabled"
			}
		case "source":
			it.PluginSource, _ = x.(string)
		case "marketplace":
			it.Marketplace, _ = x.(string)
		default:
			return "field " + k + " has no hub equivalent"
		}
	}
	if it.PluginSource == "" {
		return "it names no source"
	}
	return ""
}

func inverseClaudeHook(it *Item, event string, v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return "not an object"
	}
	hs, _ := m["hooks"].([]any)
	if len(hs) != 1 {
		return "cairn adopts a hook element with exactly one command"
	}
	h, _ := hs[0].(map[string]any)
	cmd, _ := h["command"].(string)
	if h["type"] != "command" || cmd == "" {
		return "cairn adopts command hooks only"
	}
	argv, err := shellSplit(cmd)
	if err != nil {
		return "the command is not a plain argument list (" + err.Error() + ")"
	}
	it.Event, it.Argv = event, argv
	it.Matcher, _ = m["matcher"].(string)
	return ""
}

func inverseAgyHook(it *Item, v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return "not an object"
	}
	it.Event, _ = m["event"].(string)
	it.Matcher, _ = m["matcher"].(string)
	argv, ok := stringList(m["command"])
	if !ok || len(argv) == 0 || it.Event == "" {
		return "it needs an event and a command array"
	}
	it.Argv = argv
	return ""
}

// shellSplit undoes shellJoin: plain words and single-quoted parts (an
// embedded quote as '\”). Any other shell syntax is refused.
func shellSplit(s string) ([]string, error) {
	var out []string
	var cur strings.Builder
	word := false
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ':
			if word {
				out = append(out, cur.String())
				cur.Reset()
				word = false
			}
			i++
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return nil, errors.New("unbalanced quote")
			}
			cur.WriteString(s[i+1 : i+1+j])
			word, i = true, i+j+2
		case c == '\\' && i+1 < len(s) && s[i+1] == '\'':
			cur.WriteByte('\'')
			word, i = true, i+2
		case strings.IndexByte("\"$`|&;<>()*?[]{}~#!\\\t\n", c) >= 0:
			return nil, fmt.Errorf("shell syntax %q", string(c))
		default:
			cur.WriteByte(c)
			word, i = true, i+1
		}
	}
	if word {
		out = append(out, cur.String())
	}
	if len(out) == 0 {
		return nil, errors.New("empty")
	}
	return out, nil
}

// tomlCompatible is v with JSON numbers as TOML numbers; null has no TOML
// form.
func tomlCompatible(v any) (any, error) {
	switch x := v.(type) {
	case nil:
		return nil, errors.New("null has no TOML form")
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i, nil
		}
		f, err := x.Float64()
		if err != nil {
			return nil, errors.New("a number has no TOML form")
		}
		return f, nil
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			c, err := tomlCompatible(e)
			if err != nil {
				return nil, err
			}
			out[k] = c
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			c, err := tomlCompatible(e)
			if err != nil {
				return nil, err
			}
			out[i] = c
		}
		return out, nil
	}
	return v, nil
}

// secretNames are the environment variables to export instead of the
// literal secrets of it (names only, never a value).
func secretNames(it Item) []string {
	var out []string
	add := func(n string) {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	id := envName(it.Ref.ID)
	if it.Ref.Kind == KindSetting {
		var walk func(v any, inCreds bool, key string)
		walk = func(v any, inCreds bool, key string) {
			switch x := v.(type) {
			case map[string]any:
				for _, k := range sortedKeys(x) {
					lk := strings.ToLower(k)
					walk(x[k], inCreds || lk == "env" || lk == "headers", k)
				}
			case []any:
				for _, el := range x {
					walk(el, inCreds, key)
				}
			case string:
				if index.Redact(x) != x || inCreds && x != "" && literalIsSecret(key, x) {
					add(envName(key))
				}
			case int64, float64:
				if inCreds && literalIsSecret(key, fmt.Sprint(x)) {
					add(envName(key))
				}
			}
		}
		top := strings.ToLower(it.Ref.ID)
		walk(it.Setting, top == "env" || top == "headers", it.Ref.ID)
		return out
	}
	for _, k := range sortedKeys(it.Env) {
		if v := it.Env[k]; !v.IsRef() && v.Literal != "" && literalIsSecret(k, v.Literal) {
			add(envName(k))
		}
	}
	for _, k := range sortedKeys(it.Headers) {
		if v := it.Headers[k]; !v.IsRef() && v.Literal != "" && literalIsSecret(k, v.Literal) {
			if strings.EqualFold(k, "Authorization") {
				add(id + "_TOKEN")
			} else {
				add(envName(k))
			}
		}
	}
	if len(CheckLiteralSecrets(it)) > 0 && len(out) == 0 {
		add(id + "_TOKEN")
	}
	return out
}

// maskSecrets is v with every string that holds a literal secret (by the
// rules of the literal-secret check) replaced, for showing.
func maskSecrets(v any, inCreds bool, key string) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			lk := strings.ToLower(k)
			out[k] = maskSecrets(e, inCreds || lk == "env" || lk == "headers", k)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = maskSecrets(e, inCreds, key)
		}
		return out
	case string:
		if index.Redact(x) != x || inCreds && x != "" && literalIsSecret(key, x) {
			return "[literal secret: export " + envName(key) + "]"
		}
	case json.Number:
		if inCreds && literalIsSecret(key, string(x)) {
			return "[literal secret: export " + envName(key) + "]"
		}
	}
	return v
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

// conflicts marks one id with different content in two tools (spec 10):
// each adoptable copy is a conflict, adopted only with --item tool:ref.
func (sc *scanner) conflicts() {
	byRef := map[string][]int{}
	for i, f := range sc.out {
		if f.Verdict == VerdictCanAdopt || f.Verdict == VerdictExecutable {
			byRef[f.Ref()] = append(byRef[f.Ref()], i)
		}
	}
	for ref, is := range byRef {
		differ := false
		for _, i := range is[1:] {
			differ = differ || sc.out[i].fp != sc.out[is[0]].fp || sc.out[i].Tool == sc.out[is[0]].Tool
		}
		if !differ {
			continue
		}
		var tools []string
		for _, i := range is {
			tools = append(tools, sc.out[i].Tool)
		}
		sort.Strings(tools)
		for _, i := range is {
			f := &sc.out[i]
			f.Verdict = VerdictConflict
			f.Detail = fmt.Sprintf("%s differs between %s; choose one with --item %s", ref, strings.Join(slices.Compact(tools), " and "), f.Name())
		}
	}
}

// unchanged re-reads a found (compare-and-swap before adopt).
func (f Found) unchanged() bool {
	s := f.src
	switch s.kind {
	case "file":
		data, _, err := fsx.Root{}.ReadFileBeneath(s.base, s.rel, maxConfigFile)
		return err == nil && bytes.Equal(data, f.Bytes)
	case "dir":
		tree, err := readTree(s.base, s.rel)
		return err == nil && DirHash(tree) == f.hash
	case "entry", "hook":
		data, _, err := fsx.Root{}.ReadFileBeneath(s.base, s.rel, maxConfigFile)
		if err != nil {
			return false
		}
		if s.kind == "hook" {
			hooks, err := memberOf("json", data, "hooks")
			arr, _ := hooks[s.event].([]any)
			return err == nil && slices.ContainsFunc(arr, func(el any) bool { return ValueHash(el) == f.hash })
		}
		m, err := memberOf(s.format, data, s.prefix)
		v, ok := m[f.ID]
		return err == nil && ok && ValueHash(v) == f.hash
	}
	return false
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
	data, _, err := fsx.Root{}.ReadFileBeneath(dir, hubFileName, maxHubFile)
	if errors.Is(err, fs.ErrNotExist) {
		return res, errors.New("there is no hub yet; create it with cairn config init")
	}
	if err != nil {
		return res, fmt.Errorf("read %s: %s", ui.SafeLine(filepath.Join(dir, hubFileName)), safeMsg(err))
	}
	var hubDoc map[string]any
	if err := toml.Unmarshal(data, &hubDoc); err != nil {
		return res, fmt.Errorf("%s does not parse; fix it first (cairn config validate)", ui.SafeLine(filepath.Join(dir, hubFileName)))
	}
	doc := data
	var refs []Ref
	for _, g := range groups {
		for _, f := range g.founds {
			if _, owned := inv.GetKey(f.Path, f.Key); owned {
				return res, fmt.Errorf("cannot adopt %s: %s", cleanLine(f.Name()), VerdictManaged)
			}
			if !f.unchanged() {
				return res, fmt.Errorf("%s: %w", cleanLine(f.Name()), ErrChanged)
			}
		}
		if hubDeclares(hubDoc, g.ref) {
			return res, fmt.Errorf("%w: the hub already has %s", ErrAdoptConflict, cleanLine(g.ref.String()))
		}
		for rel := range g.sources() {
			if hubPathTaken(h, rel) {
				return res, fmt.Errorf("%w: the hub already has a file %s", ErrAdoptConflict, ui.SafeLine(rel))
			}
		}
		if g.ref.Kind == KindSkill && hubPathTaken(h, "skills/"+g.ref.ID) {
			return res, fmt.Errorf("%w: the hub already has skills/%s", ErrAdoptConflict, ui.SafeLine(g.ref.ID))
		}
		if doc, err = declare(doc, g.item()); err != nil {
			return res, fmt.Errorf("cannot declare %s in hub.toml: %s", cleanLine(g.ref.String()), safeMsg(err))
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
		for _, rel := range sortedKeys(srcs) {
			top := newDirs(dir, rel)
			if err := createExclusive(dir, rel, srcs[rel]); err != nil {
				if errors.Is(err, fs.ErrExist) {
					err = fmt.Errorf("%w: the hub already has a file %s", ErrAdoptConflict, ui.SafeLine(rel))
				}
				return fail(err)
			}
			p := filepath.Join(dir, rel)
			wr = append(wr, written{base: dir, rel: rel, top: top, topNew: top != "",
				fc: history.FileChange{Path: p, After: srcs[rel], AfterExists: true}})
			ops = append(ops, Op{Item: "user:" + g.ref.String(), Path: p, Ownership: OwnHub, AfterHash: ContentHash(srcs[rel]), AfterExists: true})
		}
	}
	hubPath := filepath.Join(dir, hubFileName)
	if err := writeAtomic(dir, hubFileName, doc); err != nil {
		return fail(fmt.Errorf("write %s: %s", ui.SafeLine(hubPath), safeMsg(err)))
	}
	wr = append(wr, written{base: dir, rel: hubFileName,
		fc: history.FileChange{Path: hubPath, Before: data, After: doc, BeforeExists: true, AfterExists: true}})
	ops = append(ops, Op{Item: "user:" + refs[0].String(), Path: hubPath, Ownership: OwnHub,
		BeforeHash: ContentHash(data), AfterHash: ContentHash(doc), BeforeExists: true, AfterExists: true})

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
			key := "user:" + g.ref.String() + "@" + f.Tool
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
