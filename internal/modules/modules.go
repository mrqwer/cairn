// Package modules decides which optional modules are on (spec v3 §4.2).
// A module is on when [modules] sets it true, off when it sets it false,
// and, when unset, on only if its own state already exists: so a setup
// that uses a module keeps it with zero steps and a fresh home sees none.
// Modules gate what doctor runs and what help and the palette list; their
// commands keep working when off.
package modules

import (
	"fmt"
	"path/filepath"

	"github.com/mrqwer/cairn/internal/config"
	"github.com/mrqwer/cairn/internal/plan"
	"github.com/mrqwer/cairn/internal/xdg"
)

// The optional modules.
const (
	Host      = "host"
	Notes     = "notes"
	Hub       = "hub"
	Knowledge = "knowledge"
	Servers   = "servers"
	Nvim      = "nvim"
)

// Names are the modules in display order.
var Names = config.ModuleNames

// State is one module's state: How is "set" ([modules]) or "detected".
type State struct {
	On  bool
	How string
}

// Set is every module's state. A nil Set has every module on (callers
// that never resolved modules, such as tests, show everything).
type Set map[string]State

// On reports whether module name is on.
func (s Set) On(name string) bool { return s == nil || s[name].On }

// Lines are "module <name>: on (<how>)" for each module that is on, in
// Names order (cairn doctor --all).
func (s Set) Lines() []string {
	var out []string
	for _, n := range Names {
		if st := s[n]; st.On {
			out = append(out, fmt.Sprintf("module %s: on (%s)", n, st.How))
		}
	}
	return out
}

// Probe is what detection reads: Exists answers for the user's paths,
// SysExists (nil: Exists) for the system's; the rest come from the loaded
// config and projects.
type Probe struct {
	Dirs      xdg.Dirs
	Exists    func(path string) bool
	SysExists func(path string) bool
	// KnowledgeRoot is knowledge.root as configured ("" unset).
	KnowledgeRoot string
	// ProjectNote: a declared project sets note.
	ProjectNote bool
	// Registry is the DevLog project registry the home reads.
	Registry string
}

// Detect resolves every module from set ([modules]) and p.
func Detect(set map[string]bool, p Probe) Set {
	exists := func(paths ...string) bool {
		for _, q := range paths {
			if p.Exists(q) {
				return true
			}
		}
		return false
	}
	sys := p.SysExists
	if sys == nil {
		sys = p.Exists
	}
	found := map[string]bool{
		// A host apply (either side) or a sleep-check leaves its state.
		Host:      sys("/etc/cairn") || sys(plan.SysStateDir) || exists(filepath.Join(p.Dirs.State, "host")),
		Notes:     p.ProjectNote || (p.Registry != "" && exists(p.Registry)),
		Hub:       exists(filepath.Join(p.Dirs.Config, "hub")),
		Knowledge: p.KnowledgeRoot != "" || exists(filepath.Join(p.Dirs.Data, "knowledge"), filepath.Join(p.Dirs.State, "records")),
		// Servers are configured by [servers.*], which comes with the module.
		Servers: false,
		Nvim:    exists(filepath.Join(p.Dirs.Data, "nvim")),
	}
	s := Set{}
	for _, n := range Names {
		if v, ok := set[n]; ok {
			s[n] = State{On: v, How: "set"}
		} else if found[n] {
			s[n] = State{On: true, How: "detected"}
		}
	}
	return s
}
