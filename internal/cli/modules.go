package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/agents/account"
	"github.com/mrqwer/cairn/internal/modules"
	"github.com/mrqwer/cairn/internal/workspace"
	"github.com/mrqwer/cairn/internal/xdg"
)

// goos is the OS (a seam): the host module is linux-only (spec v3 §9.1).
var goos = runtime.GOOS

// errHostLinuxOnly refuses a host command off linux.
var errHostLinuxOnly = errors.New("the host module (sleep, disk, backups, WIP) is linux-only")

// linuxOnly refuses cmd when it belongs to the host module and this is not
// linux.
func linuxOnly(cmd *cobra.Command) error {
	for c := cmd; c != nil; c = c.Parent() {
		if c.Annotations[annModule] == modules.Host && goos != "linux" {
			return errHostLinuxOnly
		}
	}
	return nil
}

// stampBaseline writes the upgrade stamp (modules.BaselineFile) once; root
// PersistentPreRunE runs it before any command writes. A seam: tests that
// run with the real environment must not write there.
var stampBaseline = writeBaseline

// writeBaseline creates the stamp when it is missing: "v2" when cairn state
// from before modules exists (history, a project file, the accounts
// registry), else "fresh". It is created exclusively and atomically, so a
// race or a crash leaves no stamp or a whole one; any error is ignored
// (the next run tries again, and baseline reads the same signals). A
// damaged stamp is moved aside (BaselineFile + ".damaged", which doctor
// reports) and rewritten "fresh": what it said is unknown, and unknown
// never turns a module on.
func writeBaseline() {
	dirs, err := stateDirs()
	if err != nil {
		return
	}
	p := filepath.Join(dirs.State, modules.BaselineFile)
	from := ""
	if wsRoot.Exists(p) {
		if _, ok := readBaseline(p); ok {
			return
		}
		if err := os.Rename(p, p+damagedSuffix); err != nil {
			return
		}
		from = modules.BaselineFresh
	} else {
		from = baseline(dirs)
	}
	b, _ := json.Marshal(struct {
		From string `json:"from"`
	}{from})
	if err := os.MkdirAll(dirs.State, 0o700); err != nil {
		return
	}
	_ = wsRoot.CreateExclusiveBeneath(dirs.State, modules.BaselineFile, append(b, '\n'), 0o600)
}

// damagedSuffix marks a state file cairn could not read and moved aside.
const damagedSuffix = ".damaged"

// readBaseline is the stamp's value; ok false when it is missing or
// damaged (not JSON, or no value).
func readBaseline(p string) (string, bool) {
	var v struct {
		From string `json:"from"`
	}
	b, err := os.ReadFile(p)
	if err != nil || json.Unmarshal(b, &v) != nil || v.From == "" {
		return "", false
	}
	return v.From, true
}

// earlierState is the baseline the current files imply.
func earlierState(dirs xdg.Dirs) string {
	projects, _ := filepath.Glob(filepath.Join(dirs.Config, "projects", "*.toml"))
	if len(projects) > 0 || wsRoot.Exists(filepath.Join(dirs.State, "history.jsonl")) ||
		wsRoot.Exists(account.RegistryPath(dirs)) {
		return modules.BaselineV2
	}
	return modules.BaselineFresh
}

// baseline is the stamp's value. A stamp that is there but damaged, or
// one moved aside as damaged, is "fresh" (unknown never turns a module
// on); with neither, what the files imply now.
func baseline(dirs xdg.Dirs) string {
	p := filepath.Join(dirs.State, modules.BaselineFile)
	if v, ok := readBaseline(p); ok {
		return v
	}
	if wsRoot.Exists(p) || wsRoot.Exists(p+damagedSuffix) {
		return modules.BaselineFresh
	}
	return earlierState(dirs)
}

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
		KnowledgeRoot: kroot, ProjectNote: note, Registry: e.RegistryPath(), Baseline: baseline(dirs), GOOS: goos,
	})
}
