package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/agents/account"
	"github.com/mrqwer/cairn/v3/internal/host"
	"github.com/mrqwer/cairn/v3/internal/modules"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"github.com/mrqwer/cairn/v3/internal/xdg"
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
		// A fresh home also records its tmux server now, while nothing
		// shows earlier use (firstRunSocket): a project added next does
		// not move it.
		st := stampFile{From: baseline(dirs)}
		if st.From == modules.BaselineFresh {
			st.Socket = freshSocket(st, dirs)
		}
		b, _ := json.Marshal(st)
		if err := os.MkdirAll(dirs.State, 0o700); err != nil {
			return
		}
		_ = wsRoot.CreateExclusiveBeneath(dirs.State, modules.BaselineFile, append(b, '\n'), 0o600)
	case stampDamaged:
		if keepDamagedStamp(p, raw) != nil {
			return // never rewrite what could not be kept
		}
		salvaged := st.From != ""
		if !salvaged {
			st.From = inferBaseline(dirs)
		}
		if st.From == modules.BaselineFresh && st.Socket == "" {
			// A stamp whose bytes still say fresh keeps cairn's server
			// while nothing else shows earlier use (the copy just kept
			// is not use; an earlier damaged copy is). An inferred one
			// keeps the default server: freshSocket sees the kept copy as
			// earlier use.
			if salvaged && len(damagedStamps(dirs)) == 1 && !usedBeforeBesidesStamps(dirs) && !moduleSet().On(modules.Host) {
				st.Socket = stampSocketCairn
			} else {
				st.Socket = freshSocket(st, dirs)
			}
		}
		b, _ := json.Marshal(st)
		_ = wsRoot.WriteAtomic(p, append(b, '\n'), 0o600)
	}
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
func loadStamp(p string) (stampFile, []byte, stampKind) {
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return stampFile{}, nil, stampMissing
	}
	if err != nil {
		return stampFile{}, nil, stampUnreadable
	}
	var v stampFile
	if json.Unmarshal(b, &v) == nil && (v.From == modules.BaselineV2 || v.From == modules.BaselineFresh) {
		return v, b, stampOK
	}
	v = stampFile{}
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
	return len(damagedStamps(dirs)) > 0 || usedBeforeBesidesStamps(dirs)
}

// usedBeforeBesidesStamps is usedBefore without the damaged stamps kept
// aside.
func usedBeforeBesidesStamps(dirs xdg.Dirs) bool {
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
