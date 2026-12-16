package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/host/disk"
	"github.com/mrqwer/cairn/v3/internal/host/units"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// diskRunner and diskLookPath are seams for tests: the container commands
// of disk-clean go through them.
var (
	diskRunner   execx.Runner = execx.OSRunner{}
	diskLookPath              = exec.LookPath
)

type diskCleanJSON struct {
	Run        bool             `json:"run"`
	Steps      []disk.CleanStep `json:"steps"`
	Skipped    []string         `json:"skipped"`
	TotalBytes int64            `json:"total_bytes"`
}

func newDiskCleanCmd() *cobra.Command {
	var run, asJSON bool
	cmd := &cobra.Command{
		Use:   "disk-clean",
		Short: "Prune container build cache and images, trim user caches, empty old trash (dry run unless --run)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadValidConfig()
			if err != nil {
				return err
			}
			dirs, err := xdg.Resolve(os.Getenv)
			if err != nil {
				return err
			}
			// Project roots are protected from cache trims; when they cannot
			// all be read, nothing is trimmed for real.
			ps, lerrs, err := workspace.Load(fsx.Root{Dir: "/"}, dirs)
			if err != nil {
				return fmt.Errorf("read workspace projects: %w", err)
			}
			if run && len(lerrs) > 0 {
				return fmt.Errorf("read workspace projects: %w (fix it before cleaning)", lerrs[0])
			}
			var roots []string
			for _, p := range ps {
				if p.Root != "" {
					roots = append(roots, p.Root)
				}
			}
			c := disk.Cleaner{Cfg: cfg.Host.Disk, Home: dirs.Home, CacheHome: os.Getenv("XDG_CACHE_HOME"), Projects: roots,
				Runner: diskRunner, LookPath: diskLookPath}
			ctx := ctxOf(cmd)
			steps, skipped := c.Plan(ctx)
			res := diskCleanJSON{Run: run, Steps: steps, Skipped: skipped}
			if res.Steps == nil {
				res.Steps = []disk.CleanStep{}
			}
			if res.Skipped == nil {
				res.Skipped = []string{}
			}
			for _, s := range steps {
				res.TotalBytes += s.Bytes
			}
			out := cmd.OutOrStdout()
			var runErr error
			if run {
				log := events.Log{Root: fsx.Root{Dir: "/"}, Path: units.UserEventsPath(dirs)}
				runErr = errors.Join(c.Run(ctx, steps, log), disk.RecordSkipped(log, skipped))
			}
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				if err := enc.Encode(res); err != nil {
					return err
				}
				return runErr
			}
			for _, s := range steps {
				_, _ = fmt.Fprintf(out, "%s: %s\n", s.Rule, s.Desc)
				if len(s.Cmd) > 0 {
					_, _ = fmt.Fprintf(out, "  run: %s\n", strings.Join(s.Cmd, " "))
				}
				if len(s.Remove) > 0 {
					_, _ = fmt.Fprintf(out, "  remove %d paths, %d bytes\n", len(s.Remove), s.Bytes)
				}
			}
			for _, sk := range skipped {
				_, _ = fmt.Fprintf(out, "skipped %s\n", sk)
			}
			if len(steps) == 0 {
				_, _ = fmt.Fprintln(out, "nothing to clean")
			}
			if run {
				_, _ = fmt.Fprintf(out, "done; up to %d bytes of files removed (container commands report their own)\n", res.TotalBytes)
			} else {
				_, _ = fmt.Fprintf(out, "total: %d bytes of files; dry run, nothing changed (pass --run to clean)\n", res.TotalBytes)
			}
			return runErr
		},
	}
	cmd.Flags().BoolVar(&run, "run", false, "clean for real (default: print the plan)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the plan as JSON")
	return cmd
}

// diskMounts and diskUsages are seams for tests: disk-watch reads the real
// mount table and statfs through them.
var (
	diskMounts = func() ([]disk.Mount, error) { return disk.Mounts(fsx.Root{Dir: "/"}) }
	diskUsages = disk.Usages
)

func newDiskWatchCmd() *cobra.Command {
	var run bool
	cmd := &cobra.Command{
		Use:   "disk-watch",
		Short: "Check free space on real filesystems and notify on a rise to warn or critical (prints a table unless --run)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadValidConfig()
			if err != nil {
				return err
			}
			dirs, err := xdg.Resolve(os.Getenv)
			if err != nil {
				return err
			}
			ms, err := diskMounts()
			if err != nil {
				return err
			}
			usage, uerr := diskUsages(ms)
			if uerr != nil {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: %v\n", uerr)
			}
			user := fsx.Root{Dir: "/"}
			statePath := disk.WatchStatePath(dirs.State)
			st, err := disk.LoadWatchState(user, statePath)
			if err != nil {
				return err
			}
			if !run {
				// Work on a copy: the table never changes the saved state.
				cp := *st
				cp.Levels = map[string]string{}
				for k, v := range st.Levels {
					cp.Levels[k] = v
				}
				st = &cp
			}
			ctx := ctxOf(cmd)
			wcfg := cfg.Host.Disk.Watch
			wcfg.Roots = disk.WatchRoots(wcfg.Roots, dirs.Home, projectRoots(dirs))
			changes, top := disk.Watch(ctx, wcfg, usage, st, disk.Walker{}, dirs.Home, time.Now())
			out := cmd.OutOrStdout()
			for _, u := range usage {
				if u.Failed {
					continue
				}
				_, _ = fmt.Fprintf(out, "%-5s %3d%%  %s (%s)\n", st.Levels[u.Dir], u.Pct, u.Dir, u.Dev)
			}
			if len(usage) == 0 {
				_, _ = fmt.Fprintln(out, "no watched filesystems")
			}
			for _, n := range disk.GrowthNotes(st) {
				_, _ = fmt.Fprintln(out, n)
			}
			for _, g := range top {
				_, _ = fmt.Fprintf(out, "grew %d bytes in a week: %s\n", g.Delta, g.Dir)
			}
			if !run {
				_, _ = fmt.Fprintln(out, "dry run, nothing saved or sent (pass --run)")
				return nil
			}
			log := events.Log{Root: user, Path: units.UserEventsPath(dirs)}
			// State is saved first: a failed notification must not repeat
			// on the next run.
			return errors.Join(st.Save(user, statePath), disk.RecordChanges(log, changes), disk.Notify(ctx, diskRunner, changes, top))
		},
	}
	cmd.Flags().BoolVar(&run, "run", false, "save state, log changes and notify (default: print the table)")
	return cmd
}

// projectRoots lists the workspace project roots; an unreadable workspace
// gives none (the watch still samples its fixed directories).
func projectRoots(dirs xdg.Dirs) []string {
	ps, _, err := workspace.Load(fsx.Root{Dir: "/"}, dirs)
	if err != nil {
		return nil
	}
	var roots []string
	for _, p := range ps {
		if p.Root != "" {
			roots = append(roots, p.Root)
		}
	}
	return roots
}
