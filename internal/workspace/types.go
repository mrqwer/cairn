// Package workspace models per-project tmux workspace configuration:
// the TOML schema, loading, validation, built-in templates and marshalling.
package workspace

import (
	"path/filepath"
	"regexp"
	"strings"
)

// Pane roles, restart policies, split directions and project statuses.
const (
	RoleShell   = "shell"
	RoleEditor  = "editor"
	RoleCommand = "command"
	RoleService = "service"
	// RoleAgent is a pane bound to an agent conversation; its command is
	// implied ("cairn agents pane <agent>") and never written as run.
	RoleAgent = "agent"

	// AgentWindow is the window key agent panes are added to by default.
	AgentWindow = "agents"
	// TaskWindowPrefix starts the window key of a task ("task-<slug>").
	TaskWindowPrefix = "task-"
	// ConvWindowPrefix starts the key of a conversation's own window
	// ("agent-<id>"), and ConvWindowMark its name ("✻ <name>").
	ConvWindowPrefix = "agent-"
	ConvWindowMark   = "✻ "

	RestartNever     = "never"
	RestartOnFailure = "on-failure"
	RestartAlways    = "always"

	SplitH = "h"
	SplitV = "v"

	StatusActive   = "active"
	StatusPaused   = "paused"
	StatusArchived = "archived"

	DefaultSize = 50

	// Drift policies (spec §7): what plan does with windows and panes made
	// by hand in a managed session. "" means report. enforce is not built.
	DriftReport = "report"
	DriftIgnore = "ignore"
)

// Pane is one tmux pane inside a window.
type Pane struct {
	Role    string   `toml:"role"`
	Cwd     string   `toml:"cwd"`
	Run     []string `toml:"run"`
	Restart string   `toml:"restart"`
	Split   string   `toml:"split"`
	From    int      `toml:"from"`
	Size    int      `toml:"size"`
	Title   string   `toml:"title"`
	// Agent is the conversation id shown by a pane with role "agent".
	Agent string `toml:"agent"`
}

// Window is one tmux window; panes are created by a split sequence.
type Window struct {
	Key   string `toml:"key"`
	Name  string `toml:"name"`
	Panes []Pane `toml:"panes"`
}

// Project is the config of one managed tmux session.
type Project struct {
	ID   string `toml:"id"`
	Name string `toml:"name"`
	Root string `toml:"root"`
	// Dirs are more directories of the project beside Root ("~/" is home,
	// a relative path is against Root): agents launched in the project
	// may use them, and a directory inside one belongs to the project.
	Dirs []string `toml:"dirs"`
	// NoteRemoved holds the key note, removed in v4 (a per-project note
	// file; the board notes replaced it, cairn note): a file that still
	// sets it loads, Decode clears it and lists it in Removed.
	NoteRemoved string        `toml:"note" json:"-"`
	Session     string        `toml:"session"`
	Status      string        `toml:"status"`
	Tags        []string      `toml:"tags"`
	Drift       string        `toml:"drift"`
	Windows     []Window      `toml:"windows"`
	Agents      ProjectAgents `toml:"agents"`
	// Removed lists the keys removed in v4 the file still sets (ignored;
	// cairn doctor names them); not in the file.
	Removed []string `toml:"-" json:"-"`
	// Rev is the revision of the file Load read it from (rev.Of of its
	// content), which a UI passes back with --expect-rev; not in the file.
	Rev string `toml:"-" json:"-"`
}

// ProjectAgents are the agent settings of a project ([agents]): the
// profile used when neither the conversation nor its task names one, and
// the acknowledgement that lets profiles pass flags that skip a tool's
// permission checks (only per project, never global; spec §9.7).
type ProjectAgents struct {
	DefaultProfile     string `toml:"default_profile"`
	IUnderstandTheRisk bool   `toml:"i_understand_the_risk"`
	// Account is the account each tool launches on in this project
	// ([agents.account], tool = name); it wins over the global one.
	Account map[string]string `toml:"account"`
}

var (
	accountRe = regexp.MustCompile(`^[a-z0-9-]+$`)
	slugRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	nonSlugRe = regexp.MustCompile(`[^a-z0-9_-]+`)
)

// TrySlug lowercases s, replaces runs of characters outside [a-z0-9_-] with
// "-", trims "-" and "_" from both ends and truncates to 63 characters. ok is
// false (and the result empty) when nothing usable is left.
func TrySlug(s string) (string, bool) {
	s = strings.Trim(nonSlugRe.ReplaceAllString(strings.ToLower(s), "-"), "-_")
	if len(s) > 63 {
		s = strings.TrimRight(s[:63], "-_")
	}
	return s, s != ""
}

// Slug is TrySlug that falls back to "project" so the result always matches
// the id pattern.
func Slug(s string) string {
	if k, ok := TrySlug(s); ok {
		return k
	}
	return "project"
}

// Paths are the project's directories: Root first, then Dirs.
func (p Project) Paths() []string {
	return append([]string{p.Root}, p.Dirs...)
}

// DefaultRestart is the restart policy implied by a pane role.
func DefaultRestart(role string) string {
	if role == RoleService {
		return RestartOnFailure
	}
	return RestartNever
}

// ApplyDefaults fills in omitted values: session, status, root expansion
// of "~/" via home, window key/name, a default shell pane per empty window,
// and per pane role, restart, cwd, from and size.
func (p *Project) ApplyDefaults(home string) {
	if p.Session == "" {
		p.Session = p.ID
	}
	if p.Status == "" {
		p.Status = StatusActive
	}
	if p.Root == "~" {
		p.Root = home
	} else if strings.HasPrefix(p.Root, "~/") {
		p.Root = filepath.Join(home, p.Root[2:])
	}
	for i, d := range p.Dirs {
		switch {
		case d == "~":
			p.Dirs[i] = home
		case strings.HasPrefix(d, "~/"):
			p.Dirs[i] = filepath.Join(home, d[2:])
		case d != "" && !filepath.IsAbs(d) && p.Root != "":
			p.Dirs[i] = filepath.Join(p.Root, d)
		case d != "":
			p.Dirs[i] = filepath.Clean(d)
		}
	}
	for wi := range p.Windows {
		w := &p.Windows[wi]
		if w.Key == "" {
			w.Key, _ = TrySlug(w.Name)
		}
		if w.Name == "" {
			w.Name = w.Key
		}
		if len(w.Panes) == 0 {
			w.Panes = []Pane{{}}
		}
		for i := range w.Panes {
			pn := &w.Panes[i]
			if pn.Role == "" {
				pn.Role = RoleShell
			}
			if pn.Restart == "" {
				pn.Restart = DefaultRestart(pn.Role)
			}
			switch {
			case pn.Cwd == "":
				pn.Cwd = p.Root
			case strings.HasPrefix(pn.Cwd, "~"):
				// Left as written so Validate can reject it with a hint.
			case !filepath.IsAbs(pn.Cwd) && p.Root != "":
				pn.Cwd = filepath.Join(p.Root, pn.Cwd)
			}
			if i > 0 {
				if pn.From == 0 {
					pn.From = i
				}
				if pn.Size == 0 {
					pn.Size = DefaultSize
				}
			}
		}
	}
}
