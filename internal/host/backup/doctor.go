package backup

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// Doctor row ids; each target has its own row, IDTargetPrefix + name, in
// a namespace of its own so no target name can take a fixed row's id.
const (
	IDTool         = "host.backup.tool"
	IDTargetPrefix = "host.backup.target."
	IDVerify       = "host.backup.verify"
	IDLarge        = "host.backup.large"

	checkStale  = 14 * 24 * time.Hour
	sampleStale = 45 * 24 * time.Hour
)

// CheckEnv is everything the backup rows read: the installed tools, the
// package manager (for the install command), the user event log and the
// verify state. The rows run nothing.
type CheckEnv struct {
	Tools      Tools
	PkgManager string
	Events     []events.Event
	State      VerifyState
	Now        func() time.Time
}

func (e CheckEnv) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

type rowCheck struct {
	id, title string
	run       func() doctor.Result
}

func (c rowCheck) ID() string    { return c.id }
func (c rowCheck) Title() string { return c.title }
func (c rowCheck) Run(context.Context) doctor.Result {
	r := c.run()
	r.ID, r.Title = c.id, c.title
	return r
}

// Checks returns the backup rows: tools, one row per target, verification
// and the large-file report. Without targets only the tool row, skipped.
func Checks(b config.Backup, targets []Target, env CheckEnv) []doctor.Check {
	out := []doctor.Check{rowCheck{IDTool, "Backup tools", func() doctor.Result { return toolRow(targets, env) }}}
	if len(targets) == 0 {
		return out
	}
	for _, tg := range targets {
		out = append(out, rowCheck{IDTargetPrefix + tg.Name, "Backup " + tg.Name, func() doctor.Result { return targetRow(tg, env) }})
	}
	return append(out,
		rowCheck{IDVerify, "Backup verification", func() doctor.Result { return verifyRow(targets, env) }},
		rowCheck{IDLarge, "Large files in backups", func() doctor.Result { return largeRow(b, env) }},
	)
}

// packages maps a tool to its package per package manager.
var packages = map[string]map[string]string{
	"restic":      {"pacman": "restic", "apt": "restic", "dnf": "restic"},
	"rsync":       {"pacman": "rsync", "apt": "rsync", "dnf": "rsync"},
	"ssh":         {"pacman": "openssh", "apt": "openssh-client", "dnf": "openssh-clients"},
	"secret-tool": {"pacman": "libsecret", "apt": "libsecret-tools", "dnf": "libsecret"},
}

func installCmd(pm string, tools []string) string {
	var pkgs []string
	for _, t := range tools {
		p := packages[t][pm]
		if p == "" {
			p = t
		}
		pkgs = append(pkgs, p)
	}
	switch pm {
	case "apt":
		return "sudo apt install " + strings.Join(pkgs, " ")
	case "dnf":
		return "sudo dnf install " + strings.Join(pkgs, " ")
	case "pacman":
		return "sudo pacman -S " + strings.Join(pkgs, " ")
	}
	return "install " + strings.Join(pkgs, " ")
}

func toolRow(targets []Target, env CheckEnv) doctor.Result {
	if len(targets) == 0 {
		return doctor.Result{Status: doctor.Skip, Evidence: "no backup target configured", Fix: "cairn host backup init <name>"}
	}
	var missing, names []string
	for _, tg := range targets {
		m := env.Tools.Missing(tg)
		if len(m) == 0 {
			continue
		}
		names = append(names, tg.Name)
		for _, t := range m {
			if !contains(missing, t) {
				missing = append(missing, t)
			}
		}
	}
	if len(missing) == 0 {
		return doctor.Result{Status: doctor.OK, Evidence: "every target's tools are installed"}
	}
	word := "target"
	if len(names) > 1 {
		word = "targets"
	}
	return doctor.Result{Status: doctor.Crit,
		Evidence: fmt.Sprintf("%s not installed; %s %s cannot run", strings.Join(missing, ", "), word, strings.Join(names, ", ")),
		Fix:      installCmd(env.PkgManager, missing)}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

// targetRow: last success age, last result and reason, repository size.
// Warn when the last success is older than max_age or there is none, and
// when the last run failed.
func targetRow(tg Target, env CheckEnv) doctor.Result {
	var lastOK time.Time
	var last *events.Event
	for i := range env.Events {
		e := &env.Events[i]
		if e.Kind != events.KindBackupRun || str(e.Data, "target") != tg.Name {
			continue
		}
		if last == nil || !e.TS.Before(last.TS) {
			last = e
		}
		if s := str(e.Data, "result"); (s == StatusOK || s == StatusPartial) && e.TS.After(lastOK) {
			lastOK = e.TS
		}
	}
	now := env.now()
	var parts []string
	status := doctor.OK
	if lastOK.IsZero() {
		status = doctor.Warn
		parts = append(parts, "never backed up")
	} else {
		age := now.Sub(lastOK)
		parts = append(parts, "last success "+ageText(age)+" ago")
		if age > tg.MaxAge.Duration {
			status = doctor.Warn
			parts[0] += " (max_age " + ageText(tg.MaxAge.Duration) + ")"
		}
	}
	if last != nil {
		res := str(last.Data, "result")
		s := "last run " + res
		if r := str(last.Data, "reason"); r != "" {
			s = "last run " + res + ": " + r
		}
		parts = append(parts, ui.SafeLine(s))
		if res == StatusFailed {
			status = doctor.Warn
		}
	}
	if n, ok := env.State.RepoSize[tg.Name]; ok {
		parts = append(parts, "repository "+sizeText(n))
	}
	r := doctor.Result{Status: status, Evidence: strings.Join(parts, "; ")}
	if status != doctor.OK {
		r.Fix = "cairn host backup test " + tg.Name + ", then cairn host backup run " + tg.Name + " --run"
	}
	return r
}

// verifyRow: per target the last check (restic) and sample. Crit when a
// step failed and no ok or partial of that step came after; Warn when a check is older than 14 days
// or a sample older than 45 days (or either never ran).
func verifyRow(targets []Target, env CheckEnv) doctor.Result {
	// A failure stays until a later ok or partial of the same step; a
	// skipped attempt does not clear it.
	type key struct{ target, step string }
	lastFail := map[key]events.Event{}
	lastGood := map[key]time.Time{}
	for _, e := range env.Events {
		if e.Kind != events.KindBackupVerify {
			continue
		}
		k := key{str(e.Data, "target"), str(e.Data, "step")}
		switch str(e.Data, "result") {
		case StatusFailed:
			if p, ok := lastFail[k]; !ok || !e.TS.Before(p.TS) {
				lastFail[k] = e
			}
		case StatusOK, StatusPartial:
			if e.TS.After(lastGood[k]) {
				lastGood[k] = e.TS
			}
		}
	}
	now := env.now()
	status := doctor.OK
	raise := func(s doctor.Status) {
		if s == doctor.Crit || status == doctor.OK {
			status = s
		}
	}
	var parts []string
	for _, tg := range targets {
		var p []string
		steps := []struct {
			step  string
			last  map[string]time.Time
			stale time.Duration
		}{{StepCheck, env.State.LastCheck, checkStale}, {StepSample, env.State.LastSample, sampleStale}}
		for _, s := range steps {
			if s.step == StepCheck && !tg.Snapshot() {
				continue
			}
			if e, ok := lastFail[key{tg.Name, s.step}]; ok && !lastGood[key{tg.Name, s.step}].After(e.TS) {
				raise(doctor.Crit)
				p = append(p, ui.SafeLine(s.step+" failed "+ageText(now.Sub(e.TS))+" ago: "+str(e.Data, "reason")))
				continue
			}
			t, ok := s.last[tg.Name]
			switch {
			case !ok:
				raise(doctor.Warn)
				p = append(p, s.step+" never")
			case now.Sub(t) > s.stale:
				raise(doctor.Warn)
				p = append(p, s.step+" "+ageText(now.Sub(t))+" ago (stale)")
			default:
				p = append(p, s.step+" "+ageText(now.Sub(t))+" ago")
			}
		}
		parts = append(parts, tg.Name+": "+strings.Join(p, ", "))
	}
	r := doctor.Result{Status: status, Evidence: strings.Join(parts, "; ")}
	if status != doctor.OK {
		r.Fix = "cairn host backup verify --run"
	}
	return r
}

// largeRow lists the files at or above large_file found by the last
// weekly scan. It is a report only: whether to exclude them is the user's
// call.
func largeRow(b config.Backup, env CheckEnv) doctor.Result {
	if len(env.State.Large) == 0 {
		return doctor.Result{Status: doctor.OK, Evidence: "no files over " + b.LargeFile.String() + " in the backup roots (as of the last weekly scan)"}
	}
	fs := append([]LargeFile(nil), env.State.Large...)
	sort.SliceStable(fs, func(i, j int) bool { return fs[i].Size > fs[j].Size })
	var parts []string
	for _, f := range fs {
		parts = append(parts, ui.SafeLine(f.Path)+" "+sizeText(f.Size))
	}
	return doctor.Result{Status: doctor.OK,
		Evidence: fmt.Sprintf("info: %d files over %s are backed up: %s", len(fs), b.LargeFile.String(), strings.Join(parts, ", ")),
		Fix:      "to leave one out, add it to host.backup.excludes"}
}

func ageText(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}

func sizeText(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	v, i := float64(n), 0
	for v >= unit && i < 4 {
		v /= unit
		i++
	}
	return fmt.Sprintf("%.1f %ciB", v, "KMGT"[i-1])
}
