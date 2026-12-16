package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/host"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/plan"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

func newTmuxCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "tmux", Short: "Manage the tmux server integration"}
	svc := &cobra.Command{Use: "service", Short: "Optional user service: tmux server plus restore on login"}
	svc.AddCommand(newSvcInstallCmd(), newSvcUninstallCmd(), newSvcStatusCmd())
	cmd.AddCommand(svc, newTmuxSyncEnvCmd(), newTmuxHooksCmd())
	return cmd
}

// sessionEnvRunner reads the systemd user manager's environment (a seam
// for tests).
var sessionEnvRunner execx.Runner = execx.OSRunner{}

// syncSessionEnv copies the display variables of the user session
// (workspace.SessionEnv) into this process, so a tmux server it starts
// inherits them, and, when serverUp, into the server's global environment.
// It returns the names set. On macOS there is nothing to copy: pbcopy
// and pbpaste reach the pasteboard from any tmux pane as they are.
func syncSessionEnv(ctx context.Context, drv wsDriver, serverUp bool) ([]string, error) {
	if launchd() {
		return nil, nil
	}
	env := workspace.SessionEnv(ctx, sessionEnvRunner, os.LookupEnv)
	var names []string
	for _, k := range workspace.SessionEnvVars {
		v, ok := env[k]
		if !ok {
			continue
		}
		_ = os.Setenv(k, v)
		if serverUp {
			if err := drv.SetEnvironment(ctx, k, v); err != nil {
				return names, err
			}
		}
		names = append(names, k)
	}
	return names, nil
}

func newTmuxSyncEnvCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "sync-env",
		Short: "Copy the graphical session's display variables into the tmux server (clipboard in panes)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			drv, err := newDriver(socketName(cmd))
			if err != nil {
				return err
			}
			names, err := syncSessionEnv(ctxOf(cmd), drv, true)
			if err != nil {
				return err
			}
			if launchd() {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "macOS: pbcopy and pbpaste work in tmux panes without display variables; nothing copied")
				return nil
			}
			if len(names) == 0 {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "no display variables are set; nothing copied")
				return nil
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "set %s\n", strings.Join(names, " "))
			return nil
		},
	}
}

// serviceOS selects the service manager: launch agents on darwin,
// systemd user units elsewhere (a seam for tests).
var serviceOS = runtime.GOOS

// launchd reports whether the services are macOS launch agents.
func launchd() bool { return serviceOS == "darwin" }

// launchctl runs launchctl argv (from workspace.Launchctl*) through
// hostRunner.
func launchctl(ctx context.Context, argv []string) error {
	_, err := hostRunner.Run(ctx, argv[0], argv[1:]...)
	return err
}

// launchctlRetry is how often and how long apart a bootstrap is retried
// when launchd still tears the old job down ("5: Input/output error").
var (
	launchctlTries      = 3
	launchctlRetryDelay = 300 * time.Millisecond
)

// agentLoaded reports whether launchd has the agent label loaded.
func agentLoaded(ctx context.Context, label string) bool {
	_, err := hostRunner.Run(ctx, "launchctl", "print", workspace.LaunchctlDomain(os.Getuid())+"/"+label)
	return err == nil
}

// bootstrapAgent loads the agent plist, retrying while launchd answers
// with error 5 (the job of a bootout just before is still going away).
// The error names the command to run by hand.
func bootstrapAgent(ctx context.Context, plist string) error {
	argv := workspace.LaunchctlBootstrap(os.Getuid(), plist)
	var out []byte
	var err error
	for i := 0; i < launchctlTries; i++ {
		if i > 0 {
			time.Sleep(launchctlRetryDelay)
		}
		if out, err = hostRunner.Run(ctx, argv[0], argv[1:]...); err == nil {
			return nil
		}
		if !strings.Contains(err.Error(), "exit status 5") && !strings.Contains(string(out), "Input/output error") {
			break
		}
	}
	return fmt.Errorf("the agent file is written, but launchctl could not load it (%v); load it by hand: %s", err, strings.Join(argv, " "))
}

// serviceUnits is the state of the tmux service's units or launch agents.
func serviceUnits(ctx context.Context, dirs xdg.Dirs) []workspace.UnitStatus {
	if launchd() {
		return workspace.QueryAgents(ctx, hostRunner, wsRoot, workspace.LaunchAgentsDir(dirs.Home), os.Getuid(), workspace.LaunchdTmux, workspace.LaunchdUp)
	}
	return workspace.QueryUnits(ctx, hostRunner, wsRoot, host.UserUnitDir(dirs))
}

// serviceUninstallPlan removes what inv records; launch agents need no
// systemd reload.
func serviceUninstallPlan(inv *inventory.Inventory) plan.Plan {
	p := host.UninstallPlan(nil, inv)
	if launchd() {
		p.Actions = slices.DeleteFunc(p.Actions, func(a plan.Action) bool { return a.Kind == plan.RunCommand && a.Cmd[0] == "systemctl" })
	}
	return p
}

// graphicalSession reports whether the user session has an active
// graphical-session.target (a desktop session is logged in). Never on
// macOS, which has no systemd.
func graphicalSession(ctx context.Context) bool {
	if launchd() {
		return false
	}
	out, err := hostRunner.Run(ctx, "systemctl", "--user", "list-units", "--type=target", "--state=active", "--plain", "--no-legend")
	if err != nil {
		return false
	}
	for _, l := range strings.Split(string(out), "\n") {
		if f := strings.Fields(l); len(f) > 0 && f[0] == "graphical-session.target" {
			return true
		}
	}
	return false
}

// svcState is the user-side environment of the tmux service commands.
type svcState struct {
	dirs    xdg.Dirs
	unitDir string
	invPath string
	inv     *inventory.Inventory
	env     plan.Env
}

func loadSvc() (*svcState, error) { return loadSvcIn("workspace") }

// loadSvcIn is the service environment whose inventory and backups are
// under <state>/<sub>: each service set has its own, so removing one
// never touches another's files.
func loadSvcIn(sub string) (*svcState, error) {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return nil, err
	}
	invPath := filepath.Join(dirs.State, sub, "managed.json")
	inv, err := inventory.Load(wsRoot, invPath)
	if err != nil {
		return nil, err
	}
	unitDir := host.UserUnitDir(dirs)
	if launchd() {
		unitDir = workspace.LaunchAgentsDir(dirs.Home)
	}
	return &svcState{
		dirs: dirs, unitDir: unitDir, invPath: invPath, inv: inv,
		env: plan.Env{
			Root: wsRoot, Runner: hostRunner, UserInv: inv, UserInvPath: invPath,
			UserBackupDir: filepath.Join(dirs.State, sub, "backup"),
		},
	}, nil
}

func (s *svcState) render(w io.Writer, p plan.Plan, title string) {
	if st, ok := styleFor(w); ok {
		plan.RenderSection(w, p, st, title, "", s.dirs.Home)
		return
	}
	if len(p.Pending()) > 0 {
		plan.Render(w, p)
		return
	}
	_, _ = fmt.Fprintln(w, "nothing to do")
}

// applyPlan shows p, confirms unless yes, then applies it user-side;
// applied is false when there was nothing to do or the user declined.
func (s *svcState) applyPlan(cmd *cobra.Command, p plan.Plan, title string, yes, force bool) (applied bool, err error) {
	out := cmd.OutOrStdout()
	s.render(out, p, title)
	if len(p.Pending()) == 0 {
		return false, nil
	}
	if !yes {
		ok, err := confirm(ctxOf(cmd), cmd.InOrStdin(), out)
		if err != nil {
			return false, err
		}
		if !ok {
			_, _ = fmt.Fprintln(out, "aborted, nothing changed")
			return false, nil
		}
	}
	return true, plan.Apply(ctxOf(cmd), p, s.env, plan.Options{UserOnly: true, Force: force})
}

// recordedSocket is the socket of the installed, cairn-managed unit.
// recorded is false when the inventory has no such unit. known is false when
// it has one but the file is missing or unreadable, so the socket it was
// installed for cannot be told.
func (s *svcState) recordedSocket() (socket string, recorded, known bool) {
	path := filepath.Join(s.unitDir, s.tmuxFile())
	if _, ok := s.inv.Get(path); !ok {
		return "", false, false
	}
	b, err := wsRoot.ReadFile(path)
	if err != nil {
		return "", true, false
	}
	if launchd() {
		return workspace.RecordedPlistSocket(b), true, true
	}
	return workspace.RecordedSocket(b), true, true
}

// tmuxFile is the file name of the tmux unit or launch agent.
func (s *svcState) tmuxFile() string {
	if launchd() {
		return workspace.PlistName(workspace.LaunchdTmux)
	}
	return workspace.TmuxUnit
}

func socketLabel(s string) string {
	if s == "" {
		return "(default)"
	}
	return s
}

func newSvcInstallCmd() *cobra.Command {
	var yes, force bool
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install and enable cairn-tmux.service and cairn-up.service (nothing is started)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			self, err := selfPath()
			if err != nil {
				return err
			}
			socket := socketName(cmd)
			if err := workspace.CheckServiceInput(self, socket); err != nil {
				return err
			}
			s, err := loadSvc()
			if err != nil {
				return err
			}
			acts := workspace.ServiceActions(self, socket, s.unitDir, graphicalSession(ctxOf(cmd)))
			if launchd() {
				acts = workspace.LaunchdActions(self, socket, s.unitDir, os.Getenv("PATH"))
			}
			p := plan.Resolve(acts, wsRoot, s.inv)
			switch old, recorded, known := s.recordedSocket(); {
			case recorded && !known:
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "replaces the recorded units whose socket is unknown (%s is missing or unreadable); the new units run %s\n",
					s.tmuxFile(), socketLabel(socket))
				if yes && !force {
					return fmt.Errorf("the socket of the existing units is unknown (%s is missing or unreadable); re-run with --force or without --yes to replace them", s.tmuxFile())
				}
			case recorded && old != socket:
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "replaces units for socket %s (the new units run %s)\n", socketLabel(old), socketLabel(socket))
				if yes && !force {
					return fmt.Errorf("existing units were installed for socket %s; re-run with --force or without --yes to replace them", socketLabel(old))
				}
			}
			applied, err := s.applyPlan(cmd, p, "tmux user service", yes, force)
			if err != nil {
				return err
			}
			if applied {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "installed and enabled; it starts at your next login (nothing was started now)")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "apply without asking")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite unit files changed by hand (a backup is kept)")
	return cmd
}

func newSvcUninstallCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Disable the units and remove exactly the files cairn recorded",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := loadSvc()
			if err != nil {
				return err
			}
			p := serviceUninstallPlan(s.inv)
			if len(p.Actions) == 0 {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "nothing to uninstall")
				return nil
			}
			applied, err := s.applyPlan(cmd, p, "remove tmux user service", yes, false)
			if err == nil && applied && launchd() {
				// Unloaded so the jobs are gone now, not at the next
				// logout; the tmux server itself keeps running.
				for _, l := range []string{workspace.LaunchdTmux, workspace.LaunchdUp} {
					_ = launchctl(ctxOf(cmd), workspace.LaunchctlBootout(os.Getuid(), l))
				}
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "apply without asking")
	return cmd
}

func newSvcStatusCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show whether the service units exist, are enabled and active",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := loadSvc()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			units := serviceUnits(ctxOf(cmd), s.dirs)
			if asJSON {
				return writeJSON(out, view.Units(units))
			}
			for _, u := range units {
				printUnit(out, u)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the units as JSON")
	return cmd
}
