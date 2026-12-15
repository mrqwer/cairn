package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/doctor"
	"github.com/mrqwer/cairn/internal/modules"
	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/xdg"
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
)

// storageChecks is one "cairn directories" check when the config, state or
// runtime directory (or the nearest one that exists, which cairn creates
// them in) cannot be written or its disk is (nearly) full.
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
		if err := writable(at); err != nil {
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
	if len(crit)+len(warn) == 0 {
		return nil
	}
	st := doctor.Warn
	if len(crit) > 0 {
		st = doctor.Crit
	}
	r := doctor.Result{Status: st, Evidence: strings.Join(append(crit, warn...), "; "), Fix: strings.Join(dedupe(fixes), "; ")}
	return []doctor.Check{check{"workspace.storage", "cairn directories", func(context.Context) doctor.Result { return r }}}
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
		probs = append(probs, "cannot read the records: "+err.Error())
		fixes = append(fixes, "make "+filepath.Join(dirs.State, "agents")+" readable by you")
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
// over it) cannot be read: the host checks stop on it, but without the
// host module nothing else would say so.
func configChecks() []doctor.Check {
	_, _, err := loadConfig()
	if err == nil {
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

// baselineChecks is one "Modules baseline" check when a damaged
// modules-baseline.json was moved aside: it was rewritten "fresh", so a
// module kept on from an earlier cairn is off until it is set.
func baselineChecks(dirs xdg.Dirs) []doctor.Check {
	p := filepath.Join(dirs.State, modules.BaselineFile) + damagedSuffix
	if !wsRoot.Exists(p) {
		return nil
	}
	r := doctor.Result{Status: doctor.Warn,
		Evidence: "the modules baseline was damaged: kept as " + p + " and rewritten as fresh; modules kept from an earlier cairn are off unless set",
		Fix:      "turn on each module you use: cairn settings modules.<name> true (cairn doctor --all lists those on), then rm " + p}
	return []doctor.Check{check{"workspace.baseline", "Modules baseline", func(context.Context) doctor.Result { return r }}}
}
