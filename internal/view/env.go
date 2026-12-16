// Package view holds the read models every surface shares: the DTOs the
// CLI prints with --json and the loaders that build them. The CLI, the
// terminal UI and the web dashboard are thin layers over it; it never
// imports any of them.
package view

import (
	"context"
	"time"

	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Env is everything a loader reads the machine through. The cli fills it
// from its own seams, so tests that swap those seams reach view too.
type Env struct {
	Dirs   xdg.Dirs
	Root   fsx.Root
	Getenv func(string) string
	// Socket is the tmux server (-L name); "" is tmux's default server.
	Socket  string
	NewTmux func(socket string) (Tmux, error)
	// UsageRunner and UsageLookPath run and find ccusage. Usage calls
	// them only for a conversation with a session id whose tool reads its
	// usage from ccusage; a nil one then panics, so set both for Usage.
	UsageRunner   execx.Runner
	UsageLookPath func(string) (string, error)
	// GitRunner runs the read-only git of a task detail's changed files;
	// nil is ReadGitRunner.
	GitRunner execx.Runner
	// HubLookPath finds the AI tools the config hub renders for.
	HubLookPath func(string) (string, error)
	Now         func() time.Time
	// Doctor runs the doctor checks of scope ("" = all, else host,
	// workspace, agents, knowledge, confighub or nvim) on Socket's tmux server.
	// The cli owns the checks (they reach the host through its seams).
	Doctor func(ctx context.Context, scope string) ([]doctor.Result, error)
	// HostPlan is cairn host plan --json. The cli owns the host loader
	// (detection, sudo and the root preview reach the host through its
	// seams).
	HostPlan func(ctx context.Context) (HostPlanJSON, error)
	// Settings is cairn config explain --json: every key of the merged
	// configuration with the layer that set it.
	Settings func() ([]SettingJSON, error)
	// DevLog is the DevLog vault the home view reads (cockpit notes, the
	// daily); "" is ~/DevLog. It is never written.
	DevLog string
}

// Tmux is the part of a tmux client the read models use.
type Tmux interface {
	Snapshot(ctx context.Context) (tmux.Snapshot, error)
	PaneIdle(pid int) (bool, error)
}
