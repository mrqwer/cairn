// Package wsdoctor holds the doctor checks of the workspace engine. It lives
// beside package workspace because it needs the reconciler, which imports
// workspace.
package wsdoctor

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/mrqwer/cairn/v4/internal/doctor"
	"github.com/mrqwer/cairn/v4/internal/reconcile"
	"github.com/mrqwer/cairn/v4/internal/tmux"
	"github.com/mrqwer/cairn/v4/internal/workspace"
)

// Check IDs.
const (
	IDTmux    = "workspace.tmux"
	IDConfig  = "workspace.config"
	IDRoots   = "workspace.roots"
	IDDrift   = "workspace.drift"
	IDService = "workspace.service"
)

type check struct {
	id, title string
	run       func() doctor.Result
}

func (c check) ID() string    { return c.id }
func (c check) Title() string { return c.title }
func (c check) Run(context.Context) doctor.Result {
	r := c.run()
	r.ID, r.Title = c.id, c.title
	return r
}

// Checks returns the workspace checks (tmux, config, roots, drift). All of
// them only read what they are given: snap is a snapshot, rootExists a
// filesystem probe. tmuxVersion is the version text of `tmux -V` ("" when
// tmux is missing). Without an active project nothing needs tmux, so a
// missing one is skipped: every read works without it.
func Checks(ps []workspace.Project, errs []workspace.LoadError, snap tmux.Snapshot, tmuxVersion string, rootExists func(string) bool) []doctor.Check {
	need := anyActive(ps)
	return []doctor.Check{
		check{IDTmux, "tmux available", func() doctor.Result {
			if tmuxVersion == "" && !need {
				return doctor.Result{Status: doctor.Skip, Evidence: "not installed: reading works without it; project windows need tmux 3.2 or newer"}
			}
			return tmuxResult(tmuxVersion)
		}},
		check{IDConfig, "Workspace config", func() doctor.Result { return configResult(ps, errs) }},
		check{IDRoots, "Project roots", func() doctor.Result { return rootsResult(ps, rootExists) }},
		check{IDDrift, "Workspace in sync", func() doctor.Result { return driftResult(ps, snap, tmuxVersion != "", rootExists) }},
	}
}

// Failed is a check that reports an error met while gathering its input.
func Failed(id, title string, st doctor.Status, err error) doctor.Check {
	return check{id, title, func() doctor.Result { return doctor.Result{Status: st, Evidence: err.Error()} }}
}

// anyActive reports an active project: the only thing that needs tmux.
func anyActive(ps []workspace.Project) bool {
	return slices.ContainsFunc(ps, func(p workspace.Project) bool { return p.Status == workspace.StatusActive })
}

var versionRe = regexp.MustCompile(`(\d+)\.(\d+)`)

func tmuxResult(ver string) doctor.Result {
	ver = strings.TrimSpace(ver)
	if ver == "" {
		return doctor.Result{Status: doctor.Crit, Evidence: "tmux not found in PATH", Fix: "install tmux 3.2 or newer"}
	}
	m := versionRe.FindStringSubmatch(ver)
	if m == nil {
		return doctor.Result{Status: doctor.Warn, Evidence: fmt.Sprintf("cannot read the tmux version from %q; 3.2 or newer is required", ver)}
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major < 3 || (major == 3 && minor < 2) {
		return doctor.Result{Status: doctor.Warn, Evidence: fmt.Sprintf("tmux %s is older than 3.2", ver), Fix: "upgrade tmux to 3.2 or newer"}
	}
	return doctor.Result{Status: doctor.OK, Evidence: "tmux " + ver}
}

func configResult(ps []workspace.Project, errs []workspace.LoadError) doctor.Result {
	var bad []string
	for _, e := range errs {
		bad = append(bad, e.Error())
	}
	for _, p := range ps {
		for _, fe := range p.Validate() {
			bad = append(bad, fmt.Sprintf("projects/%s.toml: %s", p.ID, fe))
		}
	}
	if len(bad) > 0 {
		return doctor.Result{Status: doctor.Crit, Evidence: strings.Join(bad, "; "), Fix: "fix the listed files, or cairn undo the last change"}
	}
	return doctor.Result{Status: doctor.OK, Evidence: fmt.Sprintf("%d projects loaded", len(ps))}
}

func rootsResult(ps []workspace.Project, rootExists func(string) bool) doctor.Result {
	var missing, missingDirs []string
	for _, p := range ps {
		if p.Status != workspace.StatusActive {
			continue
		}
		if p.Root != "" && !rootExists(p.Root) {
			missing = append(missing, fmt.Sprintf("%s: %s", p.ID, p.Root))
		}
		for _, d := range p.Dirs {
			if !rootExists(d) {
				missingDirs = append(missingDirs, fmt.Sprintf("%s: %s", p.ID, d))
			}
		}
	}
	var ev []string
	if len(missing) > 0 {
		ev = append(ev, "missing root: "+strings.Join(missing, "; "))
	}
	if len(missingDirs) > 0 {
		ev = append(ev, "missing dir: "+strings.Join(missingDirs, "; "))
	}
	if len(ev) > 0 {
		return doctor.Result{Status: doctor.Warn, Evidence: strings.Join(ev, "; "),
			Fix: "create the directory, or cairn project edit <id>, or cairn project archive <id>"}
	}
	return doctor.Result{Status: doctor.OK, Evidence: "all roots exist"}
}

func driftResult(ps []workspace.Project, snap tmux.Snapshot, haveTmux bool, rootExists func(string) bool) doctor.Result {
	if !haveTmux && !anyActive(ps) {
		return doctor.Result{Status: doctor.Skip, Evidence: "no active project, nothing to compare"}
	}
	if !haveTmux {
		return doctor.Result{Status: doctor.Unknown, Evidence: "tmux is missing, nothing to compare"}
	}
	drifting, attention, byHand := map[string]bool{}, map[string]bool{}, map[string]bool{}
	orphans := 0
	for _, op := range reconcile.Plan(ps, snap, reconcile.Options{RootExists: rootExists}) {
		switch {
		case op.Kind == reconcile.KindReportExtra && op.Agent != "":
			orphans++
		case op.IsDrift():
			byHand[op.Project] = true
		case !op.IsNote():
			drifting[op.Project] = true
		case op.Kind == reconcile.KindSkipNameClash || op.Kind == reconcile.KindSkipLayout:
			attention[op.Project] = true
		}
	}
	for id := range drifting {
		delete(attention, id)
	}
	var evidence, fix []string
	if n := len(drifting); n > 0 {
		evidence = append(evidence, fmt.Sprintf("%d %s `cairn sync`", n, plural(n, "project needs", "projects need")))
		fix = append(fix, "cairn sync --plan, then cairn sync")
	}
	if n := len(attention); n > 0 {
		evidence = append(evidence, fmt.Sprintf("%d %s attention: cairn sync --plan", n, plural(n, "project needs", "projects need")))
		if len(fix) == 0 {
			fix = append(fix, "cairn sync --plan")
		}
	}
	if n := len(byHand); n > 0 {
		ids := make([]string, 0, n)
		for id := range byHand {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		evidence = append(evidence, fmt.Sprintf("%d %s windows or panes made by hand that are not in the config (%s)",
			n, plural(n, "project has", "projects have"), strings.Join(ids, ", ")))
		if len(fix) == 0 {
			target := "<project>"
			if n == 1 {
				target = ids[0]
			}
			fix = append(fix, fmt.Sprintf("cairn project import %s --print to see them, cairn project import %s to keep them", target, target))
		}
	}
	if orphans > 0 {
		evidence = append(evidence, fmt.Sprintf("%d %s a conversation that is not in the config (see cairn sync --plan; close it or cairn agent open it)",
			orphans, plural(orphans, "agent pane shows", "agent panes show")))
		if len(fix) == 0 {
			fix = append(fix, "cairn sync --plan")
		}
	}
	if len(evidence) == 0 {
		return doctor.Result{Status: doctor.OK, Evidence: "tmux matches the config"}
	}
	return doctor.Result{Status: doctor.Warn, Evidence: strings.Join(evidence, "; "), Fix: strings.Join(fix, "")}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// ServiceCheck reports whether the optional tmux user service is installed
// (see workspace.QueryUnits). It is never worse than a warning.
func ServiceCheck(units []workspace.UnitStatus) doctor.Check {
	return check{IDService, "tmux user service", func() doctor.Result {
		installed := false
		for _, u := range units {
			installed = installed || u.File
		}
		if !installed {
			return doctor.Result{Status: doctor.Warn,
				Evidence: "optional: cairn system tmux service install keeps tmux alive across logouts and restores on login",
				Fix:      "cairn system tmux service install --socket <name>"}
		}
		var off []string
		for _, u := range units {
			if !u.File || !strings.HasPrefix(u.Enabled, "enabled") {
				off = append(off, u.Unit)
			}
		}
		if len(off) > 0 {
			return doctor.Result{Status: doctor.Warn, Evidence: "not installed or not enabled: " + strings.Join(off, ", "),
				Fix: "cairn system tmux service install"}
		}
		return doctor.Result{Status: doctor.OK, Evidence: "units installed and enabled"}
	}}
}

// IDHooks is the check of the tmux hooks cairn sync sets (index 77).
const IDHooks = "workspace.hooks"

var hookSelfRe = regexp.MustCompile(`(\S+) system poke tmux`)

// HooksCheck reports cairn's tmux hooks: have are the set ones by hook
// name, want every name cairn sets, exists a file probe and failures what
// the last poke could not adopt ("" for nothing).
func HooksCheck(have map[string]string, want []string, exists func(string) bool, failures string) doctor.Check {
	return check{IDHooks, "tmux hooks", func() doctor.Result {
		var ev []string
		bins := map[string]bool{}
		for _, c := range have {
			if m := hookSelfRe.FindStringSubmatch(c); m != nil && !exists(m[1]) {
				bins[m[1]] = true
			}
		}
		for b := range bins {
			ev = append(ev, "they run "+b+", which is missing")
		}
		var missing []string
		for _, h := range want {
			if _, ok := have[h]; !ok {
				missing = append(missing, h)
			}
		}
		if len(have) > 0 && len(missing) > 0 {
			ev = append(ev, "not set: "+strings.Join(missing, " ")+" (a set-hook -gu without an index, e.g. in tmux.conf, drops them)")
		}
		if f := strings.TrimSpace(failures); f != "" {
			ev = append(ev, strings.ReplaceAll(f, "\n", "; "))
		}
		if len(ev) > 0 {
			sort.Strings(ev)
			return doctor.Result{Status: doctor.Warn, Evidence: strings.Join(ev, "; "),
				Fix: "cairn sync sets them again for this cairn (cairn system tmux hooks status lists them; off removes them); renames not kept: cairn sync --plan"}
		}
		return doctor.Result{Status: doctor.OK, Evidence: fmt.Sprintf("%d hooks at index %d", len(have), tmux.HookIndex)}
	}}
}
