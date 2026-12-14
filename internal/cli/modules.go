package cli

import (
	"os"
	"slices"

	"github.com/mrqwer/cairn/internal/modules"
	"github.com/mrqwer/cairn/internal/workspace"
	"github.com/mrqwer/cairn/internal/xdg"
)

// moduleSet resolves the optional modules (spec v3 §4.2) for what doctor
// runs and what help and the palette list. It is read lazily, only by
// those, so hooks and the status line never pay for it. A seam for tests.
var moduleSet = detectModules

// detectModules is [modules] from the config, else each module's own
// state on disk. An unreadable config counts as no [modules] table (doctor
// reports it); without a home nothing is on.
func detectModules() modules.Set {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return modules.Set{}
	}
	var set map[string]bool
	kroot := ""
	if cfg, _, err := loadConfig(); err == nil {
		set, kroot = cfg.Modules, cfg.Knowledge.Root
	}
	e := envFor(dirs)
	note := false
	if ws, err := loadWorkspace(); err == nil {
		note = slices.ContainsFunc(ws.Projects, func(p workspace.Project) bool { return p.Note != "" })
	}
	return modules.Detect(set, modules.Probe{
		Dirs: dirs, Exists: wsRoot.Exists, SysExists: sysRoot.Exists,
		KnowledgeRoot: kroot, ProjectNote: note, Registry: e.RegistryPath(),
	})
}
