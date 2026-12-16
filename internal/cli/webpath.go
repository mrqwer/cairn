package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/host"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// IDWebPath is the doctor check comparing the PATH of cairn-web.service
// with the shell's.
const IDWebPath = "agents.web-path"

// webPathCheck warns when cairn-web.service sets no PATH, or when its PATH
// finds a tool's program elsewhere than the shell's PATH does (the
// service would refresh usage, or launch agents, with another version).
func webPathCheck(e *agentsEnv) doctor.Check {
	return check{IDWebPath, "Web service PATH", func(context.Context) doctor.Result {
		name, file, manager := workspace.WebUnit, filepath.Join(host.UserUnitDir(e.dirs), workspace.WebUnit), "systemd's"
		if launchd() {
			name, manager = workspace.LaunchdWeb, "launchd's"
			file = filepath.Join(workspace.LaunchAgentsDir(e.dirs.Home), workspace.PlistName(name))
		}
		unit, err := os.ReadFile(file) //nolint:gosec // cairn's own unit
		if err != nil {
			return doctor.Result{Status: doctor.OK, Evidence: "no " + name}
		}
		fix := "cairn web service install --yes (from the shell whose PATH the service should use)"
		up := workspace.UnitPath(string(unit))
		if launchd() {
			up = workspace.PlistPath(unit)
		}
		if up == "" {
			return doctor.Result{Status: doctor.Warn, Evidence: name + " sets no PATH: the tools it runs are found on " + manager, Fix: fix}
		}
		var bins, diff []string
		for _, a := range e.adapters {
			bins = append(bins, a.Binary)
		}
		sort.Strings(bins)
		for _, b := range bins {
			shell, _ := exec.LookPath(b)
			if svc := lookIn(up, b); svc != shell {
				if shell == "" {
					shell = "none"
				}
				if svc == "" {
					svc = "none"
				}
				diff = append(diff, b+": service "+svc+", shell "+shell)
			}
		}
		if len(diff) > 0 {
			return doctor.Result{Status: doctor.Warn, Evidence: strings.Join(diff, "; "), Fix: fix}
		}
		return doctor.Result{Status: doctor.OK, Evidence: "the service finds the same programs as this shell"}
	}}
}

// lookIn is the first executable regular file name in the directories of
// path ("" when none).
func lookIn(path, name string) string {
	if strings.Contains(name, "/") {
		return name
	}
	for _, d := range filepath.SplitList(path) {
		if d == "" || !filepath.IsAbs(d) {
			continue
		}
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return p
		}
	}
	return ""
}
