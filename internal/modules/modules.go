// Package modules decides which optional modules are on (spec v3 §4.2).
// A module is on when [modules] sets it true, off when it sets it false,
// and, when unset, on only if its own state already exists: so a setup
// that uses a module keeps it with zero steps and a fresh home sees none.
// Modules gate what doctor runs and what help and the palette list; their
// commands keep working when off.
package modules

import (
	"path/filepath"
	"runtime"
	"slices"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/plan"
	"github.com/mrqwer/cairn/v3/internal/xdg"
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

// State is one module's state: How is "set" ([modules]), "detected" or
// "kept from v2" (an upgraded home, see Baseline).
type State struct {
	On  bool
	How string
}

// Set is every module's state; a missing (or nil) entry is off.
type Set map[string]State

// On reports whether module name is on.
func (s Set) On(name string) bool { return s[name].On }

// All is every module on (How "set"): for callers that must show
// everything, such as tests of the full surface.
func All() Set {
	s := Set{}
	for _, n := range Names {
		s[n] = State{On: true, How: "set"}
	}
	return s
}

// Baselines (the upgrade stamp, BaselineFile): a home that had cairn
// state before modules existed keeps the modules v2 always showed.
const (
	BaselineV2    = "v2"
	BaselineFresh = "fresh"
	// BaselineFile is the stamp in the state dir, written once.
	BaselineFile = "modules-baseline.json"
)

// keptFromV2 are the modules v2 showed unconditionally (notes keeps its
// own signal, servers is new).
var keptFromV2 = []string{Host, Hub, Knowledge, Nvim}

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
	// Baseline is BaselineV2 for a home upgraded from v2, else fresh.
	Baseline string
	// GOOS is the OS ("" runtime.GOOS): host is linux-only.
	GOOS string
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
		switch v, ok := set[n]; {
		case ok:
			s[n] = State{On: v, How: "set"}
		case found[n]:
			s[n] = State{On: true, How: "detected"}
		case p.Baseline == BaselineV2 && slices.Contains(keptFromV2, n):
			s[n] = State{On: true, How: "kept from v2"}
		}
	}
	goos := p.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos != "linux" {
		delete(s, Host) // §9.1: host is linux-only
	}
	return s
}
