package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/confighub/mdblock"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
)

// hubStdinTTY reports whether cmd's standard input is a terminal that can
// answer a confirmation (a seam for tests).
var hubStdinTTY = func(*cobra.Command) bool { return isTerminal(os.Stdin) }

// cliApprover answers what the apply engine must ask a human. Trust is
// asked only on a terminal and only without --yes (spec 12: --yes runs in
// scripts and approval is a human act): the exact command line and target
// are shown and the user answers; otherwise nothing is approved and the
// item stays untrusted. Confirm (a managed block added to a file cairn did
// not create) is answered yes by --yes, since the plan shown beforehand
// lists that append, and by the user on a terminal.
type cliApprover struct {
	cmd *cobra.Command
	tty bool
	yes bool
}

func (a cliApprover) Trust(ctx context.Context, _ confighub.Step, shown string) (bool, error) {
	if a.yes || !a.tty {
		return false, nil
	}
	return askTrust(ctx, a.cmd, shown)
}

// askTrust shows what would be approved (already redacted, one element per
// line) and asks.
func askTrust(ctx context.Context, cmd *cobra.Command, shown string) (bool, error) {
	cmd.Print("this runs code:\n" + ui.SafeText(shown))
	return ask(ctx, cmd.InOrStdin(), cmd.OutOrStdout(), "Trust it at exactly this content?")
}

func (a cliApprover) Confirm(ctx context.Context, q string) (bool, error) {
	if a.yes {
		return true, nil
	}
	if !a.tty {
		return false, nil
	}
	return ask(ctx, a.cmd.InOrStdin(), a.cmd.OutOrStdout(), ui.SafeLine(q))
}

// redactedError is an error whose text is one line, stripped of control
// characters and redacted, and that still unwraps to the engine's error.
type redactedError struct{ err error }

func (e redactedError) Error() string { return view.Safe(e.err.Error()) }
func (e redactedError) Unwrap() error { return e.err }

func hubFail(err error) error {
	if err == nil {
		return nil
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		return err
	}
	return redactedError{err}
}

// hubInterrupted ends a command the user stopped: the current target was
// finished, nothing more was started.
func hubInterrupted(cmd *cobra.Command) error {
	cmd.PrintErrln("interrupted: the current target was finished, the rest was not started")
	return &ExitError{Code: exitInterrupted}
}

type applyOpts struct {
	project             string
	items, tools        []string
	targets, overwrite  []string
	dryRun, yes, asJSON bool
	exitCode, pruneAll  bool
}

func (o *applyOpts) flags(cmd *cobra.Command, apply bool) {
	cmd.Flags().StringVar(&o.project, "project", "", "only the user items and this project's (override and repository proposals)")
	cmd.Flags().BoolVar(&o.asJSON, "json", false, "machine-readable output")
	cmd.Flags().BoolVar(&o.exitCode, "exit-code", false, "exit 3 when any target differs")
	if !apply {
		return
	}
	cmd.Flags().StringArrayVar(&o.items, "item", nil, "only this item (e.g. skill.review); repeatable")
	cmd.Flags().StringArrayVar(&o.tools, "tool", nil, "only this tool (e.g. claude); repeatable")
	cmd.Flags().StringArrayVar(&o.targets, "target", nil, "only this target file or directory; repeatable")
	cmd.Flags().StringArrayVar(&o.overwrite, "overwrite", nil, "replace this edited or missing target file (the plan lists it first); repeatable")
	cmd.Flags().BoolVar(&o.dryRun, "dry-run", false, "show the plan and change nothing (same as `config diff`)")
	cmd.Flags().BoolVar(&o.yes, "yes", false, "skip the confirmation, and accept appending a block to a file cairn did not create (never trusts executables, overwrites or prunes)")
	cmd.Flags().BoolVar(&o.pruneAll, "prune-all", false, "allow removing the output of every, or of more than half of the, managed items")
}

// absTarget is p as the absolute path a plan names ("~/" expanded). Plans
// name targets below resolved tool bases, so the existing directories of p
// are resolved too: ~/.claude may be a link into a dotfiles repository, and
// macOS reaches /tmp and /var through /private.
func absTarget(he *hubEnv, p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		p = filepath.Join(he.Dirs.Home, rest)
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	// Only the directories are resolved: a target that is itself a link (a
	// stowed CLAUDE.md) keeps the name the plan gives it.
	p = filepath.Clean(p)
	return filepath.Join(resolveExisting(filepath.Dir(p)), filepath.Base(p))
}

// resolveExisting is p with symlinks resolved in its longest existing
// prefix; the rest (a target not written yet) is kept as it is.
func resolveExisting(p string) string {
	rest := ""
	for dir := p; ; dir = filepath.Dir(dir) {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(r, rest)
		}
		if parent := filepath.Dir(dir); parent == dir {
			return p
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}

func hasItem(he *hubEnv, ref confighub.Ref) bool {
	for _, it := range he.Hub.Items {
		if it.Ref.String() == ref.String() {
			return true
		}
	}
	return false
}

func parseItem(he *hubEnv, s string) (confighub.Ref, error) {
	ref, err := confighub.ParseRef(s)
	if err != nil {
		return ref, errors.New(view.Safe(err.Error()))
	}
	if !hasItem(he, ref) {
		return ref, fmt.Errorf("no item %s in the hub (see: cairn config show)", view.Safe(s))
	}
	return ref, nil
}

// filter turns the flags into the engine's Filter and the target paths
// that narrow the plan afterwards.
func (o *applyOpts) filter(he *hubEnv) (confighub.Filter, []string, error) {
	f := confighub.Filter{Project: o.project, PruneAll: o.pruneAll, Tools: slices.Clone(o.tools), NoOrphans: len(o.targets) > 0}
	for _, s := range o.items {
		ref, err := parseItem(he, s)
		if err != nil {
			return f, nil, err
		}
		f.Items = append(f.Items, ref)
	}
	for _, t := range o.tools {
		if he.Env.KnownTool != nil && !he.Env.KnownTool(t) {
			return f, nil, fmt.Errorf("unknown tool %s", view.Safe(t))
		}
	}
	for _, p := range o.overwrite {
		f.Overwrite = append(f.Overwrite, absTarget(he, p))
	}
	var targets []string
	for _, p := range o.targets {
		targets = append(targets, absTarget(he, p))
	}
	return f, targets, nil
}

// covers reports whether target path t selects the rendering at path rp: the
// same path, a path inside it (a file of a skill directory) or one below t.
func covers(rp, t string) bool {
	return rp == t || strings.HasPrefix(t, rp+"/") || strings.HasPrefix(rp, t+"/")
}

// narrow keeps the steps of the given target paths (all with none). A path
// that selects no target is an error: it must never read as "in sync".
func narrow(p confighub.Plan, targets []string) (confighub.Plan, error) {
	if len(targets) == 0 {
		return p, nil
	}
	matched := map[string]bool{}
	hit := func(rp string) bool {
		ok := false
		for _, t := range targets {
			if covers(rp, t) {
				matched[t], ok = true, true
			}
		}
		return ok
	}
	var steps []confighub.Step
	for _, s := range p.Steps {
		if hit(s.Rendering.Path) {
			steps = append(steps, s)
		}
	}
	p.Steps = steps
	var sk []confighub.Skipped
	for _, s := range p.Skipped {
		if hit(s.Path) {
			sk = append(sk, s)
		}
	}
	p.Skipped = sk
	for _, t := range targets {
		if !matched[t] {
			return p, fmt.Errorf("no target at %s (see: cairn config status)", ui.SafeLine(t))
		}
	}
	return p, nil
}

func hubActionable(s confighub.Step) bool {
	switch s.Action {
	case confighub.ActionWrite, confighub.ActionRemove, confighub.ActionRelease, confighub.ActionNative:
		return true
	}
	return false
}

func targetText(path, key string) string {
	if key != "" {
		path += "#" + key
	}
	return path
}

// planProblems prints the hub's and the plan's problems (once each) to
// stderr and reports the problems for JSON and whether one is an error.
func planProblems(cmd *cobra.Command, he *hubEnv, p confighub.Plan, quiet bool) ([]view.ProblemJSON, bool) {
	probs := view.MergeProblems(he.Problems, p.Problems)
	hasErr := false
	for _, pr := range probs {
		hasErr = hasErr || !pr.Warn
		if !quiet {
			cmd.PrintErrln(problemText(pr))
		}
	}
	pj := view.ProblemsJSON(probs)
	return pj, hasErr
}

// printPlan shows what apply would do: one line per differing target with
// its fix hint and redacted diff, the user-written files an overwrite would
// replace, the paths the plan cannot touch, and the counts.
func printPlan(cmd *cobra.Command, p confighub.Plan, rep confighub.Report, quietNone bool) (differs bool) {
	counts := map[string]int{}
	for _, it := range rep.Items {
		for _, r := range it.Renderings {
			counts[r.State]++
			if view.HubSame(r.State) {
				continue
			}
			differs = true
			cmd.Println(strings.TrimRight(fmt.Sprintf("%s  %s  %s  %s  %s", it.ID, r.Tool, r.Scope, r.State, targetText(r.Path, r.Key)), " "))
			if r.Fix != "" {
				cmd.Printf("  fix: %s\n", r.Fix)
			}
			if r.Diff != "" {
				cmd.Print(strings.TrimRight(r.Diff, "\n") + "\n")
			}
		}
	}
	tracked := map[string]bool{}
	for _, s := range p.Steps {
		if s.Rendering.TrackedByGit && s.Action != confighub.ActionNone && s.Action != confighub.ActionSkip && !tracked[s.Rendering.Path] {
			tracked[s.Rendering.Path] = true
			cmd.Printf("changes a file git tracks: %s\n", ui.SafeLine(s.Rendering.Path))
		}
		if s.Action == confighub.ActionWrite && s.Rendering.Ownership == "block" && s.Current.Exists {
			if b, err := mdblock.Find(s.Current.Data); err == nil && !b.Found {
				cmd.Printf("appends to your file: %s\n", ui.SafeLine(targetText(s.Rendering.Path, s.Rendering.Key)))
			}
		}
		if s.Action == confighub.ActionWrite && (s.Rendering.State == confighub.StateEdited || s.Rendering.State == confighub.StateMissing) {
			cmd.Printf("replaces your edits: %s\n", ui.SafeLine(targetText(s.Rendering.Path, s.Rendering.Key)))
		}
	}
	for _, sk := range rep.Skipped {
		cmd.Printf("skipped  %s  %s\n", sk.Path, sk.Reason)
		if sk.Fix != "" {
			cmd.Printf("  fix: %s\n", sk.Fix)
		}
	}
	if !differs {
		if !quietNone {
			cmd.Println("nothing to change")
		}
		return false
	}
	cmd.Println(confighub.CountsLine(counts))
	return true
}

// checkOverwrites refuses an --overwrite path the plan would not replace.
func checkOverwrites(p confighub.Plan, paths []string) error {
	for _, path := range paths {
		ok := false
		for _, s := range p.Steps {
			if s.Rendering.Path == path && s.Action == confighub.ActionWrite &&
				(s.Rendering.State == confighub.StateEdited || s.Rendering.State == confighub.StateMissing) {
				ok = true
			}
		}
		if !ok {
			return fmt.Errorf("--overwrite %s: no edited or missing target there that cairn can replace (see: cairn config diff)", ui.SafeLine(path))
		}
	}
	return nil
}

// buildApplyPlan loads the hub and builds the plan without any lock.
func buildApplyPlan(cmd *cobra.Command, o *applyOpts, item string) (*hubEnv, confighub.Plan, error) {
	he, err := loadHub(cmd)
	if err != nil {
		return nil, confighub.Plan{}, hubFail(err)
	}
	if err := he.RequireProject(o.project); err != nil {
		return nil, confighub.Plan{}, err
	}
	if item != "" {
		if strings.ContainsAny(item, "/~") || strings.HasPrefix(item, ".") {
			o.targets = append(o.targets, item)
		} else {
			o.items = append(o.items, item)
		}
	}
	f, targets, err := o.filter(he)
	if err != nil {
		return nil, confighub.Plan{}, err
	}
	p, err := confighub.BuildPlan(ctxOf(cmd), he.Hub, f)
	if err != nil {
		if ctxOf(cmd).Err() != nil {
			return nil, p, hubInterrupted(cmd)
		}
		return nil, p, hubFail(err)
	}
	if p.Hub.Broken {
		planProblems(cmd, he, p, false)
		return nil, p, hubFail(confighub.ErrHubInvalid)
	}
	p, err = narrow(p, targets)
	if err != nil {
		return nil, p, err
	}
	return he, p, nil
}

func newConfigDiffCmd() *cobra.Command {
	var o applyOpts
	cmd := &cobra.Command{
		Use:   "diff [item|path]",
		Short: "Show what `config apply` would change (writes nothing)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var item string
			if len(args) == 1 {
				item = args[0]
			}
			o.dryRun = true
			return runApply(cmd, &o, item)
		},
	}
	o.flags(cmd, false)
	return cmd
}

func newConfigApplyCmd() *cobra.Command {
	var o applyOpts
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Write the hub's items into the AI tools' config files",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return runApply(cmd, &o, "") },
	}
	o.flags(cmd, true)
	return cmd
}

func runApply(cmd *cobra.Command, o *applyOpts, item string) error {
	ctx := ctxOf(cmd)
	if o.exitCode && !o.dryRun {
		return errors.New("--exit-code applies to `config diff` and `config apply --dry-run`; apply reports skipped targets with exit 4")
	}
	he, p, err := buildApplyPlan(cmd, o, item)
	if err != nil {
		return err
	}
	if err := checkOverwrites(p, hubOverwrites(he, o)); err != nil {
		return err
	}
	rep := p.Report(true)
	pj, hasErr := planProblems(cmd, he, p, o.asJSON)
	planView := view.HubStatusJSON{Report: rep, Problems: pj}
	differs := false
	for _, it := range rep.Items {
		for _, r := range it.Renderings {
			differs = differs || !view.HubSame(r.State)
		}
	}
	if o.dryRun {
		if o.asJSON {
			if err := writeJSON(cmd.OutOrStdout(), planView); err != nil {
				return err
			}
		} else {
			printPlan(cmd, p, rep, false)
		}
		if hasErr {
			return errors.New("the hub has problems")
		}
		if o.exitCode && differs {
			return &ExitError{Code: 3}
		}
		return nil
	}
	tty := hubStdinTTY(cmd) && !o.asJSON
	if !o.asJSON {
		printPlan(cmd, p, rep, true)
	}
	todo := slices.ContainsFunc(p.Steps, hubActionable)
	if todo && !o.yes {
		if !tty {
			return errors.New("refusing to apply without confirmation: standard input is not a terminal (or --json); review `cairn config diff` and pass --yes")
		}
		ok, err := ask(ctx, cmd.InOrStdin(), cmd.OutOrStdout(), "Apply these changes?")
		if err != nil {
			return err
		}
		if !ok {
			cmd.Println("nothing applied")
			return nil
		}
	}
	res, err := confighub.Apply(ctx, p, historyStoreCtx(ctx, he.Dirs), cliApprover{cmd: cmd, tty: tty, yes: o.yes})
	unchanged := errors.Is(err, confighub.ErrUnchanged)
	if err != nil && !unchanged && !res.Interrupted && ctx.Err() == nil {
		return hubFail(err)
	}
	stop := res.Interrupted || (err != nil && !unchanged && ctx.Err() != nil)
	return finishApply(cmd, o, planView, res, unchanged, stop)
}

func hubOverwrites(he *hubEnv, o *applyOpts) []string {
	var out []string
	for _, p := range o.overwrite {
		out = append(out, absTarget(he, p))
	}
	return out
}

// finishApply prints what was written and skipped and maps the outcome to
// the exit code: 130 interrupted, 4 a target was skipped, else 0.
func finishApply(cmd *cobra.Command, o *applyOpts, planView view.HubStatusJSON, res confighub.Result, unchanged, stop bool) error {
	for _, w := range res.Warnings {
		cmd.PrintErrln("warning: " + view.Safe(w))
	}
	if o.asJSON {
		out := view.ApplyJSON{Plan: &planView, Written: view.CleanRenderings(res.Written), Skipped: view.CleanRenderings(res.Skipped),
			Warnings: []string{}, Event: view.Safe(res.Event.ID), Interrupted: stop, Unchanged: unchanged && len(res.Skipped) == 0}
		for _, w := range res.Warnings {
			out.Warnings = append(out.Warnings, view.Safe(w))
		}
		if err := writeJSON(cmd.OutOrStdout(), out); err != nil {
			return err
		}
	} else {
		printResult(cmd, res)
		switch {
		case res.Event.ID != "":
			cmd.Printf("recorded as %s; to go back: cairn undo\n", view.Safe(res.Event.ID))
		case unchanged && len(res.Skipped) == 0:
			cmd.Println("nothing to apply")
		}
	}
	switch {
	case stop:
		return hubInterrupted(cmd)
	case len(res.Skipped) > 0:
		return &ExitError{Code: 4}
	}
	return nil
}

func printResult(cmd *cobra.Command, res confighub.Result) {
	key := func(r confighub.Rendering) string { return r.Path + "\x00" + r.Key }
	gone, freed := map[string]bool{}, map[string]bool{}
	for _, r := range res.Removed {
		gone[key(r)] = true
	}
	for _, r := range res.Released {
		freed[key(r)] = true
	}
	for _, r := range res.Written {
		verb := "wrote"
		switch {
		case gone[key(r)]:
			verb = "removed"
		case freed[key(r)]:
			verb = "released"
		}
		cmd.Printf("%s %s\n", verb, ui.SafeLine(targetText(r.Path, r.Key)))
	}
	for _, r := range res.Skipped {
		line := fmt.Sprintf("skipped %s: %s", ui.SafeLine(targetText(r.Path, r.Key)), view.Safe(r.State))
		if r.Fix != "" {
			line += " — fix: " + ui.SafeLine(r.Fix)
		}
		cmd.Println(line)
	}
}

// itemArg parses the item of rm and release.
func hubItemRef(he *hubEnv, s string, mustExist bool) (confighub.Ref, error) {
	if mustExist {
		return parseItem(he, s)
	}
	ref, err := confighub.ParseRef(s)
	if err != nil {
		return ref, errors.New(view.Safe(err.Error()))
	}
	return ref, nil
}

// confirmItem shows what a rm or release will do and asks, unless --yes.
func confirmItem(cmd *cobra.Command, yes bool, lines []string) (bool, error) {
	for _, l := range lines {
		cmd.Println(l)
	}
	if yes {
		return true, nil
	}
	if !hubStdinTTY(cmd) {
		return false, errors.New("refusing without confirmation: standard input is not a terminal; pass --yes")
	}
	return ask(ctxOf(cmd), cmd.InOrStdin(), cmd.OutOrStdout(), "Go ahead?")
}

func ownedLines(owned []string) []string {
	out := []string{}
	for _, o := range owned {
		out = append(out, "  "+view.Safe(o))
	}
	return out
}

func newConfigRmCmd() *cobra.Command {
	var yes, asJSON bool
	cmd := &cobra.Command{
		Use:   "rm <item>",
		Short: "Remove an item from the hub and the output cairn wrote for it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := ctxOf(cmd)
			he, err := loadHub(cmd)
			if err != nil {
				return hubFail(err)
			}
			if he.Hub.Broken {
				planProblems(cmd, he, confighub.Plan{}, false)
				return hubFail(confighub.ErrHubInvalid)
			}
			ref, err := hubItemRef(he, args[0], true)
			if err != nil {
				return err
			}
			owned, err := confighub.OwnedTargets(he.Env, ref)
			if err != nil {
				return hubFail(err)
			}
			lines := []string{fmt.Sprintf("will remove %s from the hub and bring the output cairn holds for it in line:", view.Safe(ref.String()))}
			if len(owned) == 0 {
				lines = []string{fmt.Sprintf("will remove %s from the hub; cairn owns no output for it", view.Safe(ref.String()))}
			}
			for _, o := range owned {
				verb := "remove"
				if o.Adopted {
					verb = "release (it was there before cairn: kept as it is)"
				}
				lines = append(lines, "  "+verb+" "+view.Safe(o.Target))
			}
			lines = append(lines, "files you edited are kept; undo with: cairn undo")
			if asJSON && !yes {
				return errors.New("--json needs --yes")
			}
			if !asJSON {
				ok, err := confirmItem(cmd, yes, lines)
				if err != nil {
					return err
				}
				if !ok {
					cmd.Println("nothing changed")
					return nil
				}
			}
			res, err := confighub.Remove(ctx, he.Hub, ref, historyStoreCtx(ctx, he.Dirs))
			return finishItem(cmd, asJSON, "removed", res, err, ctx)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "skip the confirmation")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

func newConfigReleaseCmd() *cobra.Command {
	var yes, asJSON bool
	cmd := &cobra.Command{
		Use:   "release <item>",
		Short: "Stop managing an item's output and leave its bytes as they are",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := ctxOf(cmd)
			he, err := loadHub(cmd)
			if err != nil {
				return hubFail(err)
			}
			ref, err := hubItemRef(he, args[0], false)
			if err != nil {
				return err
			}
			owned, err := confighub.OwnedBy(he.Env, ref)
			if err != nil {
				return hubFail(err)
			}
			if len(owned) == 0 {
				if !hasItem(he, ref) {
					return fmt.Errorf("no item %s in the hub and cairn owns no output for it", view.Safe(ref.String()))
				}
				if asJSON {
					return writeJSON(cmd.OutOrStdout(), view.ApplyJSON{Written: []confighub.Rendering{}, Skipped: []confighub.Rendering{}, Warnings: []string{}, Unchanged: true})
				}
				cmd.Println("nothing to release")
				return nil
			}
			lines := []string{fmt.Sprintf("will stop managing the output of %s; these files are left as they are:", view.Safe(ref.String()))}
			lines = append(lines, ownedLines(owned)...)
			lines = append(lines, "undo with: cairn undo")
			if asJSON && !yes {
				return errors.New("--json needs --yes")
			}
			if !asJSON {
				ok, err := confirmItem(cmd, yes, lines)
				if err != nil {
					return err
				}
				if !ok {
					cmd.Println("nothing changed")
					return nil
				}
			}
			res, err := confighub.Release(ctx, he.Hub, ref, historyStoreCtx(ctx, he.Dirs))
			return finishItem(cmd, asJSON, "released", res, err, ctx)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "skip the confirmation")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

// finishItem reports a rm or release and maps the outcome to the exit code.
func finishItem(cmd *cobra.Command, asJSON bool, verb string, res confighub.Result, err error, ctx context.Context) error {
	unchanged := errors.Is(err, confighub.ErrUnchanged)
	stop := res.Interrupted || (err != nil && !unchanged && ctx.Err() != nil)
	if err != nil && !unchanged && !stop {
		return hubFail(err)
	}
	for _, w := range res.Warnings {
		cmd.PrintErrln("warning: " + view.Safe(w))
	}
	if asJSON {
		out := view.ApplyJSON{Written: view.CleanRenderings(res.Written), Skipped: view.CleanRenderings(res.Skipped), Warnings: []string{},
			Event: view.Safe(res.Event.ID), Interrupted: stop, Unchanged: unchanged}
		for _, w := range res.Warnings {
			out.Warnings = append(out.Warnings, view.Safe(w))
		}
		if err := writeJSON(cmd.OutOrStdout(), out); err != nil {
			return err
		}
	} else {
		printResult(cmd, res)
		printItemDone(cmd, verb, res.Event, unchanged)
	}
	switch {
	case stop:
		return hubInterrupted(cmd)
	case len(res.Skipped) > 0:
		return &ExitError{Code: 4}
	}
	return nil
}

func printItemDone(cmd *cobra.Command, verb string, ev history.Event, unchanged bool) {
	switch {
	case ev.ID != "":
		cmd.Printf("%s; recorded as %s; to go back: cairn undo\n", verb, ui.SafeLine(ev.ID))
	case unchanged:
		cmd.Println("nothing to change")
	}
}

// hubExecTrusted is the trust check of config exec (a seam for tests):
// the item's rendering for the tool the wrapper names must be approved at
// the hash of what the hub renders now.
var hubExecTrusted = func(ctx context.Context, h confighub.Hub, it confighub.Item, tool string) (bool, error) {
	return confighub.TrustedFor(ctx, h, it, tool)
}

func newConfigExecCmd() *cobra.Command {
	var tool, scope string
	cmd := &cobra.Command{
		Use:   "exec --tool <tool> [--scope project:<id>] <item> -- <command> [args...]",
		Short: "Start an MCP server with its secret references resolved (the wrapper apply renders)",
		Args: func(cmd *cobra.Command, args []string) error {
			if dash := cmd.ArgsLenAtDash(); dash != 1 || len(args) < 2 {
				return errors.New("usage: cairn config exec --tool <tool> <item> -- <command> [args...]")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			he, err := loadHub(cmd)
			if err != nil {
				return hubFail(err)
			}
			ref, err := confighub.ParseRef(args[0])
			if err != nil {
				return errors.New(view.Safe(err.Error()))
			}
			ctx := ctxOf(cmd)
			trusted := func(it confighub.Item, tool string) (bool, error) { return hubExecTrusted(ctx, he.Hub, it, tool) }
			return hubFail(confighub.ExecIn(ctx, he.Hub, ref, tool, scope, args[1:], trusted))
		},
	}
	cmd.Flags().StringVar(&tool, "tool", "", "the tool whose rendering started the server (required)")
	cmd.Flags().StringVar(&scope, "scope", "user", "the scope of the item that started the server: user or project:<id>")
	return cmd
}
