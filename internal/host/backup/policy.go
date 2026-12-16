package backup

import (
	"fmt"
	"path"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/host/units"
	"github.com/mrqwer/cairn/v3/internal/plan"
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

// UnitName is the base name of target name's scheduled units and
// MountUnitName that of its mount-triggered service. The t-/m- namespaces
// keep every target's units apart from each other and from the fixed
// cairn-backup-verify units, whatever the target is called.
func UnitName(name string) string { return "cairn-backup-t-" + name }

// MountUnitName is the base name of target name's mount-triggered service.
func MountUnitName(name string) string { return "cairn-backup-m-" + name }

// Removable reports a path: target on a mount point for removable disks.
func Removable(tg Target) bool {
	return tg.Scheme == SchemePath && (strings.HasPrefix(tg.Dest, "/run/media/") || strings.HasPrefix(tg.Dest, "/media/"))
}

// Actions returns the user units of the backup policy. Per target: a
// low-priority oneshot service running `<self> host backup run <name>
// --run` and a calendar timer at the target's interval; for a removable
// disk also a `run --on-mount` service wanted by the disk's mount unit (a
// .path unit with PathExists= would restart it in a loop while mounted).
// With any target, one daily verify service and timer (`verify --due
// --run`). No targets, no actions. Every timer and mount service is enabled.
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
		if Removable(tg) && len(MountPoints(tg.Dest)) > 0 {
			// Started once when the disk's mount unit starts; --on-mount
			// skips when the last success is younger than the interval.
			var mounts []string
			for _, m := range MountPoints(tg.Dest) {
				mounts = append(mounts, EscapePath(m)+".mount")
			}
			list := strings.Join(mounts, " ")
			a := service(MountUnitName(tg.Name), "cairn: back up to "+tg.Name+" when its disk is mounted",
				[]string{self, "host", "backup", "run", tg.Name, "--run", "--on-mount"})
			body := strings.Replace(string(a.Content), "\n\n[Service]\n", "\nAfter="+list+"\n\n[Service]\n", 1)
			a.Content = []byte(body + "\n[Install]\nWantedBy=" + list + "\n")
			files = append(files, a)
			enables = append(enables, units.EnableUserUnit(Policy, MountUnitName(tg.Name)+".service"))
		}
	}
	files = append(files,
		service(verifyUnit, "cairn: verify backups (weekly check, monthly sample)", []string{self, "host", "backup", "verify", "--due", "--run"}),
		units.UserTimer(Policy, unit(verifyUnit+".timer"), "cairn: daily backup verification check", "daily", true, ""),
	)
	enables = append(enables, units.EnableUserUnit(Policy, verifyUnit+".timer"))
	return append(files, enables...)
}

// EscapePath escapes p as `systemd-escape --path` does: the path is
// simplified, its outer slashes dropped and the inner ones become "-";
// bytes outside [A-Za-z0-9:_.], and a leading ".", become \xHH. The root is "-".
func EscapePath(p string) string {
	p = strings.Trim(path.Clean("/"+p), "/")
	if p == "" {
		return "-"
	}
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c == '/':
			b.WriteByte('-')
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == ':', c == '_', c == '.' && i > 0:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, `\x%02x`, c)
		}
	}
	return b.String()
}

// MountPoints are the possible mount points of a removable destination:
// udisks mounts at /run/media/<user>/<label>; under /media both
// /media/<label> and /media/<user>/<label> are in use, so both count.
func MountPoints(dest string) []string {
	parts := strings.Split(strings.Trim(path.Clean(dest), "/"), "/")
	switch {
	case len(parts) >= 4 && parts[0] == "run" && parts[1] == "media":
		return []string{"/" + strings.Join(parts[:4], "/")}
	case len(parts) >= 3 && parts[0] == "media":
		return []string{"/" + strings.Join(parts[:2], "/"), "/" + strings.Join(parts[:3], "/")}
	case len(parts) == 2 && parts[0] == "media":
		return []string{"/" + strings.Join(parts, "/")}
	}
	return nil
}
