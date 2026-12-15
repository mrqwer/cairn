package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/agents/account"
	"github.com/mrqwer/cairn/internal/host"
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
// (the next run tries again, and baseline reads the same signals).
func writeBaseline() {
	dirs, err := stateDirs()
	if err != nil || wsRoot.Exists(filepath.Join(dirs.State, modules.BaselineFile)) {
		return
	}
	// A fresh home also records its tmux server now, while nothing shows
	// earlier use (firstRunSocket): a project added next does not move it.
	st := stampFile{From: earlierState(dirs)}
	if st.From == modules.BaselineFresh {
		st.Socket = freshSocket(st, dirs)
	}
	b, _ := json.Marshal(st)
	if err := os.MkdirAll(dirs.State, 0o700); err != nil {
		return
	}
	_ = wsRoot.CreateExclusiveBeneath(dirs.State, modules.BaselineFile, append(b, '\n'), 0o600)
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

// baseline is the stamp's value; without a readable stamp, what the files
// imply now.
func baseline(dirs xdg.Dirs) string {
	var v struct {
		From string `json:"from"`
	}
	if b, err := os.ReadFile(filepath.Join(dirs.State, modules.BaselineFile)); err == nil && json.Unmarshal(b, &v) == nil && v.From != "" {
		return v.From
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

// cairnSocket is the tmux server cairn uses outside tmux on a home that
// did not ask for the default one (spec v3 §9.2): tmux -L cairn.
const cairnSocket = "cairn"

// outsideTmuxSocket is the tmux server of a command run outside tmux with
// no --socket or $CAIRN_TMUX_SOCKET (a seam). cairn never starts sessions
// on the default server unasked, so a fresh home gets socket cairn; a
// home upgraded from v2 (its sessions and cairn-up.service live on the
// default server) or one with the host module (its tmux service starts
// the default server) keeps "" as before.
var outsideTmuxSocket = firstRunSocket

// Values of the stamp's socket field: the decision, once made, holds (a
// module turned on later must not move a home's sessions).
const (
	stampSocketDefault = "default"
	stampSocketCairn   = cairnSocket
)

// firstRunSocket decides once per home: a v2 home is never asked (it keeps
// the default server and its stamp is left as it is); a fresh one records
// the choice in the stamp the first time, so module detection runs once.
func firstRunSocket() string {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return ""
	}
	st := readStamp(dirs)
	if st.From == modules.BaselineV2 || st.From == "" && earlierState(dirs) == modules.BaselineV2 {
		return ""
	}
	switch st.Socket {
	case stampSocketDefault:
		return ""
	case stampSocketCairn:
		return cairnSocket
	}
	choice := freshSocket(st, dirs)
	if st.From != "" { // only a written stamp is updated (never created here)
		st.Socket = choice
		if b, err := json.Marshal(st); err == nil {
			_ = wsRoot.WriteAtomic(filepath.Join(dirs.State, modules.BaselineFile), append(b, '\n'), 0o600)
		}
	}
	if choice == stampSocketDefault {
		return ""
	}
	return cairnSocket
}

// freshSocket is the server a home without a recorded one gets: cairn's
// own only on a home never used before. A stamp that says fresh beside a
// damaged one, or over earlier state, may be a rewrite: the owner's
// sessions stay on the default server (as with the host module on).
func freshSocket(st stampFile, dirs xdg.Dirs) string {
	if st.From != modules.BaselineFresh || usedBefore(dirs) || moduleSet().On(modules.Host) {
		return stampSocketDefault
	}
	return stampSocketCairn
}

// usedBefore reports any sign of an earlier cairn on this home: a damaged
// stamp kept aside, projects (or a config dir it cannot read), history, accounts, conversation records, or
// cairn's systemd units.
func usedBefore(dirs xdg.Dirs) bool {
	units, _ := filepath.Glob(filepath.Join(host.UserUnitDir(dirs), "cairn-*"))
	// A config or projects dir that cannot be read (permission, I/O) may
	// hold projects: it counts as used (Glob would hide the error).
	for _, d := range []string{dirs.Config, filepath.Join(dirs.Config, "projects")} {
		if _, err := os.ReadDir(d); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return true
		}
	}
	return earlierState(dirs) == modules.BaselineV2 || len(units) > 0 ||
		wsRoot.Exists(filepath.Join(dirs.State, modules.BaselineFile+".damaged")) ||
		wsRoot.Exists(filepath.Join(dirs.State, "agents", "conversations.jsonl"))
}

// stampFile is the upgrade stamp: where the home came from and, on a fresh
// home, the tmux server chosen outside tmux.
type stampFile struct {
	From   string `json:"from"`
	Socket string `json:"socket,omitempty"`
}

// readStamp reads the stamp (zero when missing or broken).
func readStamp(dirs xdg.Dirs) stampFile {
	var v stampFile
	if b, err := os.ReadFile(filepath.Join(dirs.State, modules.BaselineFile)); err == nil {
		_ = json.Unmarshal(b, &v)
	}
	return v
}

// attachHint prints how to attach to socket cairn after a command outside
// tmux put sessions there (§9.2: "tmux -L cairn attach" printed).
func attachHint(w io.Writer, socket string) {
	if socket == cairnSocket && os.Getenv("TMUX") == "" {
		_, _ = fmt.Fprintln(w, "attach with: tmux -L "+cairnSocket+" attach")
	}
}
