package confighub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/confighub/jsonedit"
	"github.com/mrqwer/cairn/v3/internal/confighub/mdblock"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/knowledge"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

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

// hubHas reports whether the hub declares ref in scope (in any layer).
func (sc *scanner) hubHas(ref Ref, scope string) bool {
	for _, its := range [][]Item{sc.h.Items, sc.h.Replaced} {
		for _, it := range its {
			if it.Ref.String() == ref.String() && it.Scope == scope {
				return true
			}
		}
	}
	return false
}

// projectItem turns the user-layer item of a found in a project location
// into the project override item it is adopted as: declared in
// projects/<id>.toml, its files below projects/<id>/ of the hub.
func (sc *scanner) projectItem(it *Item, is *issues) *Item {
	pid := sc.f.Project
	l := projectLayer(sc.e, Project{ID: pid})
	pit := *it
	pit.Layer, pit.Scope, pit.File = LayerProject, l.scope(), l.label()
	is.hubBody = ""
	if pit.Body != "" && pathTaken(l.Dir, pit.Body) {
		is.hubBody = "projects/" + pid + "/" + pit.Body
	}
	return &pit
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
	scope := "user"
	if f.scope == "project" && it != nil {
		it = sc.projectItem(it, &is)
		scope = it.Scope
	}
	switch {
	case is.managed:
		f.Verdict, f.Detail = VerdictManaged, "cairn already manages it (cairn config status)"
	case is.malformed != "":
		f.Verdict, f.Detail = VerdictMalformed, is.malformed
	case is.secret != "":
		f.Verdict, f.Detail = VerdictSecret, is.secret
	case f.scope == "project" && sc.f.Project == "":
		f.Verdict, f.Detail = VerdictUnsupported, "a project location; adopt it with --project"
	case sc.hubHas(f.ref, scope):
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
func hubPathTaken(h Hub, rel string) bool { return pathTaken(userHubDir(h), rel) }

// pathTaken reports whether rel exists below dir (anything there, or
// anything that cannot be read, counts).
func pathTaken(dir, rel string) bool {
	_, err := fsx.Root{}.ReadDirBeneath(dir, rel)
	if err == nil {
		return true
	}
	_, _, err = fsx.Root{}.ReadFileBeneath(dir, rel, 1)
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
		// Every file, binary ones too: their bytes are checked as text, so
		// a token inside a blob is found before it is copied into the hub.
		for _, n := range sortedKeys(tree) {
			if l := secretLine(tree[n]); l != "" && is.secret == "" {
				is.secret = n + ": " + l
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

// hookID is a scanned Claude hook's item id: the event, then a short hash
// of the event and the element (matcher and handlers), so neither a
// reorder nor an inserted hook changes it.
func hookID(event string, el any) string {
	base := strings.Trim(hookIDRe.ReplaceAllString(strings.ToLower(event), "-"), "-_")
	if len(base) > 50 {
		base = base[:50]
	}
	h := sha256.Sum256([]byte(event + "\x00" + ValueHash(el)))
	return base + "-" + hex.EncodeToString(h[:])[:8]
}

// claudeHooks scans the hooks of Claude's settings.json: one found per
// element of each event's array, named by hookID.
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
		ids := map[string]bool{}
		for _, el := range arr {
			id := hookID(ev, el)
			key := "hooks." + ev + "[" + id + "]"
			where := r.Abs + "#" + key
			if !sc.room(where) {
				return
			}
			if ids[id] {
				sc.skip(where, "the same hook appears twice under this event; only the first is listed")
				continue
			}
			ids[id] = true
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
