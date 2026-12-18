package config

import (
	"fmt"
	"net"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// FieldError describes one invalid configuration value.
type FieldError struct{ Key, Msg string }

func (e FieldError) Error() string { return e.Key + ": " + e.Msg }

var remoteRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// ValidRemoteName reports whether name is a git remote name cairn passes
// to git (tasks.pr_remote): [A-Za-z0-9._-], not starting with - or ., no "..".
func ValidRemoteName(name string) bool {
	return remoteRe.MatchString(name) && !strings.Contains(name, "..")
}

// branchPrefixRe matches task.ValidBranchPrefix.
var branchPrefixRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*(/[A-Za-z0-9][A-Za-z0-9_-]*)*$`)

const (
	minHibernateAfter = time.Minute
	maxHibernateAfter = 24 * time.Hour
)

func oneOf(key, val string, allowed ...string) *FieldError {
	for _, a := range allowed {
		if val == a {
			return nil
		}
	}
	return &FieldError{key, fmt.Sprintf("%q is not one of %v", val, allowed)}
}

// Validate checks value ranges and enumerations.
func (c *Config) Validate() []FieldError {
	errs := append(c.ValidateHost(), c.validateAgents()...)
	errs = append(errs, c.validateConfighub()...)
	if p := c.UI.Web.Port; p < 0 || p > 65535 {
		errs = append(errs, FieldError{"ui.web.port", fmt.Sprintf("%d must be a port from 0 (any free port) to 65535", p)})
	}
	if u := c.Notify.URL; u != "" {
		pu, err := url.Parse(u)
		switch {
		case err != nil || (pu.Scheme != "https" && pu.Scheme != "http") || pu.Host == "":
			errs = append(errs, FieldError{"notify.url", "must be an http(s) URL such as https://ntfy.sh/<topic>"})
		case pu.Scheme == "http" && !loopback(pu.Hostname()):
			// The topic is a secret: plain http only to this machine.
			errs = append(errs, FieldError{"notify.url", "must be https:// (plain http:// only to localhost)"})
		}
	}
	if t := c.UI.Web.Theme; t != "" && t != "dark" && t != "auto" {
		errs = append(errs, FieldError{"ui.web.theme", fmt.Sprintf("%q must be dark or auto", t)})
	}
	if o := c.UI.Web.Origin; o != "" {
		if u, err := url.Parse(o); err != nil || u.Scheme != "https" || u.Host == "" ||
			o != strings.ToLower(o) || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.User != nil {
			errs = append(errs, FieldError{"ui.web.origin", fmt.Sprintf("%q must be https://host[:port] with no path or query, all lowercase", o)})
		}
	}
	return errs
}

// loopback: host is this machine (localhost or a loopback address).
func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// toolNameRe is the spelling of a tool name in confighub.tools.
// AccountNameRe is the pattern of an account name (main included).
var AccountNameRe = regexp.MustCompile(`^[a-z0-9-]+$`)

var toolNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// validateConfighub checks the confighub keys.
func (c *Config) validateConfighub() []FieldError {
	var errs []FieldError
	for _, t := range c.Confighub.Tools {
		if !toolNameRe.MatchString(t) {
			errs = append(errs, FieldError{"confighub.tools", fmt.Sprintf("%q must match [a-z0-9][a-z0-9_-]*", t)})
		}
	}
	for _, r := range c.Confighub.FollowRoots {
		p := r
		if strings.HasPrefix(r, "~/") {
			p = "/" + r[2:]
		}
		if msg := checkPath(p); msg != "" || p == "/" {
			errs = append(errs, FieldError{"confighub.follow_roots", fmt.Sprintf("%q must be an absolute clean path or start with ~/", r)})
		}
	}
	return errs
}

// validateAgents checks the tasks and agents keys.
func (c *Config) validateAgents() []FieldError {
	var errs []FieldError
	if e := oneOf("tasks.default_isolation", c.Tasks.DefaultIsolation, enums["tasks.default_isolation"]...); e != nil {
		errs = append(errs, *e)
	}
	if !branchPrefixRe.MatchString(c.Tasks.BranchPrefix) {
		errs = append(errs, FieldError{"tasks.branch_prefix",
			fmt.Sprintf("%q must be /-separated parts of [A-Za-z0-9_-], each starting with a letter or digit", c.Tasks.BranchPrefix)})
	}
	if r := c.Tasks.WorktreeRoot; r != "" {
		p := r
		if strings.HasPrefix(r, "~/") {
			p = "/" + r[2:]
		}
		if msg := checkPath(p); msg != "" || p == "/" {
			errs = append(errs, FieldError{"tasks.worktree_root", fmt.Sprintf("%q must be an absolute clean path or start with ~/", r)})
		}
	}
	if v := c.Tasks.DiffViewer; len(strings.Fields(v)) == 0 || strings.ContainsFunc(v, func(r rune) bool { return r < ' ' && r != '\t' || r == 0x7f }) {
		errs = append(errs, FieldError{"tasks.diff_viewer", fmt.Sprintf("%q must be a command (split on spaces, no shell)", v)})
	}
	if e := oneOf("tasks.pr_tool", c.Tasks.PRTool, enums["tasks.pr_tool"]...); e != nil {
		errs = append(errs, *e)
	}
	if !ValidRemoteName(c.Tasks.PRRemote) {
		errs = append(errs, FieldError{"tasks.pr_remote", fmt.Sprintf("%q must be a git remote name ([A-Za-z0-9._-], not starting with - or .)", c.Tasks.PRRemote)})
	}
	for _, b := range c.Tasks.GateBanned {
		if strings.TrimSpace(b) == "" {
			errs = append(errs, FieldError{"tasks.gate_banned", "a phrase is empty or blank: it would match every record"})
			break
		}
	}
	if r := c.Knowledge.Root; r != "" {
		p := r
		if strings.HasPrefix(r, "~/") {
			p = "/" + r[2:]
		}
		if msg := checkPath(p); msg != "" || p == "/" {
			errs = append(errs, FieldError{"knowledge.root", fmt.Sprintf("%q must be an absolute clean path or start with ~/", r)})
		}
	}
	if c.Knowledge.StaleLines < 1 {
		errs = append(errs, FieldError{"knowledge.stale_lines", fmt.Sprintf("%d must be at least 1", c.Knowledge.StaleLines)})
	}
	for _, g := range c.Knowledge.Ignore {
		switch {
		case strings.TrimSpace(g) == "":
			errs = append(errs, FieldError{"knowledge.ignore", "a pattern is empty or blank"})
		case strings.HasPrefix(g, "!"):
			errs = append(errs, FieldError{"knowledge.ignore", fmt.Sprintf("%q: negation (!) is not supported", g)})
		case strings.HasPrefix(g, "/") || strings.HasPrefix(g, "~/"):
			errs = append(errs, FieldError{"knowledge.ignore", fmt.Sprintf("%q: patterns are relative to the root, not absolute", g)})
		}
	}
	if c.Agents.MaxRunning < 0 {
		errs = append(errs, FieldError{"agents.max_running", fmt.Sprintf("%d is negative (0 is no limit)", c.Agents.MaxRunning)})
	}
	if e := oneOf("agents.route", c.Agents.Route, enums["agents.route"]...); e != nil {
		errs = append(errs, *e)
	}
	if c.Agents.Notify.MaxPerMinute < 1 {
		errs = append(errs, FieldError{"agents.notify.max_per_minute", fmt.Sprintf("%d must be at least 1", c.Agents.Notify.MaxPerMinute)})
	}
	if c.Agents.Notify.MinInterval.Duration < 0 {
		errs = append(errs, FieldError{"agents.notify.min_interval", "must not be negative"})
	}
	tools := make([]string, 0, len(c.Agents.Account))
	for t := range c.Agents.Account {
		tools = append(tools, t)
	}
	slices.Sort(tools)
	for _, t := range tools {
		if n := c.Agents.Account[t]; !toolNameRe.MatchString(t) || !AccountNameRe.MatchString(n) {
			errs = append(errs, FieldError{"agents.account." + t, fmt.Sprintf("%q must be an account name ([a-z0-9-]+) of a tool name", n)})
		}
	}
	return errs
}

// ValidateHost checks every host key.
func (c *Config) ValidateHost() []FieldError {
	errs := c.ValidateRoot()
	errs = append(errs, c.validateDiskUser()...)
	errs = append(errs, c.validateBackup()...)
	return append(errs, c.validateWIP()...)
}

// ValidateRoot checks the host keys the root side receives: sleep, GPU and
// the root disk settings. Backup, WIP and the user-side disk keys never
// reach root.
func (c *Config) ValidateRoot() []FieldError {
	errs := c.validateSleepGPU()
	return append(errs, c.validateDiskRoot()...)
}

func (c *Config) validateSleepGPU() []FieldError {
	var errs []FieldError
	add := func(e *FieldError) {
		if e != nil {
			errs = append(errs, *e)
		}
	}
	s := c.Host.Sleep
	add(oneOf("host.sleep.lid", s.Lid, lidActions...))
	add(oneOf("host.sleep.lid_ac", s.LidAC, lidActions...))
	add(oneOf("host.sleep.critical_battery", s.CriticalBattery, enums["host.sleep.critical_battery"]...))
	add(oneOf("host.sleep.idle_battery", s.IdleBattery, enums["host.sleep.idle_battery"]...))
	if d := s.HibernateAfter.Duration; d < minHibernateAfter || d > maxHibernateAfter {
		errs = append(errs, FieldError{"host.sleep.hibernate_after",
			fmt.Sprintf("%s is outside 1min..24h", s.HibernateAfter.SystemdSpan())})
	}
	for _, p := range []struct{ key, val string }{
		{"host.sleep.hibernation_swap.path", s.HibernationSwap.Path},
		{"host.gpu.nvidia.temporary_file_path", c.Host.GPU.Nvidia.TemporaryFilePath},
	} {
		if p.val == "" {
			continue
		}
		if msg := checkPath(p.val); msg != "" {
			errs = append(errs, FieldError{p.key, fmt.Sprintf("%q %s", p.val, msg)})
		}
	}
	// The NVIDIA path goes into a modprobe options line, where whitespace
	// would split it into separate options.
	if t := c.Host.GPU.Nvidia.TemporaryFilePath; checkPath(t) == "" && strings.ContainsFunc(t, unicode.IsSpace) {
		errs = append(errs, FieldError{"host.gpu.nvidia.temporary_file_path", fmt.Sprintf("%q contains whitespace", t)})
	}
	return errs
}

// checkPath requires an absolute, already-clean path without ".." parts or
// control characters; these values reach root-side file operations.
func checkPath(p string) string {
	switch {
	case !path.IsAbs(p):
		return "is not an absolute path"
	case strings.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f }):
		return "contains control characters"
	case slices.Contains(strings.Split(p, "/"), ".."):
		return "contains a .. component"
	case path.Clean(p) != p:
		return "is not a clean path"
	}
	return ""
}
