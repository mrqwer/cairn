package backup

import (
	"path"
	"strings"

	"github.com/mrqwer/cairn/internal/config"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/host/units"
	"github.com/mrqwer/cairn/internal/inventory"
	"github.com/mrqwer/cairn/internal/plan"
)

// Policy is the inventory policy of the backup units.
const Policy = "backup"

const (
	verifyUnit = "cairn-backup-verify"
	// serviceTimeout bounds one backup or verify run.
	serviceTimeout = "TimeoutStartSec=6h\n"
	// timerExtra spreads the runs and catches up after login: user units
	// run only while the user is logged in, so runs missed while logged
	// out (or locked) are retried shortly after the next login.
	timerExtra = "RandomizedDelaySec=5min\nOnStartupSec=5min\n"
)

// UnitName is the base name of target name's units.
func UnitName(name string) string { return "cairn-backup-" + name }

// Removable reports a path: target on a mount point for removable disks.
func Removable(tg Target) bool {
	return tg.Scheme == SchemePath && (strings.HasPrefix(tg.Dest, "/run/media/") || strings.HasPrefix(tg.Dest, "/media/"))
}

// Actions returns the user units of the backup policy. Per target: a
// low-priority oneshot service running `<self> host backup run <name>
// --run`, a calendar timer at the target's interval, and for a removable
// disk a .path unit that starts the service when the destination appears.
// With any target, one daily verify service and timer (`verify --due
// --run`). No targets, no actions. Every timer and path unit is enabled.
func Actions(b config.Backup, targets []Target, self, userUnitDir string) []plan.Action {
	_ = b // the schedule is per target; b is kept for the policy signature
	if len(targets) == 0 {
		return nil
	}
	unit := func(name string) string { return path.Join(userUnitDir, name) }
	service := func(name, desc string, argv []string) plan.Action {
		a := units.UserService(Policy, unit(name+".service"), desc, argv, true)
		a.Content = append(a.Content, serviceTimeout...)
		return a
	}
	var files, enables []plan.Action
	for _, tg := range targets {
		n := UnitName(tg.Name)
		cal, err := units.Calendar(tg.Interval.Duration)
		if err != nil {
			cal = "hourly" // validated config never gets here
		}
		files = append(files,
			service(n, "cairn: back up to "+tg.Name, []string{self, "host", "backup", "run", tg.Name, "--run"}),
			units.UserTimer(Policy, unit(n+".timer"), "cairn: scheduled backup to "+tg.Name, cal, true, timerExtra),
		)
		enables = append(enables, units.EnableUserUnit(Policy, n+".timer"))
		if Removable(tg) {
			body := fsx.Header(Policy) + "[Unit]\nDescription=cairn: back up to " + tg.Name +
				" when its disk is mounted\n\n[Path]\nPathExists=" + strings.ReplaceAll(tg.Dest, "%", "%%") +
				"\nUnit=" + n + ".service\n\n[Install]\nWantedBy=default.target\n"
			files = append(files, plan.Action{
				Kind: plan.WriteFile, Path: unit(n + ".path"), Content: []byte(body), Mode: 0o644,
				Class: inventory.DropIn, Policy: Policy,
			})
			enables = append(enables, units.EnableUserUnit(Policy, n+".path"))
		}
	}
	files = append(files,
		service(verifyUnit, "cairn: verify backups (weekly check, monthly sample)", []string{self, "host", "backup", "verify", "--due", "--run"}),
		units.UserTimer(Policy, unit(verifyUnit+".timer"), "cairn: daily backup verification check", "daily", true, ""),
	)
	enables = append(enables, units.EnableUserUnit(Policy, verifyUnit+".timer"))
	return append(files, enables...)
}
