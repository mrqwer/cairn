package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/config"
	"github.com/mrqwer/cairn/internal/events"
	"github.com/mrqwer/cairn/internal/execx"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/host/backup"
	"github.com/mrqwer/cairn/internal/host/units"
	"github.com/mrqwer/cairn/internal/xdg"
)

// Seams for tests: the backup job's commands, tool lookups, the root its
// /sys and path: destinations are read under, and the rest: probe.
var (
	backupRunner   execx.EnvRunner = execx.OSRunner{}
	backupLookPath                 = exec.LookPath
	backupSysRoot                  = sysRoot
	backupHTTPHead                 = backup.DefaultHTTPHead
)

type backupRunJSON struct {
	Target string `json:"target"`
	backup.Result
}

func newHostBackupCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "backup", Short: "Back up the configured targets"}
	cmd.AddCommand(newBackupRunCmd())
	return cmd
}

func newBackupRunCmd() *cobra.Command {
	var run, asJSON bool
	cmd := &cobra.Command{
		Use:   "run [<name>...]",
		Short: "Back up every target, or the named ones (dry run unless --run); exits 1 only when a target failed (partial and skipped are not failures)",
		RunE: func(cmd *cobra.Command, names []string) error {
			cfg, err := loadValidConfig()
			if err != nil {
				return err
			}
			dirs, err := xdg.Resolve(os.Getenv)
			if err != nil {
				return err
			}
			b := cfg.Host.Backup
			targets, err := pickTargets(b.Targets, names)
			if err != nil {
				return err
			}
			r := backup.Runner{
				Exec: backupRunner, Root: backupSysRoot, Tools: backup.DetectTools(backupLookPath),
				Dirs: dirs, Home: dirs.Home, HTTPHead: backupHTTPHead,
				Log: events.Log{Root: fsx.Root{Dir: "/"}, Path: units.UserEventsPath(dirs)},
			}
			user := os.Getenv("USER")
			roots := projectRoots(dirs)
			ctx := ctxOf(cmd)
			var results []backupRunJSON
			var failedNames []string
			var errs []error
			for _, t := range targets {
				var res backup.Result
				tg, err := backup.Resolve(t, b, dirs.Home, user, roots)
				if err != nil {
					res = backup.Result{Status: backup.StatusFailed, Reason: err.Error()}
					if run {
						errs = append(errs, r.Record(t.Name, res))
					}
				} else {
					var rerr error
					res, rerr = r.Run(ctx, tg, b, !run)
					errs = append(errs, rerr)
				}
				if res.Status == backup.StatusFailed {
					failedNames = append(failedNames, t.Name)
				}
				results = append(results, backupRunJSON{Target: t.Name, Result: res})
			}
			out := cmd.OutOrStdout()
			if asJSON {
				if results == nil {
					results = []backupRunJSON{}
				}
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				if err := enc.Encode(results); err != nil {
					return err
				}
			} else {
				for _, res := range results {
					line := res.Target + ": " + res.Status
					if res.Status != backup.StatusOK && res.Reason != "" {
						line += " (" + res.Reason + ")"
					}
					if res.Snapshot != "" {
						line += fmt.Sprintf(", snapshot %s, %d bytes added", res.Snapshot, res.Bytes)
					}
					_, _ = fmt.Fprintln(out, line)
					for _, c := range res.Commands {
						_, _ = fmt.Fprintf(out, "  run: %s\n", c)
					}
				}
				if len(results) == 0 {
					_, _ = fmt.Fprintln(out, "no backup targets configured")
				}
				if !run {
					_, _ = fmt.Fprintln(out, "dry run, nothing backed up (pass --run)")
				}
			}
			if len(failedNames) > 0 {
				errs = append(errs, fmt.Errorf("backup failed: %s", strings.Join(failedNames, ", ")))
			}
			return errors.Join(errs...)
		},
	}
	cmd.Flags().BoolVar(&run, "run", false, "back up for real and log the results (default: print the commands)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the results as JSON")
	return cmd
}

// pickTargets returns the targets named (all when none), in config order.
func pickTargets(all []config.BackupTarget, names []string) ([]config.BackupTarget, error) {
	if len(names) == 0 {
		return all, nil
	}
	for _, n := range names {
		if !slices.ContainsFunc(all, func(t config.BackupTarget) bool { return t.Name == n }) {
			return nil, fmt.Errorf("no backup target named %q", n)
		}
	}
	var out []config.BackupTarget
	for _, t := range all {
		if slices.Contains(names, t.Name) {
			out = append(out, t)
		}
	}
	return out, nil
}
