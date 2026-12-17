package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/detect"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/host"
	"github.com/mrqwer/cairn/v3/internal/host/backup"
	"github.com/mrqwer/cairn/v3/internal/host/disk"
	"github.com/mrqwer/cairn/v3/internal/host/gpu"
	"github.com/mrqwer/cairn/v3/internal/host/sleep"
	"github.com/mrqwer/cairn/v3/internal/host/units"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/modules"
	"github.com/mrqwer/cairn/v3/internal/plan"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"github.com/mrqwer/cairn/v3/internal/workspace/wsdoctor"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// ExitError asks main to terminate the process with Code.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

// hostChecks builds the host checks. The config is loaded and the system
// detected once per run and shared by every check.
var hostChecks = func(ctx context.Context) ([]doctor.Check, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg, _, err := loadConfig()
	if err != nil {
		return nil, err
	}
	sys, err := detectSystem(ctx)
	if err != nil {
		return nil, err
	}
	// Rows by area: policy, sleep, gpu, disk, backup, wip.
	checks := []doctor.Check{policyCheck(cfg, sys)}
	checks = append(checks, userSleepChecks(cfg.Host.Sleep, sys)...)
	checks = append(checks, sleep.RecentEvents(sysRoot, sleep.EventsPath))
	dirs, dirsErr := userDirs()
	if dirsErr == nil {
		checks = append(checks, sleep.FindingsCheck(sysRoot, filepath.Join(dirs.State, "host", "findings.jsonl"), time.Now))
	}
	if cfg.Host.GPU.Nvidia.Manage && sys.GPU == "nvidia" {
		inv, err := inventory.Load(sysRoot, plan.SysInventoryPath)
		if err != nil {
			return nil, err
		}
		checks = append(checks, nvidiaChecks(ctx, cfg.Host.GPU.Nvidia, sys, inv)...)
		checks = append(checks, gpu.UnitsCheck(sysRoot, func(u string) string { return unitState(ctx, u) }))
	}
	checks = append(checks, disk.ContainersCheck(cfg.Host.Disk.Containers, diskLookPath))
	if dirsErr != nil {
		return checks, nil
	}
	checks = append(checks, diskChecks(ctx, cfg.Host.Disk, sys, dirs)...)
	checks = append(checks, backupChecks(cfg.Host.Backup, sys, dirs)...)
	return append(checks, wipChecks(ctx, cfg.Host.WIP, dirs)...), nil
}

// diskChecks builds the disk rows. The watch state and the event log are
// read once here; mounts, docker and sizes are read when a row runs. An
// unreadable state or log reads as empty: the rows then say so.
func diskChecks(ctx context.Context, d config.Disk, sys detect.System, dirs xdg.Dirs) []doctor.Check {
	user := fsx.Root{Dir: "/"}
	st, err := disk.LoadWatchState(user, disk.WatchStatePath(dirs.State))
	if err != nil || st == nil {
		st = &disk.WatchState{}
	}
	evs, _, _ := events.Log{Root: user, Path: units.UserEventsPath(dirs)}.ReadFrom(0)
	d.Watch.Roots = disk.WatchRoots(d.Watch.Roots, dirs.Home, projectRoots(dirs))
	return disk.Checks(d, disk.CheckEnv{
		Root: user, Home: dirs.Home, PkgManager: sys.PkgManager, State: *st, Events: evs,
		Mounts: func() ([]disk.Usage, error) {
			ms, err := diskMounts()
			if err != nil {
				return nil, err
			}
			return diskUsages(ms)
		},
		Runner: diskRunner, LookPath: diskLookPath,
		UnitState: disk.UnitStateProbe(ctx, diskRunner),
		Now:       time.Now,
		TimerMTime: func() (time.Time, bool) {
			fi, err := os.Stat(filepath.Join(host.UserUnitDir(dirs), "cairn-disk-clean.timer"))
			if err != nil {
				return time.Time{}, false
			}
			return fi.ModTime(), true
		},
	})
}

// backupChecks builds the backup rows from the event log and the verify
// state, read once here; an unreadable one reads as empty. A target that
// does not resolve still gets its row, from its config alone.
func backupChecks(b config.Backup, sys detect.System, dirs xdg.Dirs) []doctor.Check {
	user := fsx.Root{Dir: "/"}
	evs, _, _ := events.Log{Root: user, Path: units.UserEventsPath(dirs)}.ReadFrom(0)
	st, err := backup.LoadVerifyState(user, backup.VerifyStatePath(dirs.State))
	if err != nil || st == nil {
		st = &backup.VerifyState{}
	}
	var targets []backup.Target
	for _, t := range b.Targets {
		tg, err := backup.Resolve(t, b, dirs.Home, os.Getenv("USER"), projectRoots(dirs))
		if err != nil {
			tg = backup.Target{BackupTarget: t.Normalized(b)}
		}
		targets = append(targets, tg)
	}
	return backup.Checks(b, targets, backup.CheckEnv{
		Tools: backup.DetectTools(backupLookPath), PkgManager: sys.PkgManager,
		Events: evs, State: *st, Now: time.Now,
	})
}

// Seam for tests: the tmux client the workspace checks read through.
var newTmuxClient = tmux.NewClient

// workspaceChecks builds the workspace checks. Everything it runs is read-only:
// `tmux -V`, the tmux list-* queries of a snapshot (a missing server reads as
// empty) and `systemctl --user is-enabled|is-active`.
var workspaceChecks = func(ctx context.Context, socket string) ([]doctor.Check, error) {
	ws, err := loadWorkspace()
	if err != nil {
		return nil, err
	}
	client := newTmuxClient(socket)
	version := ""
	if out, err := client.R.Run(ctx, "tmux", "-V"); err == nil {
		version = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(out)), "tmux"))
	}
	var (
		snap    tmux.Snapshot
		snapErr error
	)
	if version != "" {
		snap, snapErr = client.Snapshot(ctx)
	}
	checks := wsdoctor.Checks(ws.Projects, ws.LoadErrs, snap, version, wsRoot.Exists)
	if snapErr != nil {
		// Without a snapshot there is nothing to compare: say so, skip drift.
		ev := "cannot read tmux state: " + snapErr.Error()
		res := doctor.Result{Status: doctor.Warn, Evidence: ev, Fix: "cairn up starts the server again if it stopped; " +
			strings.Join(tmuxListSessions(socket), " ") + " shows tmux's own error"}
		var te *tmux.Error
		if errors.As(snapErr, &te) {
			if fix, unusable := tmuxFix(te.Msg); unusable {
				res.Status, res.Fix = doctor.Crit, fix // no server can be reached at all
			}
		}
		kept := []doctor.Check{check{wsdoctor.IDTmux, "tmux available", func(context.Context) doctor.Result { return res }}}
		for _, c := range checks {
			if c.ID() != wsdoctor.IDTmux && c.ID() != wsdoctor.IDDrift {
				kept = append(kept, c)
			}
		}
		checks = kept
	}
	if version != "" && snapErr == nil {
		checks = append(checks, deadPaneChecks(ws.Projects, snap, socket)...)
	}
	// The tmux service keeps projects alive: advice only once one exists.
	if slices.ContainsFunc(ws.Projects, func(p workspace.Project) bool { return p.Status == workspace.StatusActive }) {
		units := serviceUnits(ctx, ws.Dirs)
		checks = append(checks, wsdoctor.ServiceCheck(units))
	}
	checks = append(checks, registryCheck(envFor(ws.Dirs), ws.Projects))
	// The hooks check shows once cairn set hooks or a poke failed to adopt.
	var have map[string]string
	if version != "" && snapErr == nil {
		have, _ = client.Hooks(ctx)
	}
	failures, _ := wsRoot.ReadFile(pokeLogPath(ws.Dirs))
	if len(have) > 0 || len(failures) > 0 {
		checks = append(checks, wsdoctor.HooksCheck(have, tmuxHookEvents, wsRoot.Exists, string(failures)))
	}
	return checks, nil
}

// tmuxListSessions is the argv that asks the server of socket ("" = the
// default one) directly, shown as advice.
func tmuxListSessions(socket string) []string {
	if socket == "" {
		return []string{"tmux", "list-sessions"}
	}
	return []string{"tmux", "-L", socket, "list-sessions"}
}

// IDRegistry is the doctor check comparing the DevLog project registry
// with the cairn projects (spec ux-v2 §8).
const IDRegistry = "workspace.registry"

// registryCheck warns when the DevLog registry and the cairn projects
// disagree, naming each fix; it only reads the registry.
func registryCheck(e view.Env, ps []workspace.Project) doctor.Check {
	return check{IDRegistry, "DevLog registry", func(context.Context) doctor.Result {
		reg, ok := e.ReadRegistry()
		if !ok {
			return doctor.Result{Status: doctor.OK, Evidence: "no DevLog registry at " + e.RegistryPath()}
		}
		ms, err := view.RegistryMismatches(reg, e.Dirs.Home, ps)
		switch {
		case err != nil:
			return doctor.Result{Status: doctor.Warn, Evidence: err.Error(), Fix: "fix " + e.RegistryPath() + " (cairn never edits it)"}
		case len(ms) > 0:
			ev := ms
			if len(ev) > 3 {
				ev = append(ev[:3:3], fmt.Sprintf("+%d more", len(ms)-3))
			}
			return doctor.Result{Status: doctor.Warn, Evidence: strings.Join(ev, "; "),
				Fix: "edit the cairn project (cairn project edit <id>) or the registry " + e.RegistryPath() + " (cairn never edits it)"}
		}
		return doctor.Result{Status: doctor.OK, Evidence: fmt.Sprintf("the DevLog registry agrees with the %d cairn projects", len(ps))}
	}}
}

// unitState returns the `systemctl is-enabled` answer for a system unit (a
// seam for tests).
var unitState = func(ctx context.Context, unit string) string {
	// is-enabled exits non-zero for disabled units; its output is the state.
	out, _ := execx.OSRunner{}.Run(ctx, "systemctl", "is-enabled", unit)
	if s, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n"); s != "" {
		return s
	}
	return "unknown"
}

// IDPolicyApplied is the doctor check comparing the host plan with the system.
const IDPolicyApplied = "host.policy.applied"

const titlePolicyApplied = "Host policy applied"

// policyCheck resolves the apply plan as `cairn host plan` does (user side,
// with root's preview): OK when nothing is pending, Warn with the number of
// pending changes, Crit listing managed files changed by hand.
func policyCheck(cfg *config.Config, sys detect.System) doctor.Check {
	return check{IDPolicyApplied, titlePolicyApplied, func(ctx context.Context) doctor.Result {
		if errs := cfg.Validate(); len(errs) > 0 {
			return doctor.Result{Status: doctor.Unknown, Evidence: "configuration is invalid: " + errs[0].Error(),
				Fix: "cairn config validate"}
		}
		hs, err := resolveHost(ctx, cfg, sys, plan.ModeApply)
		if err != nil {
			return doctor.Result{Status: doctor.Unknown, Evidence: err.Error()}
		}
		if m := append(hs.user.ModifiedPaths(), hs.root.ModifiedPaths()...); len(m) > 0 {
			return doctor.Result{Status: doctor.Crit, Evidence: "changed by hand: " + strings.Join(m, ", "),
				Fix: "review the changes, then cairn host apply --force (a backup is kept)"}
		}
		n := len(hs.user.Pending()) + len(hs.root.Pending())
		if hs.stale {
			n++
		}
		if n > 0 {
			return doctor.Result{Status: doctor.Warn, Evidence: fmt.Sprintf("%d changes pending — run cairn host apply", n),
				Fix: "cairn host apply"}
		}
		return doctor.Result{Status: doctor.OK, Evidence: "nothing pending"}
	}}
}

// check adapts a function to doctor.Check.
type check struct {
	id, title string
	run       func(context.Context) doctor.Result
}

func (c check) ID() string    { return c.id }
func (c check) Title() string { return c.title }
func (c check) Run(ctx context.Context) doctor.Result {
	r := c.run(ctx)
	r.ID, r.Title = c.id, c.title
	return r
}

// Seams for the NVIDIA space check.
var (
	freeBytesOf = gpu.FreeBytes
	vramOf      = func(ctx context.Context) (uint64, error) { return gpu.VRAMBytes(ctx, execx.OSRunner{}) }
)

// nvidiaChecks returns the NVIDIA checks when the GPU is NVIDIA and managed.
// The VRAM query (nvidia-smi, which can wake the GPU) runs only inside the
// space check.
func nvidiaChecks(ctx context.Context, n config.Nvidia, sys detect.System, inv *inventory.Inventory) []doctor.Check {
	if !n.Manage || sys.GPU != "nvidia" {
		return nil
	}
	return gpu.NvidiaChecks(n, sys, sysRoot, inv, freeBytesOf, func() (uint64, error) { return vramOf(ctx) })
}

// doctorResults assembles the doctor checks of scope ("" = every core
// section and every module that is on) and runs them; socket is the tmux
// server the workspace checks read. A named scope runs even when its module
// is off. Only a failure to build the host checks is an error: another
// section that cannot be built is reported as one critical check.
// view.Env.Doctor is this function.
func doctorResults(ctx context.Context, socket, scope string) ([]doctor.Result, error) {
	var mods modules.Set
	if scope == "" {
		mods = moduleSet()
	}
	// in: scope names area, or every area runs and module (if any) is on.
	in := func(area, module string) bool {
		return scope == area || (scope == "" && (module == "" || mods.On(module)))
	}
	var checks []doctor.Check
	if in("host", modules.Host) && goos != "linux" {
		checks = append(checks, check{"host", "Host", func(context.Context) doctor.Result {
			return doctor.Result{Status: doctor.Skip, Evidence: errHostLinuxOnly.Error()}
		}})
	} else if in("host", modules.Host) {
		hc, err := hostChecks(ctx)
		if err != nil {
			return nil, err
		}
		checks = append(checks, hc...)
	}
	if in("workspace", "") {
		wc, err := workspaceChecks(ctx, socket)
		if err != nil {
			wc = []doctor.Check{wsdoctor.Failed(wsdoctor.IDConfig, "Workspace config", doctor.Crit, err)}
		}
		if dirs, err := xdg.Resolve(os.Getenv); err == nil {
			wc = append(wc, storageChecks(dirs)...)
			wc = append(wc, baselineChecks(dirs)...)
			wc = append(wc, historyChecks(dirs)...)
		}
		wc = append(wc, configChecks()...)
		if !in("workspace", modules.Notes) {
			wc = slices.DeleteFunc(wc, func(c doctor.Check) bool { return c.ID() == IDRegistry })
		}
		checks = append(checks, wc...)
	}
	if in("agents", "") {
		ac, err := agentsChecks(ctx)
		if err != nil {
			ac = []doctor.Check{check{"agents.config", "Agent adapters", func(context.Context) doctor.Result {
				return doctor.Result{Status: doctor.Crit, Evidence: err.Error()}
			}}}
		}
		checks = append(checks, ac...)
		checks = append(checks, trashChecks()...)
		if dirs, err := xdg.Resolve(os.Getenv); err == nil {
			checks = append(checks, recordsChecks(dirs, time.Now())...)
		}
		checks = append(checks, secretsChecks(time.Now())...)
	}
	if in("confighub", modules.Hub) {
		cc, err := confighubChecks(ctx)
		if err != nil {
			cc = []doctor.Check{check{"confighub.hub", "Config hub", func(context.Context) doctor.Result {
				return doctor.Result{Status: doctor.Crit, Evidence: err.Error()}
			}}}
		}
		checks = append(checks, cc...)
	}
	if in("knowledge", modules.Knowledge) {
		kc, err := knowledgeChecks(ctx)
		if err != nil {
			kc = []doctor.Check{check{IDKnowledgeRoot, "Knowledge root", func(context.Context) doctor.Result {
				return doctor.Result{Status: doctor.Crit, Evidence: err.Error()}
			}}}
		}
		checks = append(checks, kc...)
	}
	if in("nvim", modules.Nvim) {
		checks = append(checks, nvimCheck())
	}
	// Each module that is on says so, and why (cairn doctor --all).
	for _, n := range modules.Names {
		if st := mods[n]; st.On {
			checks = append(checks, check{"module." + n, "module " + n, func(context.Context) doctor.Result {
				return doctor.Result{Status: doctor.OK, Evidence: "on (" + st.How + ")"}
			}})
		}
	}
	return doctor.Run(ctx, checks), nil
}

func newDoctorCmd() *cobra.Command {
	var asJSON, all bool
	cmd := &cobra.Command{
		Use:   "doctor [area]",
		Short: "What is wrong (core checks, modules on); --all: every check",
		Example: "  cairn doctor\n" +
			"  cairn doctor --all\n" +
			"  cairn doctor secrets",
		Args:      cobra.MatchAll(cobra.MaximumNArgs(1), cobra.OnlyValidArgs),
		ValidArgs: []string{"host", "workspace", "agents", "knowledge", "confighub", "nvim"},
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := ctxOf(cmd)
			scope, title := "", "cairn doctor"
			if len(args) == 1 {
				scope = args[0]
				title += " · " + scope
			}
			rs, err := doctorResults(ctx, socketName(cmd), scope)
			if err != nil {
				return err
			}
			if all || asJSON || len(rs) == 0 {
				return renderDoctor(cmd, rs, asJSON, title)
			}
			return renderDoctorProblems(cmd, rs, title)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print results as JSON (every check)")
	cmd.Flags().BoolVar(&all, "all", false, "show every check, not only the problems")
	cmd.AddCommand(newDoctorSecretsCmd())
	return cmd
}

// renderDoctorProblems prints only the checks that are not ok or skipped,
// then one summary line "N ok, M skipped".
func renderDoctorProblems(cmd *cobra.Command, rs []doctor.Result, title string) error {
	var problems []doctor.Result
	ok, skipped := 0, 0
	for _, r := range rs {
		switch r.Status {
		case doctor.OK:
			ok++
		case doctor.Skip:
			skipped++
		default:
			problems = append(problems, r)
		}
	}
	out := cmd.OutOrStdout()
	st, styled := styleFor(out)
	summary := fmt.Sprintf("%d ok, %d skipped", ok, skipped)
	switch {
	case len(problems) == 0:
		summary = "no problems · " + summary
	case styled:
		doctor.RenderStyledChecks(out, problems, st, title)
	default:
		doctor.Render(out, problems)
	}
	if styled {
		summary = " " + st.Dim(summary)
	}
	_, _ = fmt.Fprintln(out, summary)
	if code := doctor.ExitCode(rs); code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}
