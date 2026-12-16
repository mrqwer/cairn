package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/host/disk"
	"github.com/mrqwer/cairn/v3/internal/host/units"
	"github.com/mrqwer/cairn/v3/internal/host/wip"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Seams for tests: whether stdin is a terminal (restore --worktree asks
// there) and the runner git goes through.
var (
	wipStdinTTY              = func(*cobra.Command) bool { return isTerminal(os.Stdin) }
	wipRunner   execx.Runner = execx.OSRunner{}
)

var wipFS = fsx.Root{Dir: "/"}

func wipGitOf() wip.Git { return wip.Git{Runner: wipRunner} }

// wipSetup loads the valid config and the user directories.
func wipSetup() (*config.Config, xdg.Dirs, error) {
	cfg, err := loadValidConfig()
	if err != nil {
		return nil, xdg.Dirs{}, err
	}
	dirs, err := xdg.Resolve(os.Getenv)
	return cfg, dirs, err
}

func wipSnapshotter(c config.WIP, dirs xdg.Dirs) wip.Snapshotter {
	return wip.Snapshotter{Git: wipGitOf(), Cfg: c, RuntimeDir: dirs.Runtime, Now: time.Now}
}

// wipRepo is the repository at path, or the one containing the cwd.
func wipRepo(path string) (wip.Repo, error) {
	if path == "" {
		wd, err := os.Getwd()
		if err != nil {
			return wip.Repo{}, err
		}
		path = wd
	}
	return wip.RepoOf(path)
}

func newWipCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "wip", Short: "List, show and restore WIP snapshots of uncommitted work"}
	cmd.AddCommand(renamed(newWipListCmd(), "ls"), newWipShowCmd(), newWipRestoreCmd(), oldSpelling(newWipListCmd(), "list", "ls"))
	return cmd
}

type wipListJSON struct {
	Repo      string     `json:"repo"`
	Snapshots []wip.Snap `json:"snapshots"`
}

func newWipListCmd() *cobra.Command {
	var all, asJSON bool
	cmd := &cobra.Command{
		Use:   "list [repo]",
		Short: "List the WIP snapshots of a repository (default: the current one), newest first",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var repos []wip.Repo
			if all {
				if len(args) > 0 {
					return errors.New("give a repo or --all, not both")
				}
				cfg, dirs, err := wipSetup()
				if err != nil {
					return err
				}
				repos, err = wip.Discover(wip.Roots(cfg.Host.WIP, dirs.Home, wip.ProjectRoots(dirs)), wip.DefaultDepth)
				if err != nil {
					return err
				}
			} else {
				p := ""
				if len(args) > 0 {
					p = args[0]
				}
				r, err := wipRepo(p)
				if err != nil {
					return err
				}
				repos = []wip.Repo{r}
			}
			res := []wipListJSON{}
			for _, r := range repos {
				snaps, err := wip.List(ctxOf(cmd), wipGitOf(), r)
				if err != nil {
					return fmt.Errorf("%s: %w", r.WorkTree, err)
				}
				if snaps == nil {
					snaps = []wip.Snap{}
				}
				res = append(res, wipListJSON{Repo: r.WorkTree, Snapshots: snaps})
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), res)
			}
			for _, l := range res {
				cmd.Printf("%s (%d snapshots)\n", l.Repo, len(l.Snapshots))
				for _, s := range l.Snapshots {
					line := fmt.Sprintf("  %s  %s  %-28s %d files", s.ID, s.TS.Local().Format("2006-01-02 15:04"),
						strings.TrimPrefix(s.Ref, "refs/wip/"), s.Files)
					if len(s.Skipped) > 0 {
						line += fmt.Sprintf(", %d skipped for size", len(s.Skipped))
					}
					cmd.Println(line)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "list every repository under the WIP roots")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func newWipShowCmd() *cobra.Command {
	var repo string
	cmd := &cobra.Command{
		Use:   "show <snapshot>",
		Short: "Show what a WIP snapshot changed against its HEAD",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := wipRepo(repo)
			if err != nil {
				return err
			}
			s, err := wip.Find(ctxOf(cmd), wipGitOf(), r, args[0])
			if err != nil {
				return err
			}
			out, err := wip.Show(ctxOf(cmd), wipGitOf(), r, s)
			if err != nil {
				return err
			}
			cmd.Printf("snapshot %s  %s  %s\n%s", s.ID, s.Ref, s.TS.Local().Format(time.RFC3339), out)
			return nil
		},
	}
	cmd.Flags().StringVar(&repo, "repo", "", "repository path (default: the current one)")
	return cmd
}

func newWipRestoreCmd() *cobra.Command {
	var repo, branch string
	var worktree, yes, forceUnsaved bool
	cmd := &cobra.Command{
		Use:   "restore <snapshot> [path...]",
		Short: "Restore a WIP snapshot into a new branch, or paths into the working tree with --worktree",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := ctxOf(cmd)
			paths := args[1:]
			switch {
			case !worktree && len(paths) > 0:
				return errors.New("paths restore into the working tree: add --worktree")
			case worktree && len(paths) == 0:
				return errors.New("--worktree needs at least one path to restore")
			case worktree && branch != "":
				return errors.New("--branch and --worktree are exclusive")
			}
			r, err := wipRepo(repo)
			if err != nil {
				return err
			}
			s, err := wip.Find(ctx, wipGitOf(), r, args[0])
			if err != nil {
				return err
			}
			if !worktree {
				name, err := wip.RestoreBranch(ctx, wipGitOf(), r, s, branch)
				if err != nil {
					return err
				}
				cmd.Printf("created branch %s at snapshot %s (not checked out)\n", name, s.ID)
				return nil
			}
			rel, err := repoPaths(r, paths)
			if err != nil {
				return err
			}
			stat, err := wip.DiffStat(ctx, wipGitOf(), r, s, rel)
			if err != nil {
				return err
			}
			cmd.Printf("restore from snapshot %s into %s:\n", s.ID, r.WorkTree)
			for _, p := range rel {
				cmd.Printf("  %s\n", p)
			}
			cmd.Print(stat)
			if aff, err := wip.Affected(ctx, wipGitOf(), r, s, rel); err == nil && len(aff) > 0 {
				cmd.Printf("will overwrite or delete in the working tree: %s\n", strings.Join(aff, ", "))
			}
			if !yes {
				if !wipStdinTTY(cmd) {
					return errors.New("refusing to overwrite the working tree without a terminal to confirm; pass --yes")
				}
				ok, err := ask(ctx, cmd.InOrStdin(), cmd.OutOrStdout(), "Overwrite these paths in the working tree?")
				if err != nil {
					return err
				}
				if !ok {
					return errors.New("restore cancelled")
				}
			}
			cfg, dirs, err := wipSetup()
			if err != nil {
				return err
			}
			unlock, busy, err := wip.Lock(dirs.Runtime)
			if err != nil {
				return err
			}
			if busy {
				return fmt.Errorf("%w; try again in a moment (the snapshot before the restore needs it)", wip.ErrBusy)
			}
			defer unlock()
			statePath := wip.StatePath(dirs.State)
			st, err := wip.LoadState(wipFS, statePath)
			if err != nil {
				return err
			}
			rs := st.Repos[r.WorkTree]
			res, err := wipSnapshotter(cfg.Host.WIP, dirs).RestorePaths(ctx, r, s, rel, &rs,
				wip.RestoreOpts{ForceUnsaved: forceUnsaved, DisplacedDir: filepath.Join(dirs.State, "wip", "displaced")})
			pre := res.Pre
			if pre.Result == wip.ResultSnapshot {
				st.Repos[r.WorkTree] = rs
				err = errors.Join(err, st.Save(wipFS, statePath))
			}
			if err != nil {
				return err
			}
			if pre.Commit != "" {
				cmd.Printf("the state before the restore is snapshot %s\n", pre.Commit[:12])
			}
			if res.Displaced != "" {
				cmd.Printf("files the snapshot could not hold were copied to %s\n", res.Displaced)
			}
			cmd.Printf("restored %d path(s); the index was not touched\n", len(rel))
			return nil
		},
	}
	cmd.Flags().StringVar(&repo, "repo", "", "repository path (default: the current one)")
	cmd.Flags().StringVar(&branch, "branch", "", "name of the new branch (default wip/restore-<id>)")
	cmd.Flags().BoolVar(&worktree, "worktree", false, "restore the given paths into the working tree (snapshots the current state first)")
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	cmd.Flags().BoolVar(&forceUnsaved, "force-unsaved", false,
		"overwrite files the pre-restore snapshot cannot hold, after copying them under $XDG_STATE_HOME/cairn/wip/displaced")
	return cmd
}

// repoPaths makes paths relative to the worktree root. Relative paths are
// taken from the cwd when it is inside the worktree, else from the root.
// A path outside the worktree is refused.
func repoPaths(r wip.Repo, paths []string) ([]string, error) {
	base := r.WorkTree
	if wd, err := os.Getwd(); err == nil {
		if wd, err = filepath.EvalSymlinks(wd); err == nil && wipWithin(r.WorkTree, wd) {
			base = wd
		}
	}
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		abs := p
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(base, p)
		}
		abs = filepath.Clean(abs)
		if !wipWithin(r.WorkTree, abs) || abs == r.WorkTree {
			return nil, fmt.Errorf("%s is not a path inside %s", p, r.WorkTree)
		}
		rel, _ := filepath.Rel(r.WorkTree, abs)
		out = append(out, rel)
	}
	return out, nil
}

func wipWithin(root, p string) bool {
	return p == root || strings.HasPrefix(p, root+string(filepath.Separator))
}

func newWipSnapshotCmd() *cobra.Command {
	var run bool
	cmd := &cobra.Command{
		Use:    "wip-snapshot",
		Short:  "Snapshot uncommitted work under the WIP roots (dry run unless --run)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, dirs, err := wipSetup()
			if err != nil {
				return err
			}
			c := cfg.Host.WIP
			if !c.Enable {
				cmd.Println("WIP snapshots are off (host.wip.enable = false)")
				return nil
			}
			roots := wip.Roots(c, dirs.Home, wip.ProjectRoots(dirs))
			if len(roots) == 0 {
				cmd.Println("no WIP roots: set host.wip.roots or add workspace projects")
				return nil
			}
			repos, err := wip.Discover(roots, wip.DefaultDepth)
			if err != nil {
				return err
			}
			statePath := wip.StatePath(dirs.State)
			st, err := wip.LoadState(wipFS, statePath)
			if err != nil {
				return err
			}
			if !run {
				chosen := map[string]bool{}
				for _, r := range wip.Order(repos, st, c.MaxRepos) {
					chosen[r.WorkTree] = true
				}
				for _, r := range repos {
					switch b := wip.Busy(r); {
					case !chosen[r.WorkTree]:
						cmd.Printf("skip      %s (over max_repos %d this run)\n", r.WorkTree, c.MaxRepos)
					case b != "":
						cmd.Printf("skip      %s (busy: %s)\n", r.WorkTree, b)
					default:
						cmd.Printf("snapshot  %s (if changed)\n", r.WorkTree)
					}
				}
				cmd.Printf("%d repos under %s; dry run, nothing written: pass --run to snapshot\n", len(repos), strings.Join(roots, ", "))
				return nil
			}
			unlock, busy, err := wip.Lock(dirs.Runtime)
			if err != nil {
				return err
			}
			if busy {
				cmd.Printf("skipped: %v\n", wip.ErrBusy)
				return nil
			}
			defer unlock()
			// Reload under the lock: the run that held it may have saved.
			if st, err = wip.LoadState(wipFS, statePath); err != nil {
				return err
			}
			log := events.Log{Root: wipFS, Path: units.UserEventsPath(dirs)}
			save := func() error { return st.Save(wipFS, statePath) }
			outs := wip.RunAll(ctxOf(cmd), wipSnapshotter(c, dirs), repos, st, log, c.MaxRepos, save)
			for _, o := range outs {
				line := fmt.Sprintf("%-9s %s", o.Result, o.Repo)
				switch {
				case o.Error != "":
					line += ": " + o.Error
				case o.Busy != "":
					line += " (" + o.Busy + ")"
				case o.Commit != "":
					line += " " + o.Ref + " " + o.Commit[:12]
				}
				cmd.Println(line)
				for _, d := range o.Dropped {
					cmd.Printf("          dropped conflicting %s (tip kept until gc)\n", d)
				}
			}
			return st.Save(wipFS, statePath)
		},
	}
	cmd.Flags().BoolVar(&run, "run", false, "take the snapshots, save state and log (default: print the plan)")
	return cmd
}

// wipChecks builds the WIP doctor rows from the job's state and event log,
// the repositories under the roots and the timer's enable state.
func wipChecks(ctx context.Context, c config.WIP, dirs xdg.Dirs) []doctor.Check {
	roots := wip.Roots(c, dirs.Home, wip.ProjectRoots(dirs))
	env := wip.CheckEnv{Roots: roots, Now: time.Now, Refspecs: map[string][]string{}}
	if !c.Enable || len(roots) == 0 {
		return wip.Checks(c, env)
	}
	env.Repos, _ = wip.Discover(roots, wip.DefaultDepth)
	if st, err := wip.LoadState(wipFS, wip.StatePath(dirs.State)); err == nil {
		env.State = *st
	}
	for _, r := range env.Repos {
		if l := env.State.Repos[r.WorkTree].Refspecs; len(l) > 0 {
			env.Refspecs[r.WorkTree] = l
		}
	}
	env.Events, _, _ = events.Log{Root: wipFS, Path: units.UserEventsPath(dirs)}.ReadFrom(0)
	env.TimerEnabled = disk.UnitStateProbe(ctx, diskRunner)(true, wip.Unit+".timer") == "enabled"
	return wip.Checks(c, env)
}
