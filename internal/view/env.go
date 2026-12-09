// Package view holds the read models every surface shares: the DTOs the
// CLI prints with --json and the loaders that build them. The CLI, the
// terminal UI and the web dashboard are thin layers over it; it never
// imports any of them.
package view

import (
	"context"
	"time"

	"github.com/mrqwer/cairn/internal/execx"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/tmux"
	"github.com/mrqwer/cairn/internal/xdg"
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
	// UsageRunner and UsageLookPath run and find ccusage.
	UsageRunner   execx.Runner
	UsageLookPath func(string) (string, error)
	// HubLookPath finds the AI tools the config hub renders for.
	HubLookPath func(string) (string, error)
	Now         func() time.Time
}

// Tmux is the part of a tmux client the read models use.
type Tmux interface {
	Snapshot(ctx context.Context) (tmux.Snapshot, error)
	PaneIdle(pid int) (bool, error)
}
