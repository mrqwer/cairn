package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/detect"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/host"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/plan"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// hostDesired returns the user-level actions of the apply plan (a seam for
// tests). Root-level actions come only from plan.RootBuilder, so apply-root
// can regenerate them itself.
var hostDesired = func(_ context.Context, cfg *config.Config, sys detect.System, self string) ([]plan.Action, error) {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return nil, err
	}
	return host.UserActions(cfg, sys, self, host.UserUnitDir(dirs), dirs, projectRoots(dirs))
}

// The root builder is registered here and nowhere else: it reads the system
// through sysRoot at call time, so apply-root and the user-side preview use
// the same policies.
func init() {
	plan.RootBuilder = func(mode string, h config.Host, sys detect.System, self string) ([]plan.Action, error) {
		return host.Builder{Root: sysRoot, Probes: sleepProbes(sys)}.Build(mode, h, sys, self)
	}
	plan.RootNotes = func(mode string, h config.Host, sys detect.System) []string {
		return host.Builder{Root: sysRoot, Probes: sleepProbes(sys)}.Notes(mode, h, sys)
	}
}

// detectSystem, checkSelf and runSudo are seams for tests.
var (
	detectSystem = func(ctx context.Context) (detect.System, error) {
		return detect.Detect(ctx, sysRoot, execx.OSRunner{}, os.Getenv)
	}
	checkSelf = plan.CheckSelfOwnership
	runSudo   = sudoApplyRoot
	exePath   = os.Executable
	// hostRunner runs the user side's commands (systemctl --user, gsettings).
	hostRunner execx.Runner = execx.OSRunner{}
)

var sysRoot = fsx.Root{Dir: "/"}

// hostState is everything the user-side host commands need.
type hostState struct {
	cfg  *config.Config
	self string
	env  plan.Env
	user plan.Plan // user-level actions, resolved
	root plan.Plan // preview of root's plan
	sys  detect.System
	// stale: the root-side host config snapshot differs from cfg.Host.
	stale bool
	// prov is the provenance of cfg's keys (nil when the caller did not
	// load the config itself).
	prov config.Provenance
}

func ctxOf(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// checkSelfPath rejects binary paths that cannot be embedded safely.
func checkSelfPath(p string) error { return plan.CheckSelfPath(p) }

func selfPath() (string, error) {
	exe, err := exePath()
	if err != nil {
		return "", err
	}
	p, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	if err := checkSelfPath(p); err != nil {
		return "", err
	}
	return p, nil
}

func loadValidConfig() (*config.Config, error) {
	cfg, _, err := loadValidConfigProv()
	return cfg, err
}

// loadValidConfigProv is loadValidConfig with the provenance of each key.
func loadValidConfigProv() (*config.Config, config.Provenance, error) {
	cfg, prov, err := loadConfig()
	if err != nil {
		return nil, nil, err
	}
	if errs := cfg.Validate(); len(errs) > 0 {
		all := make([]error, len(errs))
		for i, e := range errs {
			all[i] = e
		}
		return nil, nil, fmt.Errorf("configuration is invalid: %w", errors.Join(all...))
	}
	return cfg, prov, nil
}

func loadHost(ctx context.Context, mode string) (*hostState, error) {
	cfg, prov, err := loadValidConfigProv()
	if err != nil {
		return nil, err
	}
	sys, err := detectSystem(ctx)
	if err != nil {
		return nil, err
	}
	hs, err := resolveHost(ctx, cfg, sys, mode)
	if err != nil {
		return nil, err
	}
	hs.prov = prov
	return hs, nil
}

// resolveHost resolves both sides of mode for a valid cfg and detected sys.
func resolveHost(ctx context.Context, cfg *config.Config, sys detect.System, mode string) (*hostState, error) {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return nil, err
	}
	self, err := selfPath()
	if err != nil {
		return nil, err
	}
	userInvPath := filepath.Join(dirs.State, "host", "managed.json")
	userInv, err := inventory.Load(sysRoot, userInvPath)
	if err != nil {
		return nil, err
	}
	sysInv, err := inventory.Load(sysRoot, plan.SysInventoryPath)
	if err != nil {
		return nil, err
	}
	var desired []plan.Action
	switch mode {
	case plan.ModeApply:
		if desired, err = hostDesired(ctx, cfg, sys, self); err != nil {
			return nil, err
		}
		// Units of a removed or renamed backup target (or WIP turned off)
		// are disabled and removed, from what the inventory records.
		desired = host.WithStale(desired, userInv)
	case plan.ModeUninstall:
		desired = host.UninstallPlan(nil, userInv).Actions
	}
	env := plan.Env{
		Root: sysRoot, Runner: hostRunner,
		UserInv: userInv, SysInv: sysInv,
		UserInvPath: userInvPath, SysInvPath: plan.SysInventoryPath,
		UserBackupDir: filepath.Join(dirs.State, "host", "backup"),
	}
	user, root, err := host.PlanBoth(mode, cfg.Host, sys, self, desired, env, env)
	if err != nil {
		return nil, err
	}
	return &hostState{
		cfg: cfg, self: self, env: env, user: user, root: root, sys: sys,
		stale: mode == plan.ModeApply && plan.SnapshotStale(sysRoot, cfg.Host),
	}, nil
}

// rootStep reports whether the privileged step must run: whenever root has
// any action for this config (R11: never skipped on the strength of the
// user-side preview, which cannot see root-only facts) or the snapshot is
// stale.
func (hs *hostState) rootStep() bool { return len(hs.root.Actions) > 0 || hs.stale }

func (hs *hostState) renderUser(w io.Writer) {
	if st, ok := styleFor(w); ok {
		plan.RenderSection(w, hs.user, st, "your account", "", homeDir())
		return
	}
	if len(hs.user.Pending()) > 0 {
		plan.Render(w, hs.user)
		return
	}
	_, _ = fmt.Fprintln(w, "user-level: nothing to do")
}

// renderRootPreview shows the user side's guess at the root plan. Root
// recomputes it with its own view of the system and confirms it itself.
func (hs *hostState) renderRootPreview(w io.Writer) {
	if st, ok := styleFor(w); ok {
		plan.RenderSection(w, hs.root, st, "system (needs root)", "preview — root computes the exact plan", "")
		if hs.stale {
			_, _ = fmt.Fprintf(w, "  %s %s %s\n", st.Yellow("~"), st.Dim(ui.Pad("file", 7)), plan.HostConfigPath+st.Dim("  saved copy of your settings for root-side checks"))
		}
		_, _ = fmt.Fprintln(w)
		return
	}
	_, _ = fmt.Fprintln(w, "preview (exact plan is computed by root at apply time):")
	if len(hs.root.Pending()) > 0 {
		plan.Render(w, hs.root)
	} else if !hs.stale {
		_, _ = fmt.Fprintln(w, "needs root: nothing to do")
	}
	if hs.stale {
		_, _ = fmt.Fprintf(w, "needs root: update host config snapshot %s\n", plan.HostConfigPath)
	}
}

// blockerTimeout bounds the sleep checks printed by plan and apply.
var blockerTimeout = 10 * time.Second

// renderSleepBlockers runs the user-side sleep checks (best effort) and
// prints each critical one as a reason hibernation will be refused at sleep
// entry. It never fails the command.
func (hs *hostState) renderSleepBlockers(ctx context.Context, w io.Writer) {
	rs := hs.sleepBlockers(ctx)
	if st, ok := styleFor(w); ok {
		for _, r := range rs {
			if r.Status == doctor.Crit {
				_, _ = fmt.Fprintf(w, " %s %s\n     %s\n     %s %s\n\n", st.Red("✗"), st.Bold("Hibernation will be refused at sleep entry"), r.Title, st.Cyan("→"), st.Cyan(r.Fix))
			}
		}
		return
	}
	for _, r := range rs {
		if r.Status == doctor.Crit {
			_, _ = fmt.Fprintf(w, "hibernation will be refused at sleep entry until: %s — %s\n", r.Title, r.Fix)
		}
	}
}

// sleepBlockers runs the user-side sleep checks (best effort, bounded by
// blockerTimeout): nil when they did not finish.
func (hs *hostState) sleepBlockers(ctx context.Context) []doctor.Result {
	rs, err := bounded(ctx, blockerTimeout, func(ctx context.Context) ([]doctor.Result, error) {
		return doctor.Run(ctx, userSleepChecks(hs.cfg.Host.Sleep, hs.sys)), nil
	})
	if err != nil {
		return nil
	}
	return rs
}

// hostPlanJSON is host plan --json of hs: the host.sleep settings, both
// sides' actions (root's as previewed here) grouped by policy, the critical
// sleep checks as "<title> — <fix>" and whether root's snapshot is stale.
func hostPlanJSON(ctx context.Context, hs *hostState) view.HostPlanJSON {
	out := view.HostPlanJSON{Sleep: []view.SettingJSON{}, Actions: view.HostActions(byPolicy(hs.user.Actions)),
		Root: view.HostActions(byPolicy(hs.root.Actions)), Blockers: []string{}, Stale: hs.stale}
	for _, k := range config.Keys() {
		if strings.HasPrefix(k, "host.sleep.") {
			out.Sleep = append(out.Sleep, view.Setting(hs.cfg, hs.prov, k))
		}
	}
	for _, r := range hs.sleepBlockers(ctx) {
		if r.Status == doctor.Crit {
			out.Blockers = append(out.Blockers, view.Safe(r.Title+" — "+r.Fix))
		}
	}
	return out
}

// byPolicy orders acts by policy (sleep, disk, backup, wip, ...) in the
// order each policy first appears, keeping the order within a policy.
// Actions without a policy, such as daemon-reloads, come last.
func byPolicy(acts []plan.Action) []plan.Action {
	rank := map[string]int{"": len(acts)}
	for _, a := range acts {
		if _, ok := rank[a.Policy]; !ok {
			rank[a.Policy] = len(rank)
		}
	}
	out := slices.Clone(acts)
	slices.SortStableFunc(out, func(a, b plan.Action) int { return rank[a.Policy] - rank[b.Policy] })
	return out
}

// envHostPlan is host plan --json as the view environment's HostPlan.
func envHostPlan(ctx context.Context) (view.HostPlanJSON, error) {
	hs, err := loadHost(ctx, plan.ModeApply)
	if err != nil {
		return view.HostPlanJSON{}, err
	}
	return hostPlanJSON(ctx, hs), nil
}

// confirm asks whether to apply; see ask for the Ctrl-C behaviour.
func confirm(ctx context.Context, in io.Reader, out io.Writer) (bool, error) {
	return ask(ctx, in, out, "Apply these changes?")
}

// sudoApplyRoot runs `sudo <self> host apply-root --mode <m> [--yes]
// [--force]` with the request on stdin; sudo and apply-root's confirmation
// both use the terminal directly. This is the one place that uses os/exec
// instead of execx.Runner: sudo needs the terminal and the root side's output
// should stream to the user, while Runner only returns combined output after
// exit. The logic it triggers (plan.ApplyRoot) is Runner-based and tested.
func sudoApplyRoot(ctx context.Context, cmd *cobra.Command, self, mode string, yes, force bool, request []byte) error {
	args := []string{self, "host", "apply-root", "--mode", mode}
	if yes {
		args = append(args, "--yes")
	}
	if force {
		args = append(args, "--force")
	}
	// Never killed through ctx: a SIGTERM to cairn must not cut the root
	// side off halfway. sudo stays in the terminal's foreground process
	// group, so a Ctrl-C reaches it (and apply-root) directly, as before.
	c := exec.CommandContext(context.WithoutCancel(ctx), "sudo", args...)
	c.Stdin, c.Stdout, c.Stderr = bytes.NewReader(request), cmd.OutOrStdout(), cmd.ErrOrStderr()
	if err := c.Run(); err != nil {
		return fmt.Errorf("sudo %s host apply-root: %w", self, err)
	}
	return nil
}

func newHostCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "host", Short: "Manage host settings"}
	cmd.AddCommand(newHostPlanCmd(), newHostApplyCmd(), newHostUninstallCmd(), newHostRepairCmd(),
		newHostApplyRootCmd(), newSleepCheckCmd(), newRecordSleepCmd(), newBootCheckCmd(), newNotifyCmd(), newDiskCleanCmd(), newDiskWatchCmd(), newHostBackupCmd())
	cmd.AddCommand(newWipSnapshotCmd())
	return cmd
}

func newHostPlanCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Show what cairn host apply would change",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			hs, err := loadHost(ctxOf(cmd), plan.ModeApply)
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), hostPlanJSON(ctxOf(cmd), hs))
			}
			if st, ok := styleFor(cmd.OutOrStdout()); ok {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "\n %s %s\n", st.Bold("cairn host plan"), st.Dim("· preview only, nothing is changed"))
			}
			hs.renderUser(cmd.OutOrStdout())
			hs.renderRootPreview(cmd.OutOrStdout())
			for _, n := range plan.RootNotes(plan.ModeApply, hs.cfg.Host, hs.sys) {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "note: %s\n", n)
			}
			hs.renderSleepBlockers(ctxOf(cmd), cmd.OutOrStdout())
			if st, ok := styleFor(cmd.OutOrStdout()); ok {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), " %s %s\n\n", st.Dim("To apply:"), st.Cyan("cairn host apply"))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the plan as JSON (file bodies redacted)")
	return cmd
}

// runHostOp is apply and uninstall: show the user plan, validate the request
// and root's preview, confirm the user side, then run both through
// host.ApplyBoth (on apply the privileged step first, user actions only after
// it succeeded). The privileged step always runs when root has anything for
// this config; root shows and confirms its own plan.
func runHostOp(cmd *cobra.Command, mode string, yes, force bool) error {
	ctx := ctxOf(cmd)
	hs, err := loadHost(ctx, mode)
	if err != nil {
		return err
	}
	hs.renderUser(cmd.OutOrStdout())
	if mode == plan.ModeApply {
		hs.renderSleepBlockers(ctx, cmd.OutOrStdout())
	}
	userNeeded := len(hs.user.Pending()) > 0
	rootNeeded := hs.rootStep()
	if mode == plan.ModeUninstall && !rootNeeded {
		// Root prints these itself when its step runs.
		for _, n := range plan.RootNotes(mode, hs.cfg.Host, hs.sys) {
			cmd.Printf("note: %s\n", n)
		}
	}
	if !userNeeded && !rootNeeded {
		return nil
	}
	if m := hs.user.ModifiedPaths(); len(m) > 0 && !force {
		return fmt.Errorf("%w: %s", plan.ErrModifiedByUser, strings.Join(m, ", "))
	}
	req := plan.NewRootRequest(mode, hs.cfg.Host)
	if err := host.CheckRootPreview(req, hs.root); err != nil {
		return err
	}
	if rootNeeded {
		if err := checkSelf(sysRoot, hs.self); err != nil {
			return err
		}
	}
	if userNeeded && !yes {
		ok, err := confirm(ctx, cmd.InOrStdin(), cmd.OutOrStdout())
		if err != nil {
			return err
		}
		if !ok {
			cmd.Println("aborted")
			return nil
		}
	}
	var priv host.Privileged
	if rootNeeded {
		cmd.Println("Root changes will be shown and confirmed by the privileged step.")
		priv = sudoPrivileged(cmd, hs.self, yes, force)
	}
	return host.ApplyBoth(ctx, hs.user, hs.root, hs.env, req, force, priv)
}

func sudoPrivileged(cmd *cobra.Command, self string, yes, force bool) host.Privileged {
	return func(ctx context.Context, req plan.RootRequest) error {
		data, err := json.Marshal(req)
		if err != nil {
			return err
		}
		return runSudo(ctx, cmd, self, req.Mode, yes, force, data)
	}
}

func newHostApplyCmd() *cobra.Command {
	var yes, force bool
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Apply the host plan (root parts through sudo)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runHostOp(cmd, plan.ModeApply, yes, force)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite managed files modified by hand (a backup is kept)")
	return cmd
}

func newHostUninstallCmd() *cobra.Command {
	var yes, force bool
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Remove everything cairn host manages and restore what it replaced",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runHostOp(cmd, plan.ModeUninstall, yes, force)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	cmd.Flags().BoolVar(&force, "force", false, "remove managed files modified by hand (a backup is kept)")
	return cmd
}

func newHostRepairCmd() *cobra.Command {
	var yes, force bool
	cmd := &cobra.Command{
		Use:   "repair",
		Short: "Remove conflicting hibernate hooks and fix boot entry resume settings (through sudo)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadValidConfig()
			if err != nil {
				return err
			}
			self, err := selfPath()
			if err != nil {
				return err
			}
			if err := checkSelf(sysRoot, self); err != nil {
				return err
			}
			cmd.Println("The repair plan is computed, shown and confirmed by the privileged step.")
			return sudoPrivileged(cmd, self, yes, force)(ctxOf(cmd), plan.NewRootRequest(plan.ModeRepair, cfg.Host))
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	cmd.Flags().BoolVar(&force, "force", false, "rewrite boot entries changed since the last repair (a backup is kept)")
	return cmd
}

// newHostApplyRootCmd is the root half of apply, uninstall and repair. It
// runs under sudo and reads neither XDG directories nor config files. Its
// only unprivileged input is a small request on stdin (mode, host config).
// It regenerates the actions with its own detection, prints them and asks
// on /dev/tty (never stdin) unless --yes.
func newHostApplyRootCmd() *cobra.Command {
	var mode string
	var yes, force bool
	cmd := &cobra.Command{
		Use:    "apply-root",
		Short:  "Apply the root part of a host plan (run by cairn host apply)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if os.Geteuid() != 0 {
				return errors.New("apply-root must run as root; use cairn host apply")
			}
			self, err := selfPath()
			if err != nil {
				return err
			}
			if err := checkSelf(sysRoot, self); err != nil {
				return err
			}
			req, err := plan.ReadRootRequest(cmd.InOrStdin())
			if err != nil {
				return err
			}
			if req.Mode != mode {
				return fmt.Errorf("request mode %q does not match --mode %q", req.Mode, mode)
			}
			ctx := ctxOf(cmd)
			sys, err := detectSystem(ctx)
			if err != nil {
				return err
			}
			env := plan.Env{Root: sysRoot, Runner: execx.OSRunner{}}
			opts := plan.RootOptions{Yes: yes, Force: force, Sys: sys, Self: self, Out: cmd.ErrOrStderr()}
			if !yes {
				// stdin carries the request; the answer comes from the terminal.
				if tty, err := os.Open("/dev/tty"); err == nil {
					defer func() { _ = tty.Close() }()
					opts.TTY = tty
				}
			}
			return host.ApplyRootSide(ctx, req, env, opts)
		},
	}
	cmd.Flags().StringVar(&mode, "mode", "", "plan mode (apply, repair or uninstall)")
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite managed files modified by hand")
	_ = cmd.MarkFlagRequired("mode")
	return cmd
}
