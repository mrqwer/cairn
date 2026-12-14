package cli

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/host"
	"github.com/mrqwer/cairn/internal/plan"
	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/workspace"
	"github.com/mrqwer/cairn/internal/xdg"
)

func newWebServiceCmd() *cobra.Command {
	svc := &cobra.Command{Use: "service", Short: "Keep cairn web running: a systemd user service on a fixed loopback port"}
	svc.AddCommand(newWebSvcInstallCmd(), newWebSvcUninstallCmd(), newWebSvcStatusCmd())
	return svc
}

// webServicePort is ui.web.port, else workspace.DefaultWebPort.
func webServicePort(dirs xdg.Dirs) (int, error) {
	port, _, err := configWeb(dirs)
	if err != nil {
		return 0, err
	}
	if port == 0 {
		port = workspace.DefaultWebPort
	}
	return port, nil
}

func newWebSvcInstallCmd() *cobra.Command {
	var yes, force bool
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install, enable and start cairn-web.service (127.0.0.1, port ui.web.port or 7878)",
		Long: `Install cairn-web.service: cairn web on 127.0.0.1 at ui.web.port (7878 when it
is 0), for --socket (or $CAIRN_TMUX_SOCKET), restarted when it fails, its
token kept in <state>/web/token so open pages stay signed in across
restarts. It is enabled and (re)started now. cairn web --url prints its URL.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			self, err := selfPath()
			if err != nil {
				return err
			}
			socket := socketName(cmd)
			if err := workspace.CheckServiceInput(self, socket); err != nil {
				return err
			}
			s, err := loadSvcIn("web")
			if err != nil {
				return err
			}
			port, err := webServicePort(s.dirs)
			if err != nil {
				return err
			}
			acts := workspace.WebServiceActions(self, socket, s.unitDir, port, graphicalSession(ctxOf(cmd)))
			applied, err := s.applyPlan(cmd, plan.Resolve(acts, wsRoot, s.inv), "web user service", yes, force)
			if err != nil {
				return err
			}
			if applied {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "installed, enabled and started on 127.0.0.1:%d; its URL: cairn web --url\n", port)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "apply without asking")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite a unit file changed by hand (a backup is kept)")
	return cmd
}

func newWebSvcUninstallCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Stop and disable cairn-web.service and remove exactly the files cairn recorded",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := loadSvcIn("web")
			if err != nil {
				return err
			}
			p := host.UninstallPlan(nil, s.inv)
			if len(p.Actions) == 0 {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "nothing to uninstall")
				return nil
			}
			applied, err := s.applyPlan(cmd, p, "remove web user service", yes, false)
			if err == nil && applied {
				// Disabled and its file gone: the running server stops too.
				if _, serr := hostRunner.Run(ctxOf(cmd), "systemctl", "--user", "stop", workspace.WebUnit); serr != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "cannot stop %s: %v\n", workspace.WebUnit, serr)
				}
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "apply without asking")
	return cmd
}

func newWebSvcStatusCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show whether cairn-web.service exists, is enabled and active",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := loadSvcIn("web")
			if err != nil {
				return err
			}
			ctx := ctxOf(cmd)
			u := workspace.UnitStatus{Unit: workspace.WebUnit, File: wsRoot.Exists(filepath.Join(s.unitDir, workspace.WebUnit))}
			q := func(verb string) string {
				o, _ := hostRunner.Run(ctx, "systemctl", "--user", verb, workspace.WebUnit)
				return workspace.ParseUnitState(o)
			}
			u.Enabled, u.Active = q("is-enabled"), q("is-active")
			out := cmd.OutOrStdout()
			if asJSON {
				return writeJSON(out, view.Units([]workspace.UnitStatus{u}))
			}
			file := "missing"
			if u.File {
				file = "present"
			}
			_, _ = fmt.Fprintf(out, "%-20s file: %-8s enabled: %-10s active: %s\n", u.Unit, file, u.Enabled, u.Active)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the unit as JSON")
	return cmd
}
