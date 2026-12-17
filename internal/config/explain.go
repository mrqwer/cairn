package config

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Origin records which layer set a key. File is the file path for file
// layers, "embedded" for defaults and the variable name for env.
type Origin struct{ Layer, File string }

// Provenance maps dotted keys to the Origin of their effective value.
type Provenance map[string]Origin

// Value returns the effective value of key as text.
func (c *Config) Value(key string) (string, bool) {
	s, g := c.Host.Sleep, c.Host.GPU.Nvidia
	switch key {
	case "profile":
		return c.Profile, true
	case "host.sleep.lid":
		return s.Lid, true
	case "host.sleep.lid_ac":
		return s.LidAC, true
	case "host.sleep.critical_battery":
		return s.CriticalBattery, true
	case "host.sleep.idle_battery":
		return s.IdleBattery, true
	case "host.sleep.hibernate_after":
		return s.HibernateAfter.SystemdSpan(), true
	case "host.sleep.hibernation_swap.path":
		return s.HibernationSwap.Path, true
	case "host.gpu.nvidia.manage":
		return strconv.FormatBool(g.Manage), true
	case "host.gpu.nvidia.temporary_file_path":
		return g.TemporaryFilePath, true
	case "tasks.default_isolation":
		return c.Tasks.DefaultIsolation, true
	case "tasks.branch_prefix":
		return c.Tasks.BranchPrefix, true
	case "tasks.worktree_root":
		return c.Tasks.WorktreeRoot, true
	case "tasks.diff_viewer":
		return c.Tasks.DiffViewer, true
	case "tasks.pr_tool":
		return c.Tasks.PRTool, true
	case "tasks.pr_remote":
		return c.Tasks.PRRemote, true
	case "tasks.gate_banned":
		return strings.Join(c.Tasks.GateBanned, ", "), true
	case "knowledge.root":
		return c.Knowledge.Root, true
	case "knowledge.ignore":
		return strings.Join(c.Knowledge.Ignore, ", "), true
	case "knowledge.stale_lines":
		return strconv.Itoa(c.Knowledge.StaleLines), true
	case "confighub.tools":
		return strings.Join(c.Confighub.Tools, ", "), true
	case "confighub.follow_roots":
		return strings.Join(c.Confighub.FollowRoots, ", "), true
	case "agents.max_running":
		return strconv.Itoa(c.Agents.MaxRunning), true
	case "agents.route":
		return c.Agents.Route, true
	case "agents.auto_switch":
		return strconv.FormatBool(c.Agents.AutoSwitch), true
	case "agents.notify.enabled":
		return strconv.FormatBool(c.Agents.Notify.Enabled), true
	case "agents.notify.min_interval":
		return c.Agents.Notify.MinInterval.SystemdSpan(), true
	case "agents.notify.max_per_minute":
		return strconv.Itoa(c.Agents.Notify.MaxPerMinute), true
	case "tmux.socket":
		return c.Tmux.Socket, true
	case "notify.url":
		return c.Notify.URL, true
	case "notify.context":
		return strconv.FormatBool(c.Notify.Context), true
	case "ui.web.port":
		return strconv.Itoa(c.UI.Web.Port), true
	case "ui.web.theme":
		return c.UI.Web.Theme, true
	case "ui.web.origin":
		return c.UI.Web.Origin, true
	case "sync.tmux_hooks":
		return strconv.FormatBool(c.Sync.TmuxHooks), true
	case "sync.adopt_tmux_renames":
		return strconv.FormatBool(c.Sync.AdoptTmuxRenames), true
	}
	return c.hygieneValue(key)
}

// Explain renders "<value>  <layer>  (<file>)" for key.
func Explain(c *Config, prov Provenance, key string) (string, error) {
	v, ok := c.Value(key)
	if !ok {
		return "", fmt.Errorf("unknown key %q (known: %s)", key, strings.Join(Keys(), ", "))
	}
	o := prov[key]
	return fmt.Sprintf("%s  %s  (%s)", v, o.Layer, o.File), nil
}

// Keys lists every known dotted key, sorted.
func Keys() []string {
	ks := make([]string, 0, len(knownKeys))
	for k := range knownKeys {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
