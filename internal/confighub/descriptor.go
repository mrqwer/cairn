package confighub

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/pelletier/go-toml/v2"
)

//go:embed targets/*.toml
var targetsFS embed.FS

// Target maps one (kind, scope) of one tool to a path, format and ownership.
// Base names an entry of Descriptor.Bases; Path and Key may use {id}.
type Target struct {
	Kind            string   `toml:"kind"`
	Scope           string   `toml:"scope"`
	Base            string   `toml:"base"`
	Path            string   `toml:"path"`
	Key             string   `toml:"key"`
	Format          string   `toml:"format"`
	Ownership       string   `toml:"ownership"`
	RewrittenByTool bool     `toml:"rewritten_by_tool"`
	ContextMaxBytes int      `toml:"context_max_bytes"`
	Enabled         bool     `toml:"enabled"`
	EnvRefs         string   `toml:"env_refs"`
	Shape           string   `toml:"shape"`
	SharedWith      []string `toml:"shared_with"`
	Add             []string `toml:"add"`
	Remove          []string `toml:"remove"`
	// Enable, when set, runs after Add (a plugin: install, then enable).
	Enable   []string `toml:"enable"`
	ReadBack ReadBack `toml:"read_back"`
}

// ReadBack names the file and key a native command's effect is read from.
type ReadBack struct {
	Base string `toml:"base"`
	Path string `toml:"path"`
	Key  string `toml:"key"`
}

// Descriptor describes where one tool keeps what. A target that is not
// Enabled is not planned or written.
type Descriptor struct {
	Tool           string            `toml:"tool"`
	Binary         string            `toml:"binary"`
	VersionCheck   []string          `toml:"version_check"`
	MinVersion     string            `toml:"min_version"`
	TestedVersions []string          `toml:"tested_versions"`
	Bases          map[string]string `toml:"bases"`
	ExecKeys       []string          `toml:"exec_keys"`
	// ReservedKeys are top-level keys of the tool's settings file that a
	// setting must not write: the tool's own approvals and state (spec 3).
	ReservedKeys []string   `toml:"reserved_keys"`
	Probes       [][]string `toml:"probes"`
	Targets      []Target   `toml:"targets"`
}

var (
	formats    = []string{"markdown", "json", "toml", "dir", "native", "raw"}
	ownerships = []string{"file", "block", "entry", "native"}
	envRefs    = []string{"", "native", "wrapper"}
	shapes     = []string{"", "claude-mcp", "codex-mcp", "agy-mcp", "claude-hook", "agy-hook", "claude-rule"}
	scopes     = []string{"user", "project"}
)

// LoadDescriptors returns the embedded descriptors, each replaced by tool
// name by <Config>/hub/targets/<tool>.toml when that file is valid. A broken
// file is a Problem and leaves the built-in in place. The result is sorted
// by tool.
func LoadDescriptors(e Env) ([]Descriptor, []Problem) {
	ds, ps, _ := LoadDescriptorsNotes(e)
	return ds, ps
}

// LoadDescriptorsNotes is LoadDescriptors plus the override notes.
func LoadDescriptorsNotes(e Env) ([]Descriptor, []Problem, []OverrideNote) {
	var ps []Problem
	var notes []OverrideNote
	byTool := map[string]Descriptor{}

	ents, err := targetsFS.ReadDir("targets")
	if err != nil {
		return nil, []Problem{problem("builtin/targets", 0, err.Error())}, nil
	}
	for _, ent := range ents {
		file := "builtin/" + ent.Name()
		data, err := targetsFS.ReadFile("targets/" + ent.Name())
		if err != nil {
			ps = append(ps, problem(file, 0, err.Error()))
			continue
		}
		d, dps := parseDescriptor(file, data, strings.TrimSuffix(ent.Name(), ".toml"))
		ps = append(ps, dps...)
		if hasError(dps) {
			continue
		}
		byTool[d.Tool] = d
	}

	hub := filepath.Join(e.XDG.Config, hubDirName)
	dir := filepath.Join(hub, "targets")
	files, err := fsx.Root{}.ReadDirBeneath(hub, "targets")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		ps = append(ps, problem(dir, 0, "cannot list descriptors: "+err.Error()))
	}
	for _, ent := range files {
		name := ent.Name()
		if !strings.HasSuffix(name, ".toml") || fsx.CleanRel(name) != nil {
			continue
		}
		file := filepath.Join(dir, name)
		data, _, err := fsx.Root{}.ReadFileBeneath(hub, "targets/"+name, maxHubFile)
		if err != nil {
			ps = append(ps, problem(file, 0, "cannot read descriptor: "+err.Error()))
			continue
		}
		d, dps := parseDescriptor(file, data, strings.TrimSuffix(name, ".toml"))
		ps = append(ps, dps...)
		if hasError(dps) {
			continue
		}
		old := byTool[d.Tool]
		notes = append(notes, overrideNotes(old, d, file)...)
		// The built-in exec_keys and reserved_keys are a minimum: an
		// override (it lives in the same synced tree as hub.toml) can add
		// keys that need approval or must not be written, never remove one.
		d.ExecKeys = unionKeys(old.ExecKeys, d.ExecKeys)
		d.ReservedKeys = unionKeys(old.ReservedKeys, d.ReservedKeys)
		byTool[d.Tool] = d
	}

	out := make([]Descriptor, 0, len(byTool))
	for _, d := range byTool {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tool < out[j].Tool })
	sort.Slice(notes, func(i, j int) bool { return notes[i].Tool+notes[i].Msg < notes[j].Tool+notes[j].Msg })
	return out, ps, notes
}

// KnownTools reports whether a tool has a descriptor.
func KnownTools(ds []Descriptor) func(string) bool {
	set := map[string]bool{}
	for _, d := range ds {
		set[d.Tool] = true
	}
	return func(t string) bool { return set[t] }
}

const hubDirName = "hub"

func problem(file string, line int, msg string) Problem {
	return Problem{File: ui.SafeLine(file), Line: line, Msg: ui.SafeLine(msg)}
}

func hasError(ps []Problem) bool {
	for _, p := range ps {
		if !p.Warn {
			return true
		}
	}
	return false
}

// parseDescriptor decodes strictly and validates one descriptor file. want is
// the tool name the file name promises.
func parseDescriptor(file string, data []byte, want string) (Descriptor, []Problem) {
	var d Descriptor
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		line := 0
		var de *toml.DecodeError
		var sm *toml.StrictMissingError
		switch {
		case errors.As(err, &de):
			line, _ = de.Position()
		case errors.As(err, &sm) && len(sm.Errors) > 0:
			line, _ = sm.Errors[0].Position()
		}
		msg := err.Error()
		if i := strings.IndexByte(msg, '\n'); i >= 0 {
			msg = msg[:i]
		}
		return Descriptor{}, []Problem{problem(file, line, msg)}
	}
	var ps []Problem
	bad := func(format string, a ...any) { ps = append(ps, problem(file, 0, fmt.Sprintf(format, a...))) }

	switch {
	case !toolRe.MatchString(d.Tool):
		bad("invalid tool name %q", d.Tool)
	case d.Tool != want:
		bad("tool %q does not match file name %q", d.Tool, want)
	}
	if d.Binary == "" || strings.ContainsAny(d.Binary, "/\\") || hasCtl(d.Binary) {
		bad("binary %q must be a bare command name", d.Binary)
	}
	if err := checkArgv(d.VersionCheck, false); err != nil {
		bad("version_check: %v", err)
	}
	for i, p := range d.Probes {
		if err := checkArgv(p, true); err != nil {
			bad("probes[%d]: %v", i, err)
		}
	}
	for name, tmpl := range d.Bases {
		if !keyRe.MatchString(name) {
			bad("invalid base name %q", name)
		}
		if err := checkTemplate(tmpl, false); err != nil {
			bad("base %q: %v", name, err)
		}
	}
	for _, k := range d.ReservedKeys {
		if !keyRe.MatchString(k) {
			bad("invalid reserved key %q", k)
		}
	}
	seen := map[string]bool{}
	for i, t := range d.Targets {
		who := fmt.Sprintf("target %d (%s/%s)", i+1, t.Kind, t.Scope)
		if !slices.Contains(kinds, t.Kind) {
			bad("%s: unknown kind", who)
		}
		if !slices.Contains(scopes, t.Scope) {
			bad("%s: scope must be user or project", who)
		}
		if k := t.Kind + "/" + t.Scope; seen[k] {
			bad("%s: duplicate target", who)
		} else {
			seen[k] = true
		}
		if _, ok := d.Bases[t.Base]; !ok {
			bad("%s: unknown base %q", who, t.Base)
		}
		if err := checkRel(t.Path); err != nil {
			bad("%s: path: %v", who, err)
		}
		if err := checkTemplate(t.Key, true); err != nil {
			bad("%s: key: %v", who, err)
		}
		if !slices.Contains(formats, t.Format) {
			bad("%s: unknown format %q", who, t.Format)
		}
		if !slices.Contains(ownerships, t.Ownership) {
			bad("%s: unknown ownership %q", who, t.Ownership)
		}
		if !slices.Contains(envRefs, t.EnvRefs) {
			bad("%s: unknown env_refs %q", who, t.EnvRefs)
		}
		if !slices.Contains(shapes, t.Shape) {
			bad("%s: unknown shape %q", who, t.Shape)
		}
		if (t.Format == "native") != (t.Ownership == "native") {
			bad("%s: format and ownership are native together", who)
		}
		if t.Ownership == "native" {
			if err := checkArgv(t.Add, true); err != nil {
				bad("%s: add: %v", who, err)
			}
			if err := checkArgv(t.Remove, true); err != nil {
				bad("%s: remove: %v", who, err)
			}
			if err := checkArgv(t.Enable, false); err != nil {
				bad("%s: enable: %v", who, err)
			}
			for _, a := range append(append(slices.Clone(t.Add), t.Remove...), t.Enable...) {
				if err := checkNativeArg(a); err != nil {
					bad("%s: %v", who, err)
				}
			}
			if t.ReadBack.Base == "" || t.ReadBack.Path == "" {
				bad("%s: native target needs read_back base and path", who)
			} else if _, ok := d.Bases[t.ReadBack.Base]; !ok {
				bad("%s: read_back: unknown base %q", who, t.ReadBack.Base)
			}
			if err := checkRel(t.ReadBack.Path); err != nil {
				bad("%s: read_back path: %v", who, err)
			}
		}
		if t.ContextMaxBytes < 0 {
			bad("%s: negative context_max_bytes", who)
		}
	}
	return d, ps
}

// checkNativeArg allows only {id}, {json} and {scope} in a native argv
// template.
func checkNativeArg(a string) error {
	rest := strings.NewReplacer("{id}", "", "{json}", "", "{scope}", "").Replace(a)
	if strings.ContainsAny(rest, "{}") {
		return fmt.Errorf("native argument %q: only {id}, {json} and {scope} are expanded", ui.SafeLine(a))
	}
	return nil
}

func hasCtl(s string) bool {
	for _, c := range []byte(s) {
		if c < 0x20 || c == 0x7f {
			return true
		}
	}
	return false
}

// checkArgv validates an argv list: no empty or control-character element.
func checkArgv(a []string, required bool) error {
	if required && len(a) == 0 {
		return errors.New("must not be empty")
	}
	for _, s := range a {
		if s == "" || hasCtl(s) {
			return errors.New("empty or unsafe argument")
		}
	}
	return nil
}

// DisabledNote is the plan and status text of a target that is not enabled:
// it is listed, never silently dropped.
const DisabledNote = "unsupported: not verified on this install, run cairn config doctor"

// OverrideNote records a user descriptor that loosens a built-in: it enables
// a target the built-in ships disabled, or drops exec_keys. Doctor prints it.
type OverrideNote struct{ Tool, File, Msg string }

// checkRel validates a relative path template: {id} stands for a safe name.
func checkRel(p string) error {
	if err := checkTemplate(p, true); err != nil {
		return err
	}
	if err := fsx.CleanRel(strings.ReplaceAll(p, "{id}", "x")); err != nil {
		return errors.New(ui.SafeLine(err.Error()))
	}
	return nil
}

// checkTemplate fails on unknown or unbalanced template variables.
func checkTemplate(s string, allowID bool) error {
	_, err := expand(s, func(name string) (string, bool) {
		switch name {
		case "home", "repo", "cairn_config":
			return "/x", !allowID
		case "id":
			return "x", allowID
		}
		return "", false
	}, func(string) string { return "" })
	return err
}

// overrideNotes compares a user descriptor with the one it replaces.
func overrideNotes(old, nw Descriptor, file string) []OverrideNote {
	if old.Tool == "" {
		return nil
	}
	var out []OverrideNote
	add := func(msg string) {
		out = append(out, OverrideNote{Tool: nw.Tool, File: ui.SafeLine(file), Msg: ui.SafeLine(msg)})
	}
	add("replaces the built-in " + nw.Tool + " descriptor (paths, shapes and commands come from this file; executable items it changes need a new approval)")
	for _, t := range nw.Targets {
		if !t.Enabled {
			continue
		}
		for _, o := range old.Targets {
			if o.Kind == t.Kind && o.Scope == t.Scope && !o.Enabled {
				add(fmt.Sprintf("enables %s/%s, which the built-in descriptor ships disabled (unverified)", t.Kind, t.Scope))
			}
		}
	}
	for _, k := range old.ExecKeys {
		if !slices.Contains(nw.ExecKeys, k) {
			add(fmt.Sprintf("drops exec key %s from exec_keys; kept (the built-in exec_keys are a minimum)", k))
		}
	}
	return out
}

// unionKeys is base plus the keys of extra it lacks, in order.
func unionKeys(base, extra []string) []string {
	out := slices.Clone(base)
	for _, k := range extra {
		if !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// firstSegment is the top-level key of a dotted key template
// ("mcp_servers.{id}" → "mcp_servers"; "" for "{id}").
func firstSegment(key string) string {
	seg, _, _ := strings.Cut(key, ".")
	if strings.ContainsAny(seg, "{[") {
		return ""
	}
	return seg
}

// ReservedSettings maps, per tool, the top-level keys of its settings file
// that a setting item must not write to why: a key another target of the
// tool owns in that same file (Claude hooks, Codex mcp_servers, a plugin
// read-back key) belongs to that item kind, and a reserved_keys entry is
// the tool's own approval or state. A setting there would bypass the trust
// those kinds need and own the same bytes twice.
func ReservedSettings(ds []Descriptor) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, d := range ds {
		m := map[string]string{}
		for _, st := range d.Targets {
			if st.Kind != KindSetting {
				continue
			}
			for _, o := range d.Targets {
				base, path, key := o.Base, o.Path, o.Key
				if o.Ownership == "native" {
					base, path, key = o.ReadBack.Base, o.ReadBack.Path, o.ReadBack.Key
				}
				if o.Kind == KindSetting || base != st.Base || path != st.Path {
					continue
				}
				if seg := firstSegment(key); seg != "" {
					m[seg] = fmt.Sprintf("it belongs to the %s kind; declare %s items instead", o.Kind, kindTemplate(o.Kind, d.Tool))
				}
			}
		}
		for _, k := range d.ReservedKeys {
			m[k] = d.Tool + "'s own approval or state, which cairn never writes"
		}
		if len(m) > 0 {
			out[d.Tool] = m
		}
	}
	return out
}

func kindTemplate(kind, tool string) string {
	if IsPerTool(kind) {
		return "[" + kind + "." + tool + ".<id>]"
	}
	return "[" + kind + ".<id>]"
}
