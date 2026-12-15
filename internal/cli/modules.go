package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"time"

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
//
// A stamp that cannot be read (EACCES, a directory) is never touched:
// baseline resolves without it and doctor names it. One that reads but
// does not parse is recovered (baseline: salvaged value, else the home's
// evidence, which resolves toward v2) and rewritten; its bytes are kept
// first under a name of their own (damagedStampPrefix), never overwritten.
func writeBaseline() {
	dirs, err := stateDirs()
	if err != nil {
		return
	}
	p := filepath.Join(dirs.State, modules.BaselineFile)
	st, raw, kind := loadStamp(p)
	switch kind {
	case stampOK, stampUnreadable:
		return
	case stampMissing:
		b, _ := json.Marshal(stampValue{From: baseline(dirs)})
		if err := os.MkdirAll(dirs.State, 0o700); err != nil {
			return
		}
		_ = wsRoot.CreateExclusiveBeneath(dirs.State, modules.BaselineFile, append(b, '\n'), 0o600)
	case stampDamaged:
		if keepDamagedStamp(p, raw) != nil {
			return // never rewrite what could not be kept
		}
		if st.From == "" {
			st.From = inferBaseline(dirs)
		}
		b, _ := json.Marshal(st)
		_ = wsRoot.WriteAtomic(p, append(b, '\n'), 0o600)
	}
}

// stampValue is the stamp: where the home came from and (WP7) the tmux
// server chosen outside tmux.
type stampValue struct {
	From   string `json:"from"`
	Socket string `json:"socket,omitempty"`
}

// How the stamp read.
type stampKind int

const (
	stampMissing stampKind = iota
	stampOK
	stampUnreadable // a read error: EACCES, EISDIR, EIO
	stampDamaged    // read, but not a valid stamp
)

var (
	stampFromRe   = regexp.MustCompile(`"from"\s*:\s*"(v2|fresh)"`)
	stampSocketRe = regexp.MustCompile(`"socket"\s*:\s*"(default|cairn)"`)
)

// loadStamp reads the stamp at p. A damaged one comes back with what its
// bytes still say (salvaged from and socket, each "" when unreadable).
func loadStamp(p string) (stampValue, []byte, stampKind) {
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return stampValue{}, nil, stampMissing
	}
	if err != nil {
		return stampValue{}, nil, stampUnreadable
	}
	var v stampValue
	if json.Unmarshal(b, &v) == nil && (v.From == modules.BaselineV2 || v.From == modules.BaselineFresh) {
		return v, b, stampOK
	}
	v = stampValue{}
	if m := stampFromRe.FindSubmatch(b); m != nil {
		v.From = string(m[1])
	}
	if m := stampSocketRe.FindSubmatch(b); m != nil {
		v.Socket = string(m[1])
	}
	return v, b, stampDamaged
}

// damagedStampPrefix starts the name of each kept damaged stamp:
// modules-baseline.json.damaged-<time>[-n].
const damagedStampPrefix = modules.BaselineFile + ".damaged-"

// keepDamagedStamp writes raw to a new file beside p (exclusive create:
// an earlier copy, or another process's, is never overwritten).
func keepDamagedStamp(p string, raw []byte) error {
	base := p[:len(p)-len(modules.BaselineFile)] + damagedStampPrefix + time.Now().UTC().Format("20060102T150405.000000000")
	for i := 0; i < 100; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err := f.Write(raw); err != nil {
			_ = f.Close()
			return err
		}
		if err := f.Sync(); err != nil {
			_ = f.Close()
			return err
		}
		return f.Close()
	}
	return errors.New("no free name for the damaged stamp")
}

// damagedStamps lists the kept damaged stamps of dirs.
func damagedStamps(dirs xdg.Dirs) []string {
	ms, _ := filepath.Glob(filepath.Join(dirs.State, damagedStampPrefix+"*"))
	return ms
}

// inferBaseline is the home's origin when the stamp cannot say: v2 when
// any sign of an earlier cairn exists — history, a project file, the
// accounts registry (earlierState), cairn.toml, or a cairn-up, cairn-tmux
// or cairn-web user unit; fresh only when none does. (A declared project's
// session on the default server needs a project file, which already says
// v2.) Wrongly v2 shows extra modules, undone with cairn settings; wrongly
// fresh would hide the owner's modules: unknown resolves toward v2.
func inferBaseline(dirs xdg.Dirs) string {
	if earlierState(dirs) == modules.BaselineV2 || wsRoot.Exists(filepath.Join(dirs.Config, "cairn.toml")) {
		return modules.BaselineV2
	}
	for _, u := range []string{"cairn-up", "cairn-tmux", "cairn-web"} {
		if ms, _ := filepath.Glob(filepath.Join(host.UserUnitDir(dirs), u+"*")); len(ms) > 0 {
			return modules.BaselineV2
		}
	}
	return modules.BaselineFresh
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

// baseline is the stamp's value. Missing, it is what the files imply
// (earlierState) — unless a damaged copy shows it was there, then the
// home's evidence; unreadable, or damaged with nothing salvageable, the
// home's evidence too (inferBaseline: never fresh while cairn's config or
// projects exist).
func baseline(dirs xdg.Dirs) string {
	st, _, kind := loadStamp(filepath.Join(dirs.State, modules.BaselineFile))
	switch {
	case kind == stampOK || kind == stampDamaged && st.From != "":
		return st.From
	case kind == stampMissing && len(damagedStamps(dirs)) == 0:
		return earlierState(dirs)
	}
	return inferBaseline(dirs)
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
