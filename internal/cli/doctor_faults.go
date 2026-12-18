package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/reconcile"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Doctor checks for the failures cairn's own error lines point at (spec v3
// WP27): a directory cairn cannot write, a full disk, damaged conversation
// records and times from the future. Each shows only when something is
// wrong, so a healthy home keeps the same check set.

// Minimum free space under cairn's directories: below lowSpace a write is
// about to fail (Crit), below tightSpace it soon may (Warn).
const (
	lowSpace   = 1 << 20
	tightSpace = 64 << 20
)

// freeSpace and writable are seams: tests cannot fill a real disk.
var (
	freeSpace = func(dir string) (uint64, error) {
		var st unix.Statfs_t
		if err := unix.Statfs(dir, &st); err != nil {
			return 0, err
		}
		return st.Bavail * uint64(st.Bsize), nil //nolint:gosec // block size is positive
	}
	writable = func(path string) error { return unix.Access(path, unix.W_OK) }
	access   = unix.Access
)

// storageChecks is one "cairn directories" check when the config, state or
// runtime directory (or the nearest one that exists, which cairn creates
// them in) cannot be written, is on a read-only file system or its disk is
// (nearly) full, or when one of cairn's own files (cairnFiles) is not a
// regular file it can read and write.
func storageChecks(dirs xdg.Dirs) []doctor.Check {
	var crit, warn, fixes []string
	seen := map[string]bool{}
	for _, d := range []string{dirs.Config, projectsDir(dirs), dirs.State, filepath.Join(dirs.State, "agents"), dirs.Runtime} {
		if d == "" {
			continue
		}
		at := existing(d)
		if seen[at] {
			continue
		}
		seen[at] = true
		if err := writable(at); errors.Is(err, unix.EROFS) {
			crit = append(crit, at+" is on a read-only file system")
			fixes = append(fixes, "remount it read-write, or set XDG_CONFIG_HOME / XDG_STATE_HOME / XDG_RUNTIME_DIR to a writable directory")
			continue
		} else if err != nil {
			crit = append(crit, fmt.Sprintf("%s is not writable (%v)", at, err))
			fixes = append(fixes, "chmod u+rwx "+at)
			continue
		}
		free, err := freeSpace(at)
		switch {
		case err != nil:
		case free < lowSpace:
			crit = append(crit, fmt.Sprintf("the disk of %s is full (%s free)", at, byteSize(int64(free)))) //nolint:gosec // bounded by lowSpace
			fixes = append(fixes, "free space on the disk of "+at+" (df -h "+at+")")
		case free < tightSpace:
			warn = append(warn, fmt.Sprintf("the disk of %s is nearly full (%s free)", at, byteSize(int64(free)))) //nolint:gosec // bounded by tightSpace
			fixes = append(fixes, "free space on the disk of "+at+" (df -h "+at+")")
		}
	}
	for _, f := range cairnFiles(dirs) {
		fi, err := os.Stat(f)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			crit = append(crit, fmt.Sprintf("%s cannot be read (%v)", f, err))
			fixes = append(fixes, "chmod u+rwx "+filepath.Dir(f))
		case !fi.Mode().IsRegular():
			crit = append(crit, f+" is not a regular file")
			fixes = append(fixes, "move it away: mv "+f+" "+f+".old (cairn writes a new one)")
		default:
			err := access(f, unix.R_OK|unix.W_OK)
			switch {
			case err == nil || errors.Is(err, unix.EROFS): // EROFS: the directory row says it
			case filepath.Base(f) == "cairn.toml" && access(f, unix.R_OK) == nil:
				// Read on every command, written only by cairn settings.
				warn = append(warn, f+" is read-only: cairn reads it, but cairn settings cannot change it")
				fixes = append(fixes, "chmod u+w "+f+" if you want cairn settings to change it")
			default:
				crit = append(crit, fmt.Sprintf("%s cannot be read and written by you (%v)", f, err))
				fixes = append(fixes, "chmod u+rw "+f)
			}
		}
	}
	if len(crit)+len(warn) == 0 {
		return nil
	}
	st := doctor.Warn
	if len(crit) > 0 {
		st = doctor.Crit
	}
	r := doctor.Result{Status: st, Evidence: strings.Join(dedupe(append(crit, warn...)), "; "), Fix: strings.Join(dedupe(fixes), "; ")}
	return []doctor.Check{check{"workspace.storage", "cairn directories", func(context.Context) doctor.Result { return r }}}
}

// cairnFiles are the files every cairn command reads: when one is a
// directory or unreadable, commands fail on it.
func cairnFiles(dirs xdg.Dirs) []string {
	return []string{filepath.Join(dirs.Config, "cairn.toml"), filepath.Join(dirs.State, "history.jsonl"),
		filepath.Join(dirs.State, "history.damaged.jsonl"), filepath.Join(dirs.State, "agents", "conversations.jsonl"),
		filepath.Join(dirs.State, BaselineFile)}
}

// existing is d, else its nearest ancestor that exists.
func existing(d string) string {
	for {
		if _, err := os.Stat(d); err == nil || filepath.Dir(d) == d {
			return d
		}
		d = filepath.Dir(d)
	}
}

func dedupe(ss []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range ss {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// clockSlack is how far in the future a recorded time may be before it
// reads as clock skew (another machine's clock, a clock set back).
const clockSlack = 5 * time.Minute

// recordsChecks is one "Conversation records" check when record lines are
// unreadable (kept, never dropped: see conv.DamagedFile) or records carry
// times from the future.
func recordsChecks(dirs xdg.Dirs, now time.Time) []doctor.Check {
	s := view.AgentStore(dirs, wsRoot)
	var probs, fixes []string
	n, kept, err := s.Damaged()
	switch {
	case err != nil:
		// The file itself is broken (a directory, unreadable): the cairn
		// directories row names it and its fix.
	case n > 0:
		probs = append(probs, fmt.Sprintf("%d unreadable record line(s) (kept in %s after the next compaction)", n, kept))
		fixes = append(fixes, "cairn agent import finds those conversations again from their transcripts")
	}
	if cs, err := s.List(conv.Filter{Archived: true}); err == nil {
		future := 0
		for _, c := range cs {
			if c.LastActivityAt.After(now.Add(clockSlack)) || c.CreatedAt.After(now.Add(clockSlack)) {
				future++
			}
		}
		if future > 0 {
			probs = append(probs, fmt.Sprintf("%d conversation(s) have times in the future (clock skew; their age reads 0 s)", future))
			fixes = append(fixes, "set the system clock (timedatectl status); the times correct themselves at the next activity")
		}
	}
	if len(probs) == 0 {
		return nil
	}
	r := doctor.Result{Status: doctor.Warn, Evidence: strings.Join(probs, "; "), Fix: strings.Join(fixes, "; ")}
	return []doctor.Check{check{"agents.records", "Conversation records", func(context.Context) doctor.Result { return r }}}
}

// badValueRe matches config.Load's error for a value of the wrong type.
var badValueRe = regexp.MustCompile(`^config: ([a-z0-9_.]+) \(set by user layer`)

// configChecks is one "cairn config" check when cairn.toml (or a layer
// over it) cannot be read, else the note on removed settings (if any).
func configChecks() []doctor.Check {
	cfg, _, err := loadConfig()
	if err == nil {
		return removedChecks(cfg)
	}
	var pe *fs.PathError
	if errors.As(err, &pe) { // a file that cannot be read: the cairn directories row
		return nil
	}
	fix := "correct the file at the line named (cairn settings shows and changes values once it reads); until then commands that read it fail or use the defaults"
	if m := badValueRe.FindStringSubmatch(err.Error()); m != nil {
		// The file parses, one value is wrong: settings can put it back.
		fix = "cairn settings " + m[1] + " --unset puts the default back, or set a valid value: cairn settings " + m[1] + " <value>"
	}
	r := doctor.Result{Status: doctor.Crit, Evidence: err.Error(), Fix: fix}
	return []doctor.Check{check{"workspace.cairnconfig", "cairn config", func(context.Context) doctor.Result { return r }}}
}

// IDRemoved is the doctor check naming the config keys of modules removed
// in v4 that a config file still sets.
const IDRemoved = "workspace.removed"

// removedChecks is one "Removed settings" note when a config layer still
// sets keys of the modules removed in v4 (the host module, the knowledge
// notes, the config hub, the module switches): they are ignored. The
// files those modules left are named too; nothing of them is deleted.
func removedChecks(cfg *config.Config) []doctor.Check {
	if len(cfg.Removed) == 0 {
		return nil
	}
	ev := "removed in v4, ignored: " + strings.Join(cfg.Removed, ", ")
	if dirs, err := xdg.Resolve(os.Getenv); err == nil {
		var left []string
		for _, d := range []string{filepath.Join(dirs.Config, "hub"), filepath.Join(dirs.Data, "knowledge"), filepath.Join(dirs.State, "records"),
			filepath.Join(dirs.State, "host"), filepath.Join(dirs.State, "confighub"), filepath.Join(dirs.Data, "nvim")} {
			if wsRoot.Exists(d) {
				left = append(left, d)
			}
		}
		if len(left) > 0 {
			ev += "; their files are left as they were: " + strings.Join(left, ", ")
		}
	}
	fix := "edit the file by hand and delete these keys (cairn settings does not know them, so it cannot unset them); they no longer do anything"
	if dirs, err := xdg.Resolve(os.Getenv); err == nil {
		fix = "edit " + filepath.Join(dirs.Config, "cairn.toml") + " (or the profile that sets them) by hand and delete these keys; " +
			"cairn settings does not know them, so it cannot unset them, and they no longer do anything"
	}
	r := doctor.Result{Status: doctor.Warn, Evidence: ev, Fix: fix}
	return []doctor.Check{check{IDRemoved, "Removed settings", func(context.Context) doctor.Result { return r }}}
}

// baselineChecks is one "Upgrade stamp" check when a damaged
// modules-baseline.json was recovered (its bytes kept aside). An
// unreadable stamp is the cairn directories row's (cairnFiles).
func baselineChecks(dirs xdg.Dirs) []doctor.Check {
	kept := damagedStamps(dirs)
	if len(kept) == 0 {
		return nil
	}
	r := doctor.Result{Status: doctor.Warn,
		Evidence: fmt.Sprintf("the upgrade stamp was damaged and recovered as %q; the damaged bytes are kept in %s", baseline(dirs), strings.Join(kept, ", ")),
		Fix:      "check the tmux server cairn uses (cairn settings tmux.socket), then rm " + strings.Join(kept, " ")}
	return []doctor.Check{check{"workspace.baseline", "Upgrade stamp", func(context.Context) doctor.Result { return r }}}
}

// deadPaneChecks is one "Dead panes" check when panes are dead that cairn
// sync does not restart (no command, or a policy that keeps them dead):
// sync would answer "nothing to do", so the row names what restarts them.
// Panes sync restarts are the Workspace in sync row's.
func deadPaneChecks(ps []workspace.Project, snap tmux.Snapshot, socket string) []doctor.Check {
	var dead []reconcile.Op
	for _, op := range reconcile.Plan(ps, snap, reconcile.Options{RootExists: wsRoot.Exists}) {
		if op.Kind == reconcile.KindReportDead {
			dead = append(dead, op)
		}
	}
	if len(dead) == 0 {
		return nil
	}
	ev := make([]string, 0, len(dead))
	fixes := make([]string, 0, len(dead))
	for i, op := range dead {
		if i == 3 {
			ev = append(ev, fmt.Sprintf("+%d more (cairn status --json)", len(dead)-3))
			break
		}
		ev = append(ev, op.Project+": "+op.Detail)
		fixes = append(fixes, view.DeadPaneFix(op, socket))
	}
	r := doctor.Result{Status: doctor.Warn, Evidence: strings.Join(ev, "; "), Fix: strings.Join(fixes, "; ")}
	return []doctor.Check{check{"workspace.deadpanes", "Dead panes", func(context.Context) doctor.Result { return r }}}
}

// historyChecks is one "History" check when history lines cannot be read
// (the next change moves them aside) or damaged events mark where some
// were; a bare cairn undo stops at a damaged newest event.
func historyChecks(dirs xdg.Dirs) []doctor.Check {
	s := history.Store{Root: wsRoot, Path: filepath.Join(dirs.State, "history.jsonl")}
	d, err := s.Damaged()
	_, kerr := os.Lstat(s.DamagedPath())
	kept := kerr == nil
	// Damaged events alone (their lines checked and deleted) need nothing.
	// An unreadable file: the cairn directories row.
	if err != nil || len(d.Lines) == 0 && !kept {
		return nil
	}
	var ev []string
	if n := len(d.Lines); n > 0 {
		ev = append(ev, fmt.Sprintf("%d unreadable line(s) in %s (moved to %s at the next change; if they stay, that move fails: see the cairn directories row)", n, s.Path, s.DamagedPath()))
	}
	if kept {
		ev = append(ev, fmt.Sprintf("unreadable lines kept in %s (%d damaged event(s) mark where they were)", s.DamagedPath(), d.Marked))
	}
	fix := "cairn history lists the events that remain; undo one by id: cairn undo <id>"
	if d.Newest {
		fix = "the newest event is damaged, so a bare cairn undo refuses; " + fix
	}
	if kept {
		fix += "; delete " + s.DamagedPath() + " once checked"
	}
	r := doctor.Result{Status: doctor.Warn, Evidence: strings.Join(ev, "; "), Fix: fix}
	return []doctor.Check{check{"workspace.history", "History", func(context.Context) doctor.Result { return r }}}
}

// hostLeftoverRoot is the filesystem root the host leftovers are looked
// for under ("/"; tests point it at a temp dir). Printed paths are
// always the real ones.
var hostLeftoverRoot = "/"

// hostLeftoverUnits are the user units cairn host apply (v3) installed.
var hostLeftoverUnits = []string{"cairn-wip.*", "cairn-disk-clean.*", "cairn-host-notify.*", "cairn-host-boot-check.service"}

// hostLeftoverRootFiles are the root files of cairn host apply (v3) that
// still run cairn: the sleep hooks. Its state dir is checked as well.
var hostLeftoverRootFiles = []string{
	"/etc/systemd/system/systemd-hibernate.service.d/50-cairn.conf",
	"/etc/systemd/system/systemd-suspend-then-hibernate.service.d/50-cairn.conf",
}

const hostLeftoverState = "/var/lib/cairn/host"

// hostLeftoverChecks is one "Host module leftovers" row (Linux only) when
// what cairn host apply of v3 installed is still there: its user units,
// its state dir, its sleep hooks. v4 has no host module to remove them,
// so the row prints the commands, whatever cairn.toml still says.
func hostLeftoverChecks(goos string) []doctor.Check {
	if goos != "linux" {
		return nil
	}
	var units, unitFiles, rootRm []string
	if dirs, err := xdg.Resolve(os.Getenv); err == nil {
		dir := filepath.Join(filepath.Dir(dirs.Config), "systemd", "user")
		for _, pat := range hostLeftoverUnits {
			ms, _ := filepath.Glob(filepath.Join(dir, pat))
			for _, m := range ms {
				units = append(units, filepath.Base(m))
				unitFiles = append(unitFiles, m)
			}
		}
	}
	under := func(p string) string { return filepath.Join(hostLeftoverRoot, p) }
	var rmDir string
	if _, err := os.Stat(under(hostLeftoverState)); err == nil {
		rmDir = hostLeftoverState
	}
	for _, f := range hostLeftoverRootFiles {
		if _, err := os.Lstat(under(f)); err == nil {
			rootRm = append(rootRm, f)
		}
	}
	if len(units) == 0 && rmDir == "" && len(rootRm) == 0 {
		return nil
	}
	slices.Sort(units)
	slices.Sort(unitFiles)
	var left, cmds []string
	if len(units) > 0 {
		left = append(left, "user units "+strings.Join(units, ", "))
		cmds = append(cmds, "systemctl --user disable --now "+strings.Join(units, " "),
			"rm "+strings.Join(unitFiles, " "), "systemctl --user daemon-reload")
	}
	if rmDir != "" {
		left = append(left, rmDir)
		cmds = append(cmds, "sudo rm -r "+rmDir)
	}
	if len(rootRm) > 0 {
		left = append(left, strings.Join(rootRm, ", "))
		cmds = append(cmds, "sudo rm "+strings.Join(rootRm, " "), "sudo systemctl daemon-reload")
	}
	r := doctor.Result{Status: doctor.Warn,
		Evidence: "cairn host apply (v3) left: " + strings.Join(left, "; ") + "; v4 has no host module, so nothing removes or runs them",
		Fix:      strings.Join(cmds, " && ")}
	return []doctor.Check{check{IDHostLeftovers, "Host module leftovers", func(context.Context) doctor.Result { return r }}}
}

// IDHostLeftovers is the doctor check of what cairn host apply left.
const IDHostLeftovers = "workspace.hostleft"
