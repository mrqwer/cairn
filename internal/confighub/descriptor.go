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

	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/ui"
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
	ReadBack        ReadBack `toml:"read_back"`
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
	Probes         [][]string        `toml:"probes"`
	Targets        []Target          `toml:"targets"`
}

var (
	formats    = []string{"markdown", "json", "toml", "dir", "native"}
	ownerships = []string{"file", "block", "entry", "native"}
	envRefs    = []string{"", "native", "wrapper"}
	shapes     = []string{"", "claude-mcp", "codex-mcp", "agy-mcp", "claude-hook", "agy-hook"}
	scopes     = []string{"user", "project"}
)

// LoadDescriptors returns the embedded descriptors, each replaced by tool
// name by <Config>/hub/targets/<tool>.toml when that file is valid. A broken
// file is a Problem and leaves the built-in in place. The result is sorted
// by tool.
func LoadDescriptors(e Env) ([]Descriptor, []Problem) {
	var ps []Problem
	byTool := map[string]Descriptor{}

	ents, err := targetsFS.ReadDir("targets")
	if err != nil {
		return nil, []Problem{{File: "builtin/targets", Msg: err.Error()}}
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
		byTool[d.Tool] = d
	}

	out := make([]Descriptor, 0, len(byTool))
	for _, d := range byTool {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Tool < out[j].Tool })
	return out, ps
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
	for name, tmpl := range d.Bases {
		if !keyRe.MatchString(name) {
			bad("invalid base name %q", name)
		}
		if err := checkTemplate(tmpl, false); err != nil {
			bad("base %q: %v", name, err)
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
		if t.Ownership == "native" && (len(t.Add) == 0 || len(t.Remove) == 0) {
			bad("%s: native target needs add and remove", who)
		}
		if t.Ownership == "native" && t.ReadBack != (ReadBack{}) {
			if _, ok := d.Bases[t.ReadBack.Base]; !ok {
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
