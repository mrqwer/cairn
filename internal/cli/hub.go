package cli

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/hub/hubcli"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// hubEnv is cairn's side of the shared hub/handoff commands: tokens under the state dir,
// hub.url in cairn.toml (written like cairn settings, so it is undoable).
func hubEnv() hubcli.Env {
	return hubcli.Env{
		Prog: "cairn",
		StateDir: func() (string, error) {
			dirs, err := xdg.Resolve(os.Getenv)
			return dirs.State, err
		},
		URL: func() (string, error) {
			cfg, _, err := loadConfig()
			if err != nil {
				return "", err
			}
			return cfg.Hub.URL, nil
		},
		SetURL: func(cmd *cobra.Command, url string) error {
			return writeSetting(cmd, "hub.url", url, false, nil, false)
		},
	}
}

// newHubCmds is cairn hub and cairn handoff.
func newHubCmds() []*cobra.Command { return hubcli.NewCmds(hubEnv()) }
