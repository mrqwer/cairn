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
	switch key {
	case "profile":
		return c.Profile, true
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
	case "hub.url":
		return c.Hub.URL, true
	case "hub.digest":
		return c.Hub.Digest, true
	case "hub.quiet":
		return c.Hub.Quiet, true
	case "hub.mode":
		return c.Hub.Mode, true
	case "handoff.contract_dir":
		return c.Handoff.ContractDir, true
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
	return "", false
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
