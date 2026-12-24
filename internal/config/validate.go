package config

import (
	"fmt"
	"net"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/notifypolicy"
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
	errs := c.validateAgents()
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
	if u := c.Hub.URL; u != "" {
		if pu, err := url.Parse(u); err != nil || (pu.Scheme != "https" && pu.Scheme != "http") || pu.Host == "" || pu.RawQuery != "" || pu.User != nil {
			errs = append(errs, FieldError{"hub.url", fmt.Sprintf("%q must be an http(s) URL such as https://hub.example.com:8740", u)})
		}
	}
	if _, err := notifypolicy.Parse(c.Hub.Digest, ""); err != nil {
		errs = append(errs, FieldError{"hub.digest", err.Error() + ", e.g. 09:00,14:00"})
	}
	if _, err := notifypolicy.Parse("", c.Hub.Quiet); err != nil {
		errs = append(errs, FieldError{"hub.quiet", err.Error() + ", e.g. 19:00-09:00"})
	}
	switch handoff.Mode(c.Hub.Mode) {
	case "", handoff.ModeFactsAuto, handoff.ModeReview, handoff.ModeManual:
	default:
		errs = append(errs, FieldError{"hub.mode", fmt.Sprintf("%q must be facts-auto, review or manual", c.Hub.Mode)})
	}
	if d := c.Handoff.ContractDir; d == "" || filepath.IsAbs(d) || strings.HasPrefix(d, "/") || strings.HasPrefix(d, `\`) ||
		!filepath.IsLocal(filepath.FromSlash(d)) {
		errs = append(errs, FieldError{"handoff.contract_dir", fmt.Sprintf("%q must be a folder inside the project, such as contracts", d)})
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

// AccountNameRe is the pattern of an account name (main included).
var AccountNameRe = regexp.MustCompile(`^[a-z0-9-]+$`)

// toolNameRe is the spelling of a tool name (agents.account.<tool>).
var toolNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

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

// checkPath requires an absolute, already-clean path without ".." parts or
// control characters.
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
