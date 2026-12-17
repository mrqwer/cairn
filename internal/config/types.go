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
	Profile   string    `toml:"profile"`
	Tmux      Tmux      `toml:"tmux"`
	Host      Host      `toml:"host"`
	Tasks     Tasks     `toml:"tasks"`
	Agents    Agents    `toml:"agents"`
	Knowledge Knowledge `toml:"knowledge"`
	Confighub Confighub `toml:"confighub"`
	UI        UI        `toml:"ui"`
	Sync      Sync      `toml:"sync"`
	Notify    Push      `toml:"notify"`
	// Modules turns an optional module on (true) or off (false); an unset
	// one is on only when its own state exists (internal/modules).
	Modules map[string]bool `toml:"modules"`
}

// ModuleNames are the optional modules ([modules] keys).
var ModuleNames = []string{"host", "notes", "hub", "knowledge", "servers", "nvim"}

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

// Confighub configures the config hub (cairn config).
type Confighub struct {
	// Tools limits which tools receive hub items; empty means every tool
	// whose binary or config directory is found.
	Tools []string `toml:"tools"`
	// FollowRoots are directories (absolute or "~/") outside which a
	// symlinked target file is never written through.
	FollowRoots []string `toml:"follow_roots"`
}

// Knowledge configures where finish records are written for the
// knowledge module.
type Knowledge struct {
	// Root is the directory of notes; empty is <Data>/knowledge (or the
	// old <State>/records while that is all there is); "~/" is the home
	// directory.
	Root string `toml:"root"`
	// Ignore are gitignore-style globs relative to the root that the walk
	// skips.
	Ignore []string `toml:"ignore"`
	// StaleLines is the line distance after which an anchor counts as moved.
	StaleLines int `toml:"stale_lines"`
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
	// GateBanned adds filler phrases to those the finish record gate
	// rejects (case-insensitive).
	GateBanned []string `toml:"gate_banned"`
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

// Host holds settings for the host module.
type Host struct {
	Sleep  Sleep  `toml:"sleep"`
	GPU    GPU    `toml:"gpu"`
	Disk   Disk   `toml:"disk"`
	Backup Backup `toml:"backup"`
	WIP    WIP    `toml:"wip"`
}

// Disk configures disk hygiene: limits, cleanups and the space watch.
type Disk struct {
	Watch        DiskWatch    `toml:"watch"`
	Journal      Journal      `toml:"journal"`
	Coredump     Coredump     `toml:"coredump"`
	PackageCache PackageCache `toml:"package_cache"`
	Containers   Containers   `toml:"containers"`
	Caches       []Cache      `toml:"cache"`
	Tmp          []TmpDir     `toml:"tmp"`
	Trash        Trash        `toml:"trash"`
}

// DiskWatch configures the free-space watch.
type DiskWatch struct {
	Warn     Percent  `toml:"warn"`
	Critical Percent  `toml:"critical"`
	Interval Duration `toml:"interval"`
	Roots    []string `toml:"roots"`
}

// Journal caps the systemd journal.
type Journal struct {
	SystemMaxUse   Size `toml:"system_max_use"`
	SystemKeepFree Size `toml:"system_keep_free"`
}

// Coredump caps systemd-coredump storage.
type Coredump struct {
	MaxUse Size `toml:"max_use"`
}

// PackageCache configures package cache trimming (pacman in v1).
type PackageCache struct {
	Manage bool `toml:"manage"`
	Keep   int  `toml:"keep"`
}

// Containers configures container build cache and image pruning. Volumes are
// never pruned.
type Containers struct {
	Manage            bool     `toml:"manage"`
	BuildCacheAge     Duration `toml:"build_cache_age"`
	PruneDangling     bool     `toml:"prune_dangling"`
	PruneUnusedImages bool     `toml:"prune_unused_images"`
	UnusedImageAge    Duration `toml:"unused_image_age"`
}

// Cache is a user cache directory trimmed to Max, oldest first.
type Cache struct {
	Name string `toml:"name"`
	Path string `toml:"path"`
	Max  Size   `toml:"max"`
}

// TmpDir is a directory whose entries older than Age are removed.
type TmpDir struct {
	Path string   `toml:"path"`
	Age  Duration `toml:"age"`
}

// Trash configures emptying the user trash (opt-in).
type Trash struct {
	Empty bool     `toml:"empty"`
	Age   Duration `toml:"age"`
}

// Backup configures backup targets and what they save.
type Backup struct {
	Roots      []string       `toml:"roots"`
	Excludes   []string       `toml:"excludes"`
	GitIgnore  bool           `toml:"git_ignore"`
	LargeFile  Size           `toml:"large_file"`
	MinBattery int            `toml:"min_battery"`
	Keep       Keep           `toml:"keep"`
	Targets    []BackupTarget `toml:"target"`
}

// Keep is the snapshot retention of restic targets.
type Keep struct {
	Hourly  int `toml:"hourly"`
	Daily   int `toml:"daily"`
	Weekly  int `toml:"weekly"`
	Monthly int `toml:"monthly"`
}

// BackupTarget is one destination. Zero fields are filled by Normalized.
type BackupTarget struct {
	Name      string   `toml:"name"`
	Kind      string   `toml:"kind"`
	URL       string   `toml:"url"`
	Roots     []string `toml:"roots"`
	Interval  Duration `toml:"interval"`
	MaxAge    Duration `toml:"max_age"`
	Headless  bool     `toml:"headless"`
	Delete    bool     `toml:"delete"`
	GitIgnore *bool    `toml:"git_ignore"`
}

// Normalized returns t with the defaults for unset fields: kind snapshot,
// interval 1h, max_age 72h, roots and git_ignore from b. The result shares
// no mutable state with t.
func (t BackupTarget) Normalized(b Backup) BackupTarget {
	if t.Kind == "" {
		t.Kind = "snapshot"
	}
	if t.Interval.Duration == 0 {
		t.Interval = Duration{time.Hour}
	}
	if t.MaxAge.Duration == 0 {
		t.MaxAge = Duration{72 * time.Hour}
	}
	if len(t.Roots) == 0 {
		t.Roots = append([]string(nil), b.Roots...)
	} else {
		t.Roots = append([]string(nil), t.Roots...)
	}
	g := b.GitIgnore
	if t.GitIgnore != nil {
		g = *t.GitIgnore
	}
	t.GitIgnore = &g
	return t
}

// WIP configures work-in-progress snapshots of repositories under Roots.
type WIP struct {
	Enable      bool     `toml:"enable"`
	Roots       []string `toml:"roots"`
	Interval    Duration `toml:"interval"`
	MaxFileSize Size     `toml:"max_file_size"`
	Expire      Duration `toml:"expire"`
	SizeCap     Size     `toml:"size_cap"`
	MaxRepos    int      `toml:"max_repos"`
}

// Sleep configures suspend and hibernate behaviour.
type Sleep struct {
	Lid             string   `toml:"lid"`
	LidAC           string   `toml:"lid_ac"`
	CriticalBattery string   `toml:"critical_battery"`
	IdleBattery     string   `toml:"idle_battery"`
	HibernateAfter  Duration `toml:"hibernate_after"`
	HibernationSwap Swap     `toml:"hibernation_swap"`
}

// Swap locates the hibernation swap file.
type Swap struct {
	Path string `toml:"path"`
}

// GPU groups GPU vendor settings.
type GPU struct {
	Nvidia Nvidia `toml:"nvidia"`
}

// Nvidia configures NVIDIA suspend handling.
type Nvidia struct {
	Manage            bool   `toml:"manage"`
	TemporaryFilePath string `toml:"temporary_file_path"`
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
