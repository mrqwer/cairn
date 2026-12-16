// Package disk is the disk hygiene policy: journald, coredump and package
// cache limits on the root side, and the user's tmpfiles rules and cleanup
// and watch timers on the user side.
package disk

import (
	"fmt"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/detect"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/host/units"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/plan"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Policy is the policy name recorded on every action and in file headers.
const Policy = "disk"

const (
	journaldDropIn = "/etc/systemd/journald.conf.d/50-cairn.conf"
	coredumpDropIn = "/etc/systemd/coredump.conf.d/50-cairn.conf"
	paccacheDropIn = "/etc/systemd/system/paccache.service.d/50-cairn.conf"
	paccacheTimer  = "paccache.timer"
	// PaccacheTimerPath is the unit pacman-contrib installs; its presence
	// means paccache is installed.
	PaccacheTimerPath = "/usr/lib/systemd/system/paccache.timer"

	cleanUnit = "cairn-disk-clean"
	watchUnit = "cairn-disk-watch"

	// JournaldNote tells the user when the journald limits take effect:
	// cairn plans no restart of journald.
	JournaldNote = "journald limits apply after reboot or `sudo systemctl restart systemd-journald`"
)

func paccacheManaged(d config.Disk, sys detect.System, installed bool) bool {
	return sys.PkgManager == "pacman" && d.PackageCache.Manage && installed
}

// RootActions returns the root drop-ins (journald, coredump and, on pacman
// with pacman-contrib installed, paccache) and enabling paccache.timer. No
// command runs: the limits apply at the next journald start (JournaldNote).
func RootActions(d config.Disk, sys detect.System, paccacheInstalled bool) []plan.Action {
	var out []plan.Action
	hdr := fsx.Header(Policy)
	file := func(p, body string) {
		out = append(out, plan.Action{
			Kind: plan.WriteFile, Path: p, Content: []byte(hdr + body), Mode: 0o644,
			NeedsRoot: true, Class: inventory.DropIn, Policy: Policy,
		})
	}
	var j string
	if s := d.Journal.SystemMaxUse; s.Bytes > 0 {
		j += "SystemMaxUse=" + s.Journald() + "\n"
	}
	if s := d.Journal.SystemKeepFree; s.Bytes > 0 {
		j += "SystemKeepFree=" + s.Journald() + "\n"
	}
	if j != "" {
		file(journaldDropIn, "[Journal]\n"+j)
	}
	if s := d.Coredump.MaxUse; s.Bytes > 0 {
		file(coredumpDropIn, "[Coredump]\nMaxUse="+s.Journald()+"\n")
	}
	if paccacheManaged(d, sys, paccacheInstalled) {
		file(paccacheDropIn, "[Service]\nExecStart=\nExecStart=/usr/bin/paccache -rk"+
			strconv.Itoa(d.PackageCache.Keep)+"\nExecStart=/usr/bin/paccache -ruk0\n")
		out = append(out, plan.Action{
			Kind: plan.EnableUnit, Unit: paccacheTimer, NeedsRoot: true,
			Class: inventory.UnitEnable, Policy: Policy,
		})
	}
	return out
}

// Notes returns the report-only package cache findings: the manual command
// on apt and dnf, and the missing pacman-contrib on pacman.
func Notes(d config.Disk, sys detect.System, paccacheInstalled bool) []string {
	if !d.PackageCache.Manage {
		return nil
	}
	switch sys.PkgManager {
	case "apt":
		return []string{"package cache is not cleaned automatically on apt; run `sudo apt-get autoclean` now and then"}
	case "dnf":
		return []string{"package cache is not cleaned automatically on dnf; run `sudo dnf clean packages` now and then"}
	case "pacman":
		if !paccacheInstalled {
			return []string{"install pacman-contrib for package-cache cleanup"}
		}
	}
	return nil
}

// UserActions returns the user tmpfiles rules (only when [[host.disk.tmp]]
// entries exist), the weekly low-priority cleanup and the free-space watch
// units with their timers and enables. self is the cairn binary.
// A tmp path that overlaps a project root (projectRoots), ~/projects or
// an XDG config, state or data home is refused.
func UserActions(d config.Disk, self, userUnitDir string, dirs xdg.Dirs, projectRoots []string) ([]plan.Action, error) {
	var out []plan.Action
	if len(d.Tmp) > 0 {
		body := fsx.Header(Policy)
		roots := config.CacheRoots{Home: dirs.Home, Projects: projectRoots,
			Protect: config.TmpProtected(parent(dirs.Config), parent(dirs.State), parent(dirs.Data))}
		if dirs.Cache != "" {
			roots.CacheHome = filepath.Dir(dirs.Cache)
		}
		for _, t := range d.Tmp {
			if _, err := roots.CheckTmp(t.Path); err != nil {
				return nil, fmt.Errorf("host.disk.tmp: %w", err)
			}
			body += "e " + tmpfilesPath(expandHome(t.Path, dirs.Home)) + " - - - " +
				strings.ReplaceAll(t.Age.SystemdSpan(), " ", "") + "\n"
		}
		out = append(out, plan.Action{
			Kind: plan.WriteFile, Path: filepath.Join(filepath.Dir(dirs.Config), "user-tmpfiles.d", "cairn.conf"),
			Content: []byte(body), Mode: 0o644, Class: inventory.DropIn, Policy: Policy,
		})
	}
	unit := func(name string) string { return path.Join(userUnitDir, name) }
	out = append(out,
		units.UserService(Policy, unit(cleanUnit+".service"), "cairn: clean disk caches and temp files",
			[]string{self, "host", "disk-clean", "--run"}, true),
		units.UserTimer(Policy, unit(cleanUnit+".timer"), "cairn: weekly disk cleanup", "weekly", true, ""),
	)
	cal, err := units.Calendar(d.Watch.Interval.Duration)
	if err != nil {
		return nil, fmt.Errorf("host.disk.watch.interval: %w", err)
	}
	out = append(out,
		units.UserService(Policy, unit(watchUnit+".service"), "cairn: check free disk space",
			[]string{self, "host", "disk-watch", "--run"}, false),
		units.UserTimer(Policy, unit(watchUnit+".timer"), "cairn: free disk space watch", cal, false, ""),
		units.EnableUserUnit(Policy, cleanUnit+".timer"),
		units.EnableUserUnit(Policy, watchUnit+".timer"),
	)
	return out, nil
}

// parent is the XDG base of an app directory ("" stays "").
func parent(p string) string {
	if p == "" {
		return ""
	}
	return filepath.Dir(p)
}

func expandHome(p, home string) string {
	switch {
	case p == "~":
		return home
	case strings.HasPrefix(p, "~/"):
		return filepath.Join(home, p[2:])
	}
	return p
}

// tmpfilesPath escapes % (a tmpfiles specifier) and quotes a path with
// whitespace.
func tmpfilesPath(p string) string {
	p = strings.ReplaceAll(p, "%", "%%")
	if strings.ContainsAny(p, " \t") {
		return `"` + strings.ReplaceAll(p, `"`, `\"`) + `"`
	}
	return p
}
