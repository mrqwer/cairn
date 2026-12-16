package confighub

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/confighub/mdblock"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// maxImportDepth bounds how deep Claude @path imports are followed when
// drift reads a CLAUDE.md (spec 9).
const maxImportDepth = 5

// DriftReport is cross-tool drift (spec 9), information only: shared
// sections whose rendered copies differ between tools, and per project the
// tools' own context files whose text differs. Diffs are redacted and
// stripped of control characters; warnings say what was not followed.
type DriftReport struct {
	Sections []SectionDrift `json:"sections"`
	Projects []ProjectDrift `json:"projects"`
	Warnings []string       `json:"warnings"`
}

// SectionDrift is one shared section whose copies differ: its item, the
// tools and files holding it, and the diff of each copy against the first.
type SectionDrift struct {
	ID    string   `json:"id"`
	Tools []string `json:"tools"`
	Paths []string `json:"paths"`
	Diff  string   `json:"diff"`
}

// ProjectDrift is a pair of context files of one project: linked (one only
// imports the other: no drift) or differing, with the diff.
type ProjectDrift struct {
	Project string   `json:"project"`
	Files   []string `json:"files"`
	Linked  bool     `json:"linked"`
	Diff    string   `json:"diff"`
}

// Differs reports whether the report holds any drift (a linked pair does
// not count).
func (r DriftReport) Differs() bool {
	if len(r.Sections) > 0 {
		return true
	}
	return slices.ContainsFunc(r.Projects, func(p ProjectDrift) bool { return !p.Linked })
}

// Drift computes cross-tool drift, read only: no lock, no process, nothing
// written (spec 9).
func Drift(ctx context.Context, h Hub) (DriftReport, error) {
	rep := DriftReport{Sections: []SectionDrift{}, Projects: []ProjectDrift{}, Warnings: []string{}}
	p, err := BuildPlan(ctx, h, Filter{NoOrphans: true})
	if err != nil && !errors.Is(err, ErrInventoryCorrupt) {
		return rep, err
	}
	rep.Sections = sectionDrift(p)
	ds, _ := LoadDescriptors(h.Env)
	projects := slices.Clone(h.Env.Projects)
	sort.Slice(projects, func(i, j int) bool { return projects[i].ID < projects[j].ID })
	for _, pr := range projects {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		d := projectDrift(h.Env, ds, pr, &rep.Warnings)
		rep.Projects = append(rep.Projects, d...)
	}
	return rep, nil
}

// labelledDiff is the diff of two texts under the labels a and b,
// redacted and stripped of control characters.
func labelledDiff(a, b string, before, after []byte) string {
	d := history.Diff(history.FileChange{Path: "x", Before: before, After: after, BeforeExists: true, AfterExists: true})
	_, rest, _ := strings.Cut(d, "\n")
	_, rest, _ = strings.Cut(rest, "\n")
	return cleanText("--- " + ui.SafeLine(a) + "\n+++ " + ui.SafeLine(b) + "\n" + rest)
}

var sectionLine = regexp.MustCompile(`^<!-- cairn:section (\S+) -->$`)

// blockSections splits the managed block of a Markdown file into its
// sections: id → text, and the ids in order. ok is false when there is no
// readable block.
func blockSections(data []byte) (map[string][]byte, []string, bool) {
	blk, err := mdblock.Find(Normalize(data))
	if err != nil || !blk.Found {
		return nil, nil, false
	}
	out := map[string][]byte{}
	var order []string
	cur := ""
	for _, l := range strings.SplitAfter(string(blk.Inner), "\n") {
		if m := sectionLine.FindStringSubmatch(strings.TrimRight(l, "\n")); m != nil {
			cur = m[1]
			if _, dup := out[cur]; dup {
				return nil, nil, false
			}
			out[cur] = nil
			order = append(order, cur)
			continue
		}
		if cur == "" {
			if strings.TrimSpace(l) != "" {
				return nil, nil, false
			}
			continue
		}
		out[cur] = append(out[cur], l...)
	}
	return out, order, true
}

// sectionDrift compares each context section's copies in the tools' block
// files (one copy per file).
func sectionDrift(p Plan) []SectionDrift {
	type cp struct {
		tool, path string
		text       []byte
	}
	copies := map[string][]cp{}
	var ids []string
	seen := map[string]bool{}
	for _, s := range p.Steps {
		if s.Item.Ref.Kind != KindContext || s.Rendering.Ownership != "block" || !s.Current.Exists {
			continue
		}
		ref := s.Item.Ref.String()
		if k := ref + "\x00" + s.Rendering.Path; seen[k] {
			continue
		} else {
			seen[k] = true
		}
		secs, _, ok := blockSections(s.Current.Data)
		if !ok {
			continue
		}
		text, ok := secs[s.Item.Ref.ID]
		if !ok {
			continue
		}
		if _, ok := copies[ref]; !ok {
			ids = append(ids, ref)
		}
		copies[ref] = append(copies[ref], cp{s.Rendering.Tool, s.Rendering.Path, text})
	}
	sort.Strings(ids)
	out := []SectionDrift{}
	for _, id := range ids {
		cs := copies[id]
		if len(cs) < 2 {
			continue
		}
		sort.Slice(cs, func(i, j int) bool { return cs[i].tool+cs[i].path < cs[j].tool+cs[j].path })
		var diffs []string
		for _, c := range cs[1:] {
			if !bytes.Equal(textBody(c.text), textBody(cs[0].text)) {
				diffs = append(diffs, labelledDiff(cs[0].tool+" "+cs[0].path, c.tool+" "+c.path, textBody(cs[0].text), textBody(c.text)))
			}
		}
		if len(diffs) == 0 {
			continue
		}
		sd := SectionDrift{ID: cleanLine(id), Diff: strings.Join(diffs, "")}
		for _, c := range cs {
			sd.Tools = append(sd.Tools, cleanLine(c.tool))
			sd.Paths = append(sd.Paths, ui.SafeLine(c.path))
		}
		sd.Tools = slices.Compact(sd.Tools)
		out = append(out, sd)
	}
	return out
}

// ctxFile is one context file of a project and the tools that read it.
type ctxFile struct {
	tools     []string
	base, rel string
	abs       string
	raw       []byte // outside cairn's block
	text      []byte // with Claude's imports expanded
	imports   []string
	onlyImp   bool
}

// projectDrift compares the context files the tools read in one project.
func projectDrift(e Env, ds []Descriptor, pr Project, warns *[]string) []ProjectDrift {
	byAbs := map[string]*ctxFile{}
	var files []*ctxFile
	for _, d := range ds {
		for _, t := range d.Targets {
			if t.Kind != KindContext || t.Scope != "project" || t.Format != "markdown" {
				continue
			}
			r, err := Resolve(e, d, t, Item{Ref: Ref{Kind: KindContext, ID: placeholderID}}, pr.ID)
			if err != nil {
				continue
			}
			if f, ok := byAbs[r.Abs]; ok {
				f.tools = append(f.tools, d.Tool)
				continue
			}
			f := &ctxFile{tools: []string{d.Tool}, base: r.Base, rel: r.Rel, abs: r.Abs}
			byAbs[r.Abs] = f
			files = append(files, f)
		}
	}
	var present []*ctxFile
	for _, f := range files {
		data, _, err := fsx.Root{}.ReadFileBeneath(f.base, f.rel, maxConfigFile)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				*warns = append(*warns, cleanLine(f.abs+": not compared: "+readReason(err)))
			}
			continue
		}
		norm := Normalize(data)
		if blk, err := mdblock.Find(norm); err == nil && blk.Found {
			norm = append(append([]byte(nil), norm[:blk.Start]...), norm[blk.End:]...)
		}
		f.raw = norm
		f.imports, f.onlyImp = importsOf(norm)
		f.text = norm
		if slices.Contains(f.tools, "claude") {
			im := importer{e: e, root: f.base, warns: warns}
			f.text = im.expand(f.abs, norm, []string{f.abs})
		}
		present = append(present, f)
	}
	sort.Slice(present, func(i, j int) bool { return present[i].abs < present[j].abs })
	var out []ProjectDrift
	for i := 0; i < len(present); i++ {
		for j := i + 1; j < len(present); j++ {
			a, b := present[i], present[j]
			d := ProjectDrift{Project: cleanLine(pr.ID), Files: []string{ui.SafeLine(a.abs), ui.SafeLine(b.abs)}}
			if a.linksTo(b) || b.linksTo(a) {
				d.Linked = true
				out = append(out, d)
				continue
			}
			ta, tb := textBody(a.text), textBody(b.text)
			if bytes.Equal(ta, tb) {
				continue
			}
			d.Diff = labelledDiff(a.abs, b.abs, ta, tb)
			out = append(out, d)
		}
	}
	return out
}

func readReason(err error) string {
	switch {
	case errors.Is(err, fsx.ErrSymlink):
		return "symlinked; not followed"
	case errors.Is(err, fsx.ErrTooLarge):
		return "larger than 8 MiB"
	}
	return safeMsg(err)
}

// linksTo reports whether f only imports other (a CLAUDE.md that is
// @AGENTS.md): the two are one text, not drift.
func (f *ctxFile) linksTo(other *ctxFile) bool {
	if !f.onlyImp || !slices.Contains(f.tools, "claude") {
		return false
	}
	for _, im := range f.imports {
		if resolveImport(filepath.Dir(f.abs), im, "") == other.abs {
			return true
		}
	}
	return false
}

// importLine is a Claude import on a line of its own: @path.
var importLine = regexp.MustCompile(`^@(\S+)$`)

// importsOf lists the import lines of a Markdown text outside code fences
// and reports whether it holds nothing else.
func importsOf(text []byte) (imports []string, only bool) {
	only = true
	fence := ""
	for _, l := range strings.Split(string(text), "\n") {
		t := strings.TrimSpace(l)
		if f := fenceOf(t); f != "" {
			switch {
			case fence == "":
				fence = f
			case strings.HasPrefix(t, fence):
				fence = ""
			}
			only = false
			continue
		}
		if fence != "" {
			if t != "" {
				only = false
			}
			continue
		}
		if m := importLine.FindStringSubmatch(t); m != nil {
			imports = append(imports, m[1])
			continue
		}
		if t != "" {
			only = false
		}
	}
	return imports, only && len(imports) > 0
}

func fenceOf(t string) string {
	for _, f := range []string{"```", "~~~"} {
		if strings.HasPrefix(t, f) {
			return f
		}
	}
	return ""
}

// resolveImport is the absolute path of an import written in a file of
// dir ("~/" is home).
func resolveImport(dir, p, home string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home == "" {
			return ""
		}
		return filepath.Join(home, rest)
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(dir, p)
}

// importer expands Claude @path imports for reading (never written):
// depth at most maxImportDepth, only below the project root or the home and
// never inside a secrets directory (spec 14), no symlink followed; a file
// is expanded every time it is imported, except inside itself (a cycle).
// What it cannot follow stays as the import line and is warned about.
type importer struct {
	e     Env
	root  string
	warns *[]string
}

func (im importer) warn(msg string) {
	msg = cleanLine(msg)
	if !slices.Contains(*im.warns, msg) {
		*im.warns = append(*im.warns, msg)
	}
}

// expand expands the imports of text, the content of the last file of
// stack (the chain of files that imported it).
func (im importer) expand(file string, text []byte, stack []string) []byte {
	var b bytes.Buffer
	fence := ""
	lines := strings.SplitAfter(string(text), "\n")
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if f := fenceOf(t); f != "" {
			if fence == "" {
				fence = f
			} else if strings.HasPrefix(t, fence) {
				fence = ""
			}
		}
		m := importLine.FindStringSubmatch(t)
		if fence != "" || m == nil {
			b.WriteString(l)
			continue
		}
		got, ok := im.read(file, m[1], stack)
		if !ok {
			b.WriteString(l)
			continue
		}
		b.Write(textBody(im.expand(got.abs, got.data, append(slices.Clip(stack), got.abs))))
	}
	return b.Bytes()
}

type imported struct {
	abs  string
	data []byte
}

func (im importer) read(file, p string, stack []string) (imported, bool) {
	home := im.e.XDG.Home
	if hs := forms(home); len(hs) > 1 {
		home = hs[1]
	}
	abs := resolveImport(filepath.Dir(file), p, home)
	var base string
	switch {
	case abs == "":
		return imported{}, false
	case within(abs, im.root):
		base = im.root
	case home != "" && within(abs, home):
		base = home
	default:
		im.warn(fmt.Sprintf("%s: import %s is outside the project and the home; not followed", file, p))
		return imported{}, false
	}
	if err := checkSecrets(im.e, abs); err != nil {
		im.warn(fmt.Sprintf("%s: import %s is inside a secrets directory; not followed", file, p))
		return imported{}, false
	}
	if len(stack) > maxImportDepth {
		im.warn(fmt.Sprintf("%s: imports deeper than %d levels are not followed (@%s)", file, maxImportDepth, p))
		return imported{}, false
	}
	if slices.Contains(stack, abs) {
		im.warn(fmt.Sprintf("%s: import %s is a cycle; not followed", file, p))
		return imported{}, false
	}
	rel, err := filepath.Rel(base, abs)
	if err != nil {
		return imported{}, false
	}
	data, _, err := fsx.Root{}.ReadFileBeneath(base, rel, maxConfigFile)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			im.warn(fmt.Sprintf("%s: import %s not followed: %s", file, p, readReason(err)))
		}
		return imported{}, false
	}
	return imported{abs: abs, data: Normalize(data)}, true
}
