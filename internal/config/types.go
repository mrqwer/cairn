// Package config loads cairn's layered configuration with per-key provenance.
package config

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Config is the fully merged configuration.
type Config struct {
	Profile string  `toml:"profile"`
	Tmux    Tmux    `toml:"tmux"`
	Tasks   Tasks   `toml:"tasks"`
	Agents  Agents  `toml:"agents"`
	UI      UI      `toml:"ui"`
	Sync    Sync    `toml:"sync"`
	Notify  Push    `toml:"notify"`
	Hub     Hub     `toml:"hub"`
	Handoff Handoff `toml:"handoff"`
	// Removed lists the keys of modules removed in v4 that a config file
	// still sets: they are ignored, and cairn doctor names them.
	Removed []string `toml:"-"`
}

// Tmux picks the tmux server of commands run outside tmux (spec v3 §9.2,
// set by cairn init). Inside tmux cairn uses the server it runs in.
type Tmux struct {
	// Socket is the tmux socket name (tmux -L): "cairn" for a server of
	// cairn's own, "default" for tmux's default server, "" to let cairn
	// decide (its own on a home never used before). $CAIRN_TMUX_SOCKET
	// overrides it.
	Socket string `toml:"socket"`
}

// Sync configures how cairn follows tmux (spec v3 §5).
type Sync struct {
	// TmuxHooks: cairn sync sets runtime hooks at index 77 on the tmux
	// server it manages, which tell cairn when a session or window
	// changes; false removes none but sets none either (cairn system tmux
	// hooks off removes them).
	TmuxHooks bool `toml:"tmux_hooks"`
	// AdoptTmuxRenames writes a hand rename of a managed session or window
	// into the project config at once; off, it shows as drift.
	AdoptTmuxRenames bool `toml:"adopt_tmux_renames"`
}

// Hub is the team hub this home joined (cairn hub join sets it).
type Hub struct {
	// URL is the hub's https URL; empty: no hub (cairn behaves as without one).
	URL string `toml:"url"`
	// Digest is when the hub's non-urgent updates are shown at once: "HH:MM" times, comma
	// separated; empty: never (only the inbox badge).
	Digest string `toml:"digest"`
	// Quiet is "HH:MM-HH:MM" (may wrap midnight) when even urgent hub notifications wait;
	// empty: none.
	Quiet string `toml:"quiet"`
	// Mode is the mode of a new handoff when none is given: facts-auto, review or manual.
	Mode string `toml:"mode"`
}

// Handoff configures handoffs in a project.
type Handoff struct {
	// ContractDir is where `cairn handoff contract ID --save` writes a contract, relative to
	// the project's root.
	ContractDir string `toml:"contract_dir"`
}

// UI configures the terminal UI and the web dashboard.
type UI struct {
	Web UIWeb `toml:"web"`
}

// UIWeb configures cairn web.
type UIWeb struct {
	// Port is the loopback port cairn web listens on; 0 picks a free one.
	Port int `toml:"port"`
	// Theme is "dark" (the default) or "auto": light when the browser
	// prefers it.
	Theme string `toml:"theme"`
	// Origin is the https origin that fronts cairn web (tailscale serve),
	// e.g. https://laptop.tail1234.ts.net; empty: loopback only.
	Origin string `toml:"origin"`
}

// Tasks configures cairn task new, review and finish.
type Tasks struct {
	// DefaultIsolation is here, worktree or ask (asked on a terminal).
	DefaultIsolation string `toml:"default_isolation"`
	// BranchPrefix: task branches are <prefix>/<slug>.
	BranchPrefix string `toml:"branch_prefix"`
	// WorktreeRoot holds worktrees as <root>/<project>/<slug>; empty is
	// <State>/worktrees; "~/" is the home directory.
	WorktreeRoot string `toml:"worktree_root"`
	// DiffViewer is the command of cairn task review, split on spaces (no
	// shell); see the guide for its placeholders.
	DiffViewer string `toml:"diff_viewer"`
	// PRTool opens pull requests for cairn task finish --pr: "" (none:
	// finish --pr stops with instructions), gh or glab.
	PRTool string `toml:"pr_tool"`
	// PRRemote is the remote finish --pr pushes to.
	PRRemote string `toml:"pr_remote"`
}

// Agents configures agent conversations.
type Agents struct {
	// MaxRunning is the most agents running at once; more starts queue.
	// 0 is no limit.
	MaxRunning int `toml:"max_running"`
	// Notify configures the desktop notifications of cairn agents watch.
	Notify Notify `toml:"notify"`
	// Account is the account each tool launches on ([agents.account],
	// tool = name); a missing tool uses main. A project's own wins.
	Account map[string]string `toml:"account"`
	// Route is how limits steer accounts (spec v3 §8.6): "suggest" shows
	// "↷ <account> · limits <pct>%" on conversations whose account is at 90 % or
	// more and preselects it in the account prompts; "off" shows nothing.
	Route string `toml:"route"`
	// AutoSwitch: a conversation that stops on its tool's limit message
	// is moved once per 5 hours to the account with the most headroom
	// (cairn agent switch <id> --account auto). Off by default.
	AutoSwitch bool `toml:"auto_switch"`
}

// Notify configures desktop notifications on conversation state changes
// (waiting, done, failed), sent by cairn agents watch.
type Notify struct {
	// Enabled turns the notifications on.
	Enabled bool `toml:"enabled"`
	// MinInterval is the shortest time between two notifications of the
	// same state of one conversation.
	MinInterval Duration `toml:"min_interval"`
	// MaxPerMinute caps notifications over all conversations (at least 1).
	MaxPerMinute int `toml:"max_per_minute"`
}

// Push is the phone push of cairn agent watch (spec v3 §4.1): one URL
// (an ntfy topic or a webhook) that receives a POST per notification.
type Push struct {
	// URL receives the notifications; "" sends none. The payload holds
	// labels only (conversation name, project, state), never transcript
	// text or a command.
	URL string `toml:"url"`
	// Context sends one notification when a conversation's context use
	// crosses 90 % (spec v3 §8.4), through the same channels.
	Context bool `toml:"context"`
}

// Duration is a time span written in config as a string such as "15min",
// "2h" or "30s" (systemd spelling accepted).
type Duration struct{ time.Duration }

var (
	spanPart = regexp.MustCompile(`^\s*(\d+)\s*([a-zA-Z]+)\s*`)
	units    = map[string]time.Duration{
		"us": time.Microsecond, "usec": time.Microsecond,
		"ms": time.Millisecond, "msec": time.Millisecond,
		"s": time.Second, "sec": time.Second, "second": time.Second, "seconds": time.Second,
		"m": time.Minute, "min": time.Minute, "minute": time.Minute, "minutes": time.Minute,
		"h": time.Hour, "hr": time.Hour, "hour": time.Hour, "hours": time.Hour,
		"d": 24 * time.Hour, "day": 24 * time.Hour, "days": 24 * time.Hour,
	}
)

// ParseDuration parses a systemd-style time span such as "1h 30min".
func ParseDuration(s string) (Duration, error) {
	rest := s
	var total time.Duration
	if strings.TrimSpace(rest) == "" {
		return Duration{}, fmt.Errorf("invalid duration %q: empty", s)
	}
	for strings.TrimSpace(rest) != "" {
		m := spanPart.FindStringSubmatch(rest)
		if m == nil {
			return Duration{}, fmt.Errorf("invalid duration %q: want number+unit such as 15min", s)
		}
		unit, ok := units[strings.ToLower(m[2])]
		if !ok {
			return Duration{}, fmt.Errorf("invalid duration %q: unknown unit %q", s, m[2])
		}
		n, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || n > int64(1<<62/unit) {
			return Duration{}, fmt.Errorf("invalid duration %q: value too large", s)
		}
		total += time.Duration(n) * unit
		rest = rest[len(m[0]):]
	}
	return Duration{total}, nil
}

// SystemdSpan renders d as a systemd time span, e.g. "15min", "1h 30min".
func (d Duration) SystemdSpan() string {
	rem := d.Duration
	if rem <= 0 {
		return "0"
	}
	var parts []string
	for _, u := range []struct {
		name string
		d    time.Duration
	}{{"h", time.Hour}, {"min", time.Minute}, {"s", time.Second}, {"ms", time.Millisecond}, {"us", time.Microsecond}} {
		if n := rem / u.d; n > 0 {
			parts = append(parts, fmt.Sprintf("%d%s", n, u.name))
			rem -= n * u.d
		}
	}
	return strings.Join(parts, " ")
}

// MarshalText implements encoding.TextMarshaler.
func (d Duration) MarshalText() ([]byte, error) { return []byte(d.SystemdSpan()), nil }

// UnmarshalText implements encoding.TextUnmarshaler.
func (d *Duration) UnmarshalText(b []byte) error {
	if strings.TrimSpace(string(b)) == "0" { // what MarshalText writes for zero
		*d = Duration{}
		return nil
	}
	v, err := ParseDuration(string(b))
	if err != nil {
		return err
	}
	*d = v
	return nil
}
