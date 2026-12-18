package workspace

import (
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/plan"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// UserUnitDir is the directory of the user's systemd units.
func UserUnitDir(d xdg.Dirs) string {
	return filepath.Join(filepath.Dir(d.Config), "systemd", "user")
}

// enabledStates are `systemctl is-enabled` answers meaning the unit was
// already active before cairn enabled it; uninstall leaves such units alone.
var enabledStates = []string{
	"enabled", "enabled-runtime", "linked", "linked-runtime", "alias", "static",
	"indirect", "generated", "transient", "masked", "masked-runtime",
}

// UninstallPlan undoes what the user inventory inv records: units cairn
// enabled are disabled (unless they were enabled before), managed files are
// removed (a backed-up original is restored), managed directories are
// removed when empty, then systemd reloads.
func UninstallPlan(inv *inventory.Inventory) plan.Plan {
	p := plan.Plan{Mode: plan.ModeUninstall}
	if inv == nil {
		return p
	}
	var units, files, dirs []plan.Action
	for _, e := range inv.Entries {
		base := plan.Action{Policy: e.Policy, Class: e.Class}
		switch e.Class {
		case inventory.DropIn, inventory.Mask:
			a := base
			a.Kind, a.Path, a.Mode = plan.RemoveFile, e.Path, 0o644
			files = append(files, a)
		case inventory.ManagedDir:
			a := base
			a.Kind, a.Path = plan.RemoveFile, e.Path
			dirs = append(dirs, a)
		case inventory.UnitEnable:
			unit, ok := strings.CutPrefix(e.Path, "user-unit:")
			if !ok || slices.Contains(enabledStates, e.Previous) {
				continue
			}
			a := base
			a.Kind, a.Unit, a.UserUnit = plan.DisableUnit, unit, true
			units = append(units, a)
		}
	}
	// Deepest directories first.
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].Path > dirs[j].Path })
	p.Actions = slices.Concat(units, files, dirs)
	if len(units)+len(files) > 0 {
		p.Actions = append(p.Actions, plan.Action{Kind: plan.RunCommand, Cmd: []string{"systemctl", "--user", "daemon-reload"}})
	}
	return p
}
