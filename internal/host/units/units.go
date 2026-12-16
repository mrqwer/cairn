// Package units builds the user systemd units shared by the host hygiene
// policies (disk, backup, wip). It sits below internal/host so the policy
// packages can use it without an import cycle.
package units

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/plan"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Calendar returns the OnCalendar expression for a job interval: whole
// minutes dividing an hour ("*:0/N"), hourly, whole hours dividing a day
// ("0/N:00") or daily. Calendar timers keep their schedule across suspend,
// unlike monotonic ones. Any other interval is an error.
func Calendar(d time.Duration) (string, error) {
	switch {
	case d == time.Hour:
		return "hourly", nil
	case d == 24*time.Hour:
		return "daily", nil
	case d > 0 && d < time.Hour && d%time.Minute == 0 && time.Hour%d == 0:
		return fmt.Sprintf("*:0/%d", d/time.Minute), nil
	case d > time.Hour && d < 24*time.Hour && d%time.Hour == 0 && (24*time.Hour)%d == 0:
		return fmt.Sprintf("0/%d:00", d/time.Hour), nil
	}
	return "", fmt.Errorf("unsupported interval %s: use whole minutes that divide an hour or whole hours that divide a day", d)
}

// UserTimer returns the user timer unit file at unitPath (the absolute path
// of <name>.timer in the user unit directory). extra holds additional
// [Timer] lines, each ending in a newline.
func UserTimer(policy, unitPath, desc, onCalendar string, persistent bool, extra string) plan.Action {
	p := "false"
	if persistent {
		p = "true"
	}
	body := fsx.Header(policy) + "[Unit]\nDescription=" + desc + "\n\n[Timer]\nOnCalendar=" + onCalendar +
		"\nPersistent=" + p + "\n" + extra + "\n[Install]\nWantedBy=timers.target\n"
	return userUnitFile(policy, unitPath, body)
}

// UserService returns the oneshot user service unit file at unitPath.
// lowPriority runs it at idle CPU and I/O priority.
func UserService(policy, unitPath, desc string, execStart []string, lowPriority bool) plan.Action {
	body := fsx.Header(policy) + "[Unit]\nDescription=" + desc + "\n\n[Service]\nType=oneshot\nExecStart=" +
		execLine(execStart) + "\n"
	if lowPriority {
		body += "Nice=19\nIOSchedulingClass=idle\nCPUSchedulingPolicy=idle\n"
	}
	return userUnitFile(policy, unitPath, body)
}

// execLine quotes each argument for a systemd Exec*= line: % is doubled
// (specifier), and an argument with whitespace, quotes or a backslash is
// double-quoted with C-style escapes.
func execLine(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		a = strings.ReplaceAll(a, "%", "%%")
		if a == "" || strings.ContainsAny(a, " \t\n\"'\\") {
			a = strings.ReplaceAll(a, `\`, `\\`)
			a = strings.ReplaceAll(a, `"`, `\"`)
			a = strings.ReplaceAll(a, "\n", `\n`)
			a = `"` + a + `"`
		}
		q[i] = a
	}
	return strings.Join(q, " ")
}

// EnableUserUnit enables a cairn user unit (every timer gets one).
func EnableUserUnit(policy, unit string) plan.Action {
	return plan.Action{Kind: plan.EnableUnit, Unit: unit, UserUnit: true, Class: inventory.UnitEnable, Policy: policy}
}

func userUnitFile(policy, unitPath, body string) plan.Action {
	return plan.Action{
		Kind: plan.WriteFile, Path: path.Clean(unitPath), Content: []byte(body), Mode: 0o644,
		Class: inventory.DropIn, Policy: policy,
	}
}

// UserEventsPath is the user-side host event log the jobs append to.
func UserEventsPath(d xdg.Dirs) string {
	return filepath.Join(d.State, "host", "events.jsonl")
}
