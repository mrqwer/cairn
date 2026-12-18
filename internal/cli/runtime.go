package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/reconcile"
	"github.com/mrqwer/cairn/v4/internal/tmux"
	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/workspace"
)

// wsRun is a loaded workspace with a tmux driver and a snapshot.
type wsRun struct {
	ws     *wsState
	drv    wsDriver
	socket string
	snap   tmux.Snapshot
}

func prepare(cmd *cobra.Command) (*wsRun, error) { return prepareRun(cmd, false) }

// prepareRead is prepare for a command that only reads: without tmux the
// snapshot is empty (every project stopped) and drv is nil.
func prepareRead(cmd *cobra.Command) (*wsRun, error) { return prepareRun(cmd, true) }

func prepareRun(cmd *cobra.Command, read bool) (*wsRun, error) {
	e, err := viewEnv(cmd)
	if err != nil {
		return nil, err
	}
	ws, err := view.LoadWorkspace(e)
	if err != nil {
		return nil, err
	}
	socket := e.Socket
	drv, err := newDriver(socket)
	if read && errors.Is(err, errNoTmux) {
		return &wsRun{ws: ws, socket: socket}, nil
	}
	if err != nil {
		return nil, err
	}
	snap, err := drv.Snapshot(ctxOf(cmd))
	if err != nil {
		return nil, err
	}
	return &wsRun{ws: ws, drv: drv, socket: socket, snap: snap}, nil
}

// plan runs the reconciler; PaneIdle is wired so --prune can work.
func (r *wsRun) plan(only string, prune bool) []reconcile.Op {
	opts := reconcile.Options{Prune: prune, Only: only}
	if r.drv != nil {
		opts.PaneIdle = r.drv.PaneIdle
	}
	return reconcile.Plan(r.ws.Projects, r.snap, opts)
}

// checkOnly validates a <project> argument. A project that exists but is
// not active gives a note (and nothing to plan); a missing one an error.
func (r *wsRun) checkOnly(only string) (note string, err error) {
	return r.ws.PlanNote(only)
}

func nonDestructive(ops []reconcile.Op) []reconcile.Op {
	out := make([]reconcile.Op, 0, len(ops))
	for _, op := range ops {
		if !op.Destructive {
			out = append(out, op)
		}
	}
	return out
}

func actionable(ops []reconcile.Op) bool {
	for _, op := range ops {
		if !op.IsNote() {
			return true
		}
	}
	return false
}

func opSymbol(st ui.Style, styled bool, op reconcile.Op) string {
	sym, paint := "!", st.Yellow
	switch {
	case op.Destructive || strings.HasPrefix(op.Kind, "kill-"):
		sym, paint = "-", st.Red
	case strings.HasPrefix(op.Kind, "create-"):
		sym, paint = "+", st.Green
	case op.Kind == reconcile.KindRespawnPane:
		sym, paint = "↻", st.Cyan
	case op.Kind == reconcile.KindSetLayout || op.Kind == reconcile.KindRekeyPanes:
		sym, paint = "~", st.Cyan
	case strings.HasPrefix(op.Kind, "skip-"):
		sym, paint = "⊘", st.Dim
	}
	if styled {
		return paint(sym)
	}
	return sym
}

func opText(op reconcile.Op) string {
	if op.Kind == reconcile.KindSetLayout {
		return "window " + op.WindowKey + ": set layout"
	}
	return op.Detail
}

// renderPlan prints ops grouped per project; "nothing to do" when nothing
// would change (notes are still shown). With skipped (broken project files
// of a whole-workspace plan) it never reads as if all were fine: it says
// for how many projects (n) and names each skipped file with its fix.
func renderPlan(w io.Writer, ops []reconcile.Op, skipped []workspace.LoadError, n int) {
	st, styled := styleFor(w)
	cur := ""
	for _, op := range ops {
		if op.Project != cur {
			cur = op.Project
			if styled {
				_, _ = fmt.Fprintf(w, "\n %s\n", st.Bold(cur))
			} else {
				_, _ = fmt.Fprintf(w, "%s:\n", cur)
			}
		}
		kind := ui.Pad(op.Kind, 18)
		if styled {
			kind = st.Dim(kind)
		}
		_, _ = fmt.Fprintf(w, "   %s %s %s\n", opSymbol(st, styled, op), kind, opText(op))
	}
	if !actionable(ops) {
		msg := "nothing to do"
		switch {
		case len(skipped) > 0 && n == 0:
			msg += ": no project file could be read"
		case len(skipped) > 0:
			msg += " for " + ui.Plural(n, "project", "projects")
		}
		if slices.ContainsFunc(ops, func(op reconcile.Op) bool { return op.IsDrift() }) {
			msg = "nothing to apply; what was made by hand stays as it is until cairn project import <project> keeps it"
		}
		if len(skipped) > 0 {
			files := make([]string, len(skipped))
			for i, le := range skipped {
				files[i] = le.File + " (fix: cairn project edit " + strings.TrimSuffix(filepath.Base(le.File), ".toml") + ")"
			}
			msg += "; skipped: " + strings.Join(files, ", ")
		}
		if styled {
			_, _ = fmt.Fprintf(w, "\n %s\n", st.Green(msg))
		} else {
			_, _ = fmt.Fprintln(w, msg)
		}
	}
}

// skippedFor is the broken project files a plan of only ("" = every
// project) leaves out: none when one project is asked for.
func skippedFor(only string, ws *wsState) []workspace.LoadError {
	if only != "" {
		return nil
	}
	return ws.LoadErrs
}

// notRun reports an op that never started because the command was
// interrupted.
func notRun(r reconcile.Result) bool {
	return r.Err == context.Canceled
}

// interruptedLine is the one line printed instead of a failure per op that
// did not run after Ctrl-C.
func interruptedLine(w io.Writer, n int) {
	_, _ = fmt.Fprintf(w, "interrupted: %s not run\n", ui.Plural(n, "operation", "operations"))
}

// renderResults prints the outcome of each op that ran (not notes). Ops that
// did not run because of an interrupt are summed up in one line. It returns
// nil, an ExitError with code 1 when an op failed, or code 130 when
// interrupted.
func renderResults(w io.Writer, results []reconcile.Result) error {
	st, styled := styleFor(w)
	failed, skippedN := false, 0
	for _, r := range results {
		if r.Note != "" {
			mark := "!"
			if styled {
				mark = st.Yellow("!")
			}
			_, _ = fmt.Fprintf(w, " %s %s: %s\n", mark, r.Op.Project, r.Note)
			continue
		}
		if notRun(r) {
			skippedN++
			continue
		}
		if r.Op.IsNote() {
			continue
		}
		mark, text := "ok  ", r.Op.Project+": "+opText(r.Op)
		if styled {
			mark = st.Green("✓")
		}
		if r.Err != nil {
			failed = true
			mark = "FAIL"
			if styled {
				mark = st.Red("✗")
			}
			text += ": " + r.Err.Error()
		}
		_, _ = fmt.Fprintf(w, " %s %s\n", mark, text)
	}
	if skippedN > 0 {
		interruptedLine(w, skippedN)
		return &ExitError{Code: exitInterrupted}
	}
	if failed {
		return opsFailed(results, 0)
	}
	return nil
}

// opsFailed is the closing line of a sync, up or open whose ops failed
// (exit 1): a tmux server that stopped meanwhile is said as such, with
// cairn up as the fix; otherwise how many projects (of total; 0: unknown)
// failed and that a rerun only creates what is missing.
func opsFailed(results []reconcile.Result, total int) error {
	failed := map[string]bool{}
	gone := false
	for _, r := range results {
		if r.Err == nil || notRun(r) {
			continue
		}
		failed[r.Op.Project] = true
		var te *tmux.Error
		if errors.As(r.Err, &te) && serverGone(te.Msg) {
			gone = true
		}
	}
	if gone {
		return errors.New("tmux server stopped during sync; fix: cairn up starts it again and creates what is missing (cairn doctor checks the tmux server)")
	}
	n := ui.Plural(len(failed), "project", "projects")
	if total > 0 {
		n = fmt.Sprintf("%d of %d projects", len(failed), total)
	}
	return fmt.Errorf("%s failed; fix: run cairn sync again (it only creates what is missing); cairn doctor checks the tmux server", n)
}

// activeCount is the number of active projects in ps.
func activeCount(ps []workspace.Project) int {
	n := 0
	for _, p := range ps {
		if p.Status == workspace.StatusActive {
			n++
		}
	}
	return n
}

// serverGone reports tmux saying its server is not there (any more).
func serverGone(msg string) bool {
	for _, s := range []string{"no server running", "server exited", "lost server", "No such file or directory)"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// writeJSON is every --json document: two-space indent, one trailing newline.
func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func optionalArg(args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	return ""
}

func newWsPlanCmd() *cobra.Command {
	var prune, asJSON bool
	cmd := &cobra.Command{
		Use:   "plan [<project>]",
		Short: "Show what cairn sync would change in tmux",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := prepare(cmd)
			if err != nil {
				return err
			}
			only := optionalArg(args)
			note, err := r.checkOnly(only)
			if err != nil {
				return err
			}
			var ops []reconcile.Op
			if note == "" {
				ops = r.plan(only, prune)
			}
			if asJSON {
				pj := view.PlanJSONOf(r.ws, ops, note)
				return writeJSON(cmd.OutOrStdout(), pj)
			}
			if note != "" {
				printLoadErrors(cmd.ErrOrStderr(), r.ws.LoadErrs)
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s; nothing to do (resume it: cairn project unarchive %s)\n", note, only)
				return nil
			}
			if actionable(ops) || only != "" { // else the plan's last line names them
				printLoadErrors(cmd.ErrOrStderr(), r.ws.LoadErrs)
			}
			renderPlan(cmd.OutOrStdout(), ops, skippedFor(only, r.ws), activeCount(r.ws.Projects))
			return nil
		},
	}
	cmd.Flags().BoolVar(&prune, "prune", false, "also plan removal of managed windows and panes that are no longer configured (idle shells only)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

// newWsApplyCmd is "cairn apply"; as sync (sync true) a run without a
// terminal and without --yes applies what is not destructive and names the
// rest instead of failing, as cairn up did.
func newWsApplyCmd(sync bool) *cobra.Command {
	var prune, yes bool
	cmd := &cobra.Command{
		Use:   "apply [<project>]",
		Short: "Make tmux match the project configs",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			unlock, err := lockApply(cmd)
			if err != nil {
				return err
			}
			defer func() { unlock() }()
			only := optionalArg(args)
			if revs := expectedRevs(cmd); revs != nil {
				if only == "" {
					return errors.New("--expect-rev needs the project")
				}
				if err := checkProjectRev(only, revs); err != nil {
					return err
				}
			}
			r, err := prepare(cmd)
			if err != nil {
				return err
			}
			if sync { // spec v3 §5: the hooks on the server cairn manages
				defer syncTmuxHooks(cmd, r.drv, r.socket)
			}
			out := cmd.OutOrStdout()
			note, err := r.checkOnly(only)
			if err != nil {
				return err
			}
			if note != "" {
				_, _ = fmt.Fprintf(out, "%s; nothing to do (resume it: cairn project unarchive %s)\n", note, only)
				return nil
			}
			if sync {
				// As up: the panes it creates get the display variables.
				if _, err := syncSessionEnv(ctxOf(cmd), r.drv, len(r.snap.Sessions) > 0); err != nil {
					_, _ = fmt.Fprintf(out, "note: display variables not copied into tmux: %v\n", err)
				}
			}
			ops := r.plan(only, prune)
			if actionable(ops) || only != "" { // else the plan's last line names them
				printLoadErrors(cmd.ErrOrStderr(), r.ws.LoadErrs)
			}
			renderPlan(out, ops, skippedFor(only, r.ws), activeCount(r.ws.Projects))
			if !actionable(ops) {
				if sync && len(r.snap.Sessions) > 0 {
					attachHint(out, r.socket)
				}
				return nil
			}
			destructive := false
			for _, op := range ops {
				destructive = destructive || op.Destructive
			}
			// Apply re-verifies every object before touching it (E13), so
			// the gap between plan and confirmation is safe.
			if destructive && !yes && sync && !interactive(cmd.InOrStdin()) {
				_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "destructive changes skipped: they need a terminal or --yes")
				ops = nonDestructive(ops)
			} else if destructive && !yes {
				if !interactive(cmd.InOrStdin()) {
					_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "destructive changes need confirmation: re-run with --yes")
					return &ExitError{Code: 1}
				}
				// Not held while waiting for the user: Apply re-verifies
				// everything, and a login "cairn up" must not wait on a prompt.
				unlock()
				ok, err := ask(ctxOf(cmd), cmd.InOrStdin(), out, "Apply?")
				if err != nil {
					return err
				}
				if !ok {
					_, _ = fmt.Fprintln(out, "nothing changed")
					return nil
				}
				// Re-take the lock; a failure must not clobber unlock with nil
				// (the deferred call would panic).
				relock, lerr := lockApply(cmd)
				if lerr != nil {
					unlock = func() {}
					return lerr
				}
				unlock = relock
				// The file may have changed while the question was shown.
				if err := checkProjectRev(only, expectedRevs(cmd)); err != nil {
					return err
				}
			}
			_, _ = fmt.Fprintln(out)
			results := reconcile.Apply(ctxOf(cmd), r.drv, r.ws.Projects, ops)
			err = renderResults(out, results)
			if sync {
				summary, _, _, _ := upSummary(r.ws.Projects, results)
				if st, styled := styleFor(out); styled {
					summary = st.Bold(summary)
				}
				_, _ = fmt.Fprintln(out, summary)
				attachHint(out, r.socket)
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&prune, "prune", false, "remove managed windows and panes that are no longer configured (idle shells only; asks first)")
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask before destructive changes")
	addExpectRev(cmd, new([]string)) // the project file's revision
	return cmd
}

// upSummary is the one-line count of what a run of up or sync did to the
// active projects ("3 projects · 1 created · 2 unchanged · 0 failed"), the
// problems by project, and how many projects failed and ops were not run.
func upSummary(projects []workspace.Project, results []reconcile.Result) (summary string, problems []string, failed, interruptedN int) {
	byProject := map[string][]reconcile.Result{}
	for _, res := range results {
		byProject[res.Op.Project] = append(byProject[res.Op.Project], res)
	}
	var n, created, updated, unchanged, skipped int
	for _, p := range projects {
		if p.Status != workspace.StatusActive {
			continue
		}
		n++
		var isCreated, isUpdated, isSkipped, isFailed bool
		for _, res := range byProject[p.ID] {
			switch {
			case notRun(res):
				interruptedN++
			case res.Note != "":
				problems = append(problems, fmt.Sprintf("! %s: %s", p.ID, res.Note))
			case res.Err != nil:
				isFailed = true
				problems = append(problems, fmt.Sprintf("✗ %s: %s: %v", p.ID, opText(res.Op), res.Err))
			case view.IsSkip(res.Op):
				isSkipped = true
				problems = append(problems, fmt.Sprintf("⊘ %s: %s", p.ID, res.Op.Detail))
			case res.Op.IsNote():
				problems = append(problems, fmt.Sprintf("! %s: %s", p.ID, res.Op.Detail))
			case res.Op.Kind == reconcile.KindCreateSession:
				isCreated = true
			default:
				isUpdated = true
			}
		}
		switch {
		case isFailed:
			failed++
		case isSkipped:
			skipped++
		case isCreated:
			created++
		case isUpdated:
			updated++
		default:
			unchanged++
		}
	}
	parts := []string{ui.Plural(n, "project", "projects"), fmt.Sprintf("%d created", created)}
	if updated > 0 {
		parts = append(parts, fmt.Sprintf("%d updated", updated))
	}
	parts = append(parts, fmt.Sprintf("%d unchanged", unchanged))
	if skipped > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped", skipped))
	}
	parts = append(parts, fmt.Sprintf("%d failed", failed))
	return strings.Join(parts, " · "), problems, failed, interruptedN
}

func newWsUpCmd() *cobra.Command {
	var prune bool
	cmd := &cobra.Command{
		Use:   "up",
		Short: "Start every active project (non-interactive, never removes anything)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			unlock, err := lockApply(cmd)
			if err != nil {
				return err
			}
			defer unlock()
			r, err := prepare(cmd)
			if err != nil {
				return err
			}
			// After a reboot (cairn-up.service) the hooks come back too.
			defer syncTmuxHooks(cmd, r.drv, r.socket)
			out := cmd.OutOrStdout()
			if prune {
				_, _ = fmt.Fprintln(out, "note: up never removes anything; to prune, run: cairn sync --prune")
			}
			// Before any pane exists: the panes it creates get the display
			// variables (clipboard), also in a server started by the unit
			// before the desktop session.
			if _, err := syncSessionEnv(ctxOf(cmd), r.drv, len(r.snap.Sessions) > 0); err != nil {
				_, _ = fmt.Fprintf(out, "note: display variables not copied into tmux: %v\n", err)
			}
			ops := nonDestructive(r.plan("", false))
			results := reconcile.Apply(ctxOf(cmd), r.drv, r.ws.Projects, ops)
			summary, problems, failed, interruptedN := upSummary(r.ws.Projects, results)
			st, styled := styleFor(out)
			if styled {
				summary = st.Bold(summary)
			}
			_, _ = fmt.Fprintln(out, summary)
			for _, pr := range problems {
				_, _ = fmt.Fprintln(out, "  "+pr)
			}
			attachHint(out, r.socket)
			printLoadErrors(out, r.ws.LoadErrs)
			if interruptedN > 0 {
				interruptedLine(out, interruptedN)
				return &ExitError{Code: exitInterrupted}
			}
			if failed > 0 {
				return opsFailed(results, activeCount(r.ws.Projects))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&prune, "prune", false, "ignored: up never removes anything")
	_ = cmd.Flags().MarkHidden("prune")
	return cmd
}

func newWsOpenCmd() *cobra.Command {
	var note bool
	cmd := &cobra.Command{
		Use:   "open [project] [--note]",
		Short: "Start a project if needed and switch to its session; none: pick",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if note {
				if len(args) == 0 {
					return errors.New("--note needs a project: cairn open <project> --note")
				}
				return openNote(cmd, args[0])
			}
			if len(args) == 0 { // the picker: home in filter mode
				return runUI(cmd, "", "", uiFlags{pick: true})
			}
			id := args[0]
			unlock, err := lockApply(cmd)
			if err != nil {
				return err
			}
			defer unlock()
			ws, err := loadWorkspace()
			if err != nil {
				return err
			}
			p, err := ws.RequireProject(id)
			if err != nil {
				return err
			}
			errOut := cmd.ErrOrStderr()
			if p.Status != workspace.StatusActive {
				_, _ = fmt.Fprintf(errOut, "project %s is %s; resume it first: cairn project unarchive %s\n", id, p.Status, id)
				return &ExitError{Code: 1}
			}
			socket := socketName(cmd)
			drv, err := newDriver(socket)
			if err != nil {
				return err
			}
			ctx := ctxOf(cmd)
			snap, err := drv.Snapshot(ctx)
			if err != nil {
				return err
			}
			r := &wsRun{ws: ws, drv: drv, socket: socket, snap: snap}
			ops := nonDestructive(r.plan(id, false))
			for _, op := range ops {
				if view.IsSkip(op) {
					_, _ = fmt.Fprintf(errOut, "cannot open %s: %s\n", id, op.Detail)
					return &ExitError{Code: 1}
				}
				if op.IsNote() {
					_, _ = fmt.Fprintf(errOut, "note: %s\n", op.Detail)
				}
			}
			if actionable(ops) {
				if err := renderResults(cmd.OutOrStdout(), reconcile.Apply(ctx, drv, ws.Projects, ops)); err != nil {
					return err
				}
			}
			sid, ok, err := drv.SessionIDByKey(ctx, id)
			if err != nil {
				return err
			}
			if !ok {
				_, _ = fmt.Fprintf(errOut, "the session of %s was not found after apply; see: cairn sync --plan %s\n", id, id)
				return &ExitError{Code: 1}
			}
			return switchOrAttach(cmd, drv, socket, p.Session, sid)
		},
	}
	cmd.Flags().BoolVar(&note, "note", false, "edit the project's notes (cairn note) instead; inside tmux in a popup")
	return cmd
}

// switchOrAttach brings the user to session sid. Inside tmux: never nest
// (Review Focus 5). Switch the invoking client, identified by its own
// TMUX/TMUX_PANE, to the session id — only when it is a client of the
// target server; a client of another server is never touched. Outside tmux
// the process is replaced by tmux attach, when stdin is a terminal for it
// to take over; otherwise (a script, a cairn web job) the attach command
// is printed and the command succeeds.
func switchOrAttach(cmd *cobra.Command, drv wsDriver, socket, session, sid string) error {
	ctx := ctxOf(cmd)
	if here := tmuxClientSocket(); here != "" {
		same, err := onServerOf(ctx, drv, here)
		if err != nil {
			return err
		}
		if !same {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "you are inside another tmux server (%s); run: %s\n", here, attachLine(socket, session))
			return &ExitError{Code: 1}
		}
		err = drv.SwitchClientHere(ctx, sid, clientFlag(cmd), os.Getenv("TMUX"), os.Getenv("TMUX_PANE"))
		if err != nil && strings.Contains(err.Error(), "no current client") {
			// A pane no client is attached to: the session is ready,
			// the user attaches by hand.
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "attach with: %s\n", attachLine(socket, session))
		}
		return err
	}
	if !attachTTY() {
		// No terminal (a cairn web job): the owner's tmux client used
		// last shows the session, when one is attached.
		c := handoffTmux(socket)
		client, _, err := c.LastClient(ctx)
		if err == nil {
			if err = c.SwitchClient(ctx, client, sid); err == nil {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "switched tmux client %s to %s\n", ui.SafeLine(client), session)
				return err
			}
		}
		if err != nil && !errors.Is(err, tmux.ErrNoClient) {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "cannot switch a tmux client: %v\n", err)
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "attach with: %s\n", attachLine(socket, session))
		return err
	}
	return execProcess(tmux.AttachCommand(socket, sid))
}

// onServerOf reports whether the tmux client socket here is drv's server.
func onServerOf(ctx context.Context, drv wsDriver, here string) (bool, error) {
	target, err := drv.SocketPath(ctx)
	if err != nil {
		return false, err
	}
	return filepath.Clean(here) == filepath.Clean(target), nil
}

// clientFlag is cmd's --client (the tmux client to switch), "" when unset
// or cmd has none.
func clientFlag(cmd *cobra.Command) string {
	if f := cmd.Flags().Lookup("client"); f != nil {
		return f.Value.String()
	}
	return ""
}

// attachLine is the command that attaches a terminal to session:
// "tmux [-L <socket>] attach -t =<session>".
func attachLine(socket, session string) string {
	attach := "tmux "
	if socket != "" {
		attach += "-L " + socket + " "
	}
	return attach + "attach -t =" + session
}

// problemWidth bounds the PROBLEM cell of the status table so a row stays
// near 100 columns; status --json has the full text.
const problemWidth = 40

func newWsStatusCmd() *cobra.Command {
	var asJSON, forTmux, withUsage bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show the live state of every active project and agent conversation",
		Example: "  cairn status\n" +
			"  cairn status --tmux   # tmux status line: set -g status-right '#(cairn status --tmux) ...'",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if forTmux {
				printStatusTmux(cmd.OutOrStdout(), cmd.ErrOrStderr(), withUsage)
				return nil
			}
			r, err := prepareRead(cmd)
			if err != nil {
				return err
			}
			ops := r.plan("", false)
			rows := view.StatusRows(r.ws, r.snap, ops)
			out := cmd.OutOrStdout()
			ast, err := view.ReadAgentsStatus(agentStore(r.ws.Dirs), false)
			if err != nil {
				// The workspace status does not depend on the agents store.
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "agents: cannot read the conversation records: %v\n", err)
			}
			if asJSON {
				return writeJSON(out, view.StatusJSON{Projects: rows, LoadErrors: view.LoadErrorsJSON(r.ws), Agents: ast})
			}
			printLoadErrors(cmd.ErrOrStderr(), r.ws.LoadErrs)
			defer printAgentsStatus(out, ast)
			if len(rows) == 0 {
				_, _ = fmt.Fprintln(out, "no active projects")
				return nil
			}
			st, styled := styleFor(out)
			_, _ = fmt.Fprintf(out, "%s %s %s %s %s %s %s\n", ui.Pad("ID", 16), ui.Pad("SESSION", 16), ui.Pad("STATE", 8),
				ui.Pad("WINDOWS", 8), ui.Pad("DEAD", 5), ui.Pad("EXTRA", 6), "PROBLEM")
			for _, row := range rows {
				state := "stopped"
				if row.Running {
					state = "running"
				}
				stateCol := ui.Pad(state, 8)
				if styled {
					if row.Running {
						stateCol = st.Green(stateCol)
					} else {
						stateCol = st.Dim(stateCol)
					}
				}
				windows := fmt.Sprintf("%d/%d", row.Windows-row.MissingWindows, row.Windows)
				problem := row.Problem
				if row.Short != "" {
					problem = row.Short
				}
				problem = ui.Truncate(problem, problemWidth) // the full text: status --json
				if problem == "" && row.MissingPanes > 0 {
					problem = ui.Plural(row.MissingPanes, "pane missing", "panes missing")
				}
				_, _ = fmt.Fprintf(out, "%s %s %s %s %s %s %s\n", ui.Pad(row.ID, 16), ui.Pad(row.Session, 16), stateCol,
					ui.Pad(windows, 8), ui.Pad(fmt.Sprint(row.DeadPanes), 5), ui.Pad(fmt.Sprint(row.Extra), 6), problem)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	cmd.Flags().BoolVar(&forTmux, "tmux", false, "print only \"● waiting ◐ working\" in tmux colours for a status line (empty when quiet; records only, fast)")
	cmd.Flags().BoolVar(&withUsage, "usage", false, "with --tmux: add the fullest plan window of any account (\"claude@work 92%\", from the usage cache)")
	return cmd
}
