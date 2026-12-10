package wip

import (
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/mrqwer/cairn/internal/config"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/host/units"
	"github.com/mrqwer/cairn/internal/plan"
	"github.com/mrqwer/cairn/internal/workspace"
	"github.com/mrqwer/cairn/internal/xdg"
)

// Policy is the inventory policy of the WIP units.
const Policy = "wip"

// Unit is the name of the WIP service and timer (without suffix).
const Unit = "cairn-wip"

// Actions returns the WIP snapshot service and its timer with the enable.
// There are none when WIP is disabled or there are no roots.
func Actions(c config.WIP, self, userUnitDir string, haveRoots bool) []plan.Action {
	if !c.Enable || !haveRoots {
		return nil
	}
	iv := c.Interval.Duration
	cal, err := units.Calendar(iv)
	if err != nil {
		// Validation keeps the interval in the calendar set.
		iv = 5 * time.Minute
		cal, _ = units.Calendar(iv)
	}
	unit := func(name string) string { return path.Join(userUnitDir, name) }
	svc := units.UserService(Policy, unit(Unit+".service"), "cairn: WIP snapshots of uncommitted work",
		[]string{self, "host", "wip-snapshot", "--run"}, true)
	svc.Content = append(svc.Content, "TimeoutStartSec=10min\n"...)
	return []plan.Action{
		svc,
		units.UserTimer(Policy, unit(Unit+".timer"), "cairn: WIP snapshots every "+config.Duration{Duration: iv}.SystemdSpan(),
			cal, false, "AccuracySec=30s\n"),
		units.EnableUserUnit(Policy, Unit+".timer"),
	}
}

// Roots are the directories WIP scans: c.Roots with ~ expanded, else the
// workspace project roots. Duplicates and empty entries are dropped.
func Roots(c config.WIP, home string, projectRoots []string) []string {
	in := c.Roots
	if len(in) == 0 {
		in = projectRoots
	}
	seen := map[string]bool{}
	var out []string
	for _, r := range in {
		switch {
		case r == "":
			continue
		case r == "~":
			r = home
		case strings.HasPrefix(r, "~/"):
			r = filepath.Join(home, r[2:])
		}
		r = filepath.Clean(r)
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out
}

// ProjectRoots lists the workspace project roots; an unreadable workspace
// gives none.
func ProjectRoots(dirs xdg.Dirs) []string {
	ps, _, err := workspace.Load(fsx.Root{Dir: "/"}, dirs)
	if err != nil {
		return nil
	}
	var roots []string
	for _, p := range ps {
		if p.Root != "" {
			roots = append(roots, p.Root)
		}
	}
	return roots
}

// UserActions is Actions with the roots resolved from c and the workspace.
func UserActions(c config.WIP, self, userUnitDir string, dirs xdg.Dirs) []plan.Action {
	return Actions(c, self, userUnitDir, len(Roots(c, dirs.Home, ProjectRoots(dirs))) > 0)
}
