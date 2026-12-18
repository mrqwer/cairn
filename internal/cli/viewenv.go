package cli

import (
	"context"
	"os"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/doctor"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/workspace"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// envFor is the view environment over dirs, filled from the cli seams as
// they are set now (tests swap them), with tmux's default server.
func envFor(dirs xdg.Dirs) view.Env {
	e := view.Env{
		Dirs:          dirs,
		Root:          wsRoot,
		Getenv:        os.Getenv,
		NewTmux:       func(socket string) (view.Tmux, error) { return newDriver(socket) },
		UsageRunner:   usageRunner,
		UsageLookPath: usageLookPath,
		Now:           time.Now,
		Settings:      envSettings,
	}
	return withSocket(e, "")
}

// envDoctor is doctorResults. It is set in init: the doctor checks load
// the workspace through envFor, so a direct reference would be an
// initialization cycle of the package's check variables.
var envDoctor func(ctx context.Context, socket, scope string) ([]doctor.Result, error)

func init() { envDoctor = doctorResults }

// withSocket is e on tmux server socket ("" = the default server); the
// doctor's workspace checks read the same server.
func withSocket(e view.Env, socket string) view.Env {
	e.Socket = socket
	e.Doctor = func(ctx context.Context, scope string) ([]doctor.Result, error) {
		return envDoctor(ctx, socket, scope)
	}
	return e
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
	return withSocket(e, socketName(cmd)), nil
}

// envSettings is config explain --json of every key.
func envSettings() ([]view.SettingJSON, error) {
	cfg, prov, err := loadConfig()
	if err != nil {
		return nil, err
	}
	return view.Settings(cfg, prov), nil
}

// notesShown reports whether the views show DevLog notes: a project names
// a note, or the DevLog project registry exists.
func notesShown() bool {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return false
	}
	ws, err := loadWorkspace()
	if err != nil {
		return wsRoot.Exists(envFor(dirs).RegistryPath())
	}
	return notesUsed(dirs, ws.Projects)
}

// notesUsed reports whether a project names a note or the DevLog
// registry exists: only then do the notes parts show.
func notesUsed(dirs xdg.Dirs, ps []workspace.Project) bool {
	return slices.ContainsFunc(ps, func(p workspace.Project) bool { return p.Note != "" }) ||
		wsRoot.Exists(envFor(dirs).RegistryPath())
}
