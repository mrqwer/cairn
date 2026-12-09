package cli

import (
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/xdg"
)

// envFor is the view environment over dirs, filled from the cli seams as
// they are set now (tests swap them), with tmux's default server.
func envFor(dirs xdg.Dirs) view.Env {
	return view.Env{
		Dirs:          dirs,
		Root:          wsRoot,
		Getenv:        os.Getenv,
		NewTmux:       func(socket string) (view.Tmux, error) { return newDriver(socket) },
		UsageRunner:   usageRunner,
		UsageLookPath: usageLookPath,
		HubLookPath:   hubLookPath,
		Now:           time.Now,
	}
}

// baseEnv resolves the XDG dirs and returns envFor them.
func baseEnv() (view.Env, error) {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return view.Env{}, err
	}
	return envFor(dirs), nil
}

// viewEnv is baseEnv on the tmux server cmd names (--socket, else
// $CAIRN_TMUX_SOCKET).
func viewEnv(cmd *cobra.Command) (view.Env, error) {
	e, err := baseEnv()
	if err != nil {
		return e, err
	}
	e.Socket = socketName(cmd)
	return e, nil
}
