package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/doctor"
	"github.com/mrqwer/cairn/v4/internal/tmux"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/workspace"
	"github.com/mrqwer/cairn/v4/internal/workspace/wsdoctor"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// ExitError asks main to terminate the process with Code.
type ExitError struct{ Code int }

func (e *ExitError) Error() string { return fmt.Sprintf("exit status %d", e.Code) }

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
	if notesUsed(ws.Dirs, ws.Projects) {
		checks = append(checks, registryCheck(envFor(ws.Dirs), ws.Projects))
	}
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

// doctorScopes are the areas cairn doctor [area] runs ("" every one).
var doctorScopes = []string{"workspace", "agents"}

// doctorResults assembles the doctor checks of scope ("" = every area) and
// runs them; socket is the tmux server the workspace checks read. A
// section that cannot be built is reported as one critical check.
// view.Env.Doctor is this function.
func doctorResults(ctx context.Context, socket, scope string) ([]doctor.Result, error) {
	in := func(area string) bool { return scope == "" || scope == area }
	var checks []doctor.Check
	if in("workspace") {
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
		wc = append(wc, hostLeftoverChecks(runtime.GOOS)...)
		checks = append(checks, wc...)
	}
	if in("agents") {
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
	return doctor.Run(ctx, checks), nil
}

func newDoctorCmd() *cobra.Command {
	var asJSON, all bool
	cmd := &cobra.Command{
		Use:   "doctor [area]",
		Short: "What is wrong; --all: every check",
		Example: "  cairn doctor\n" +
			"  cairn doctor --all\n" +
			"  cairn doctor agents",
		Args:      cobra.MatchAll(cobra.MaximumNArgs(1), cobra.OnlyValidArgs),
		ValidArgs: doctorScopes,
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

func renderDoctor(cmd *cobra.Command, rs []doctor.Result, asJSON bool, title string) error {
	if asJSON {
		if err := writeJSON(cmd.OutOrStdout(), view.DoctorJSON(rs)); err != nil {
			return err
		}
	} else if len(rs) == 0 {
		cmd.Println("no checks registered")
	} else if st, ok := styleFor(cmd.OutOrStdout()); ok {
		doctor.RenderStyled(cmd.OutOrStdout(), rs, st, title)
	} else {
		doctor.Render(cmd.OutOrStdout(), rs)
	}
	if code := doctor.ExitCode(rs); code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}
