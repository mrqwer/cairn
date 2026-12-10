package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/events"
	"github.com/mrqwer/cairn/internal/execx"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/host/disk"
	"github.com/mrqwer/cairn/internal/host/units"
	"github.com/mrqwer/cairn/internal/workspace"
	"github.com/mrqwer/cairn/internal/xdg"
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
