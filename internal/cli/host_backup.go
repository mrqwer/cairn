package cli

import (
	"bufio"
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

	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/host/backup"
	"github.com/mrqwer/cairn/v3/internal/host/disk"
	"github.com/mrqwer/cairn/v3/internal/host/units"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Seams for tests: the backup job's commands, tool lookups, the root its
// /sys and path: destinations are read under, and the rest: probe.
var (
	backupRunner   execx.EnvRunner = execx.OSRunner{}
	backupLookPath                 = exec.LookPath
	backupSysRoot                  = sysRoot
	backupHTTPHead                 = backup.DefaultHTTPHead
	// backupMounted is the path: target mount check (nil: st_dev walk).
	backupMounted func(string) bool
	// backupTTY reports whether init can ask on the terminal.
	backupTTY = func(*cobra.Command) bool { return isTerminal(os.Stdin) && isTerminal(os.Stdout) }
	// backupReadPassword reads one line from /dev/tty without echo.
	backupReadPassword = readPasswordTTY
	// backupStdinRunner runs a command with stdin as its input (the
	// password goes to secret-tool this way, never on argv).
	backupStdinRunner = func(stdin io.Reader) execx.Runner { return execx.OSRunner{Stdin: stdin} }
)

type backupRunJSON struct {
	Target string `json:"target"`
	backup.Result
}

func newHostBackupCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "backup", Short: "Back up the configured targets"}
	cmd.AddCommand(newBackupRunCmd(), newBackupVerifyCmd(), newBackupInitCmd(), newBackupTestCmd())
	return cmd
}

func newBackupRunCmd() *cobra.Command {
	var run, asJSON, onMount bool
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
			r := newBackupRunner(dirs, b)
			r.OnMount = onMount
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
	cmd.Flags().BoolVar(&onMount, "on-mount", false, "started by the disk's mount unit: skip a target whose last success is younger than its interval")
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

// newBackupRunner is the job runner every backup command uses.
func newBackupRunner(dirs xdg.Dirs, b config.Backup) backup.Runner {
	return backup.Runner{
		Exec: backupRunner, Root: backupSysRoot, Tools: backup.DetectTools(backupLookPath),
		Dirs: dirs, Home: dirs.Home, HTTPHead: backupHTTPHead, Config: b, Mounted: backupMounted,
		Log: events.Log{Root: fsx.Root{Dir: "/"}, Path: units.UserEventsPath(dirs)},
	}
}

// oneTarget loads the config and resolves the target called name.
func oneTarget(name string) (backup.Runner, backup.Target, xdg.Dirs, error) {
	cfg, err := loadValidConfig()
	if err != nil {
		return backup.Runner{}, backup.Target{}, xdg.Dirs{}, err
	}
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return backup.Runner{}, backup.Target{}, xdg.Dirs{}, err
	}
	b := cfg.Host.Backup
	ts, err := pickTargets(b.Targets, []string{name})
	if err != nil {
		return backup.Runner{}, backup.Target{}, xdg.Dirs{}, err
	}
	tg, err := backup.Resolve(ts[0], b, dirs.Home, os.Getenv("USER"), projectRoots(dirs))
	if err != nil {
		return backup.Runner{}, backup.Target{}, xdg.Dirs{}, err
	}
	return newBackupRunner(dirs, b), tg, dirs, nil
}

func printBackupResults(out io.Writer, results []backupRunJSON) {
	for _, res := range results {
		line := res.Target + ": " + res.Status
		if res.Reason != "" && (res.Status != backup.StatusOK || res.Reason != "dry run") {
			line += " (" + res.Reason + ")"
		}
		_, _ = fmt.Fprintln(out, line)
		for _, c := range res.Commands {
			_, _ = fmt.Fprintf(out, "  run: %s\n", c)
		}
	}
	if len(results) == 0 {
		_, _ = fmt.Fprintln(out, "no backup targets configured")
	}
}

func newBackupVerifyCmd() *cobra.Command {
	var run, due bool
	cmd := &cobra.Command{
		Use:   "verify [<name>...]",
		Short: "Verify every target, or the named ones: weekly restic check and prune, monthly sample restore or mirror compare (dry run unless --run)",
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
			user := fsx.Root{Dir: "/"}
			statePath := backup.VerifyStatePath(dirs.State)
			st, err := backup.LoadVerifyState(user, statePath)
			if err != nil {
				return err
			}
			r := newBackupRunner(dirs, b)
			ctx := ctxOf(cmd)
			var results []backupRunJSON
			var failedNames, roots []string
			var errs []error
			ran := false
			for _, t := range targets {
				var res backup.Result
				tg, err := backup.Resolve(t, b, dirs.Home, os.Getenv("USER"), projectRoots(dirs))
				switch {
				case err != nil:
					res = backup.Result{Status: backup.StatusFailed, Reason: err.Error()}
				case !run:
					res = r.VerifyPlan(tg, st, due)
				default:
					var rerr error
					res, rerr = r.Verify(ctx, tg, st, due, nil)
					errs = append(errs, rerr)
					roots = append(roots, tg.Roots...)
					ran = ran || res.Reason != backup.ReasonNotDue
				}
				if res.Status == backup.StatusFailed {
					failedNames = append(failedNames, t.Name)
				}
				results = append(results, backupRunJSON{Target: t.Name, Result: res})
			}
			if run && ran && b.LargeFile.Bytes > 0 {
				st.Large = backup.LargeFiles(disk.Walker{}, roots, b.LargeFile.Bytes, backup.LargeFilesKept)
			}
			if run {
				errs = append(errs, st.Save(user, statePath))
			}
			out := cmd.OutOrStdout()
			printBackupResults(out, results)
			if !run {
				_, _ = fmt.Fprintln(out, "dry run, nothing verified (pass --run)")
			}
			if len(failedNames) > 0 {
				errs = append(errs, fmt.Errorf("backup verification failed: %s", strings.Join(failedNames, ", ")))
			}
			return errors.Join(errs...)
		},
	}
	cmd.Flags().BoolVar(&run, "run", false, "verify for real and record the results (default: print the commands)")
	cmd.Flags().BoolVar(&due, "due", false, "run only the steps whose interval has passed (check 7 days, sample 30 days)")
	return cmd
}

func newBackupTestCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "test <name>",
		Short: "Check that a target is reachable and its repository opens",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, tg, _, err := oneTarget(args[0])
			if err != nil {
				return err
			}
			res := r.Test(ctxOf(cmd), tg)
			if res.Status != backup.StatusOK {
				cmd.Printf("%s: %s (%s)\n", tg.Name, res.Status, res.Reason)
				return fmt.Errorf("backup target %s did not pass the test", tg.Name)
			}
			cmd.Printf("%s: %s\n", tg.Name, res.Reason)
			return nil
		},
	}
}

func newBackupInitCmd() *cobra.Command {
	var yes, force bool
	cmd := &cobra.Command{
		Use:   "init <name>",
		Short: "Store a target's repository password (keyring, or the headless file) and create the restic repository",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, tg, dirs, err := oneTarget(args[0])
			if err != nil {
				return err
			}
			ctx := ctxOf(cmd)
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "backup target %s: %s to %s\n", tg.Name, tg.Kind, ui.SafeLine(tg.Dest))
			for _, root := range tg.Roots {
				_, _ = fmt.Fprintf(out, "  root %s\n", ui.SafeLine(root))
			}
			if tg.Snapshot() {
				where := "the keyring (secret-tool)"
				if tg.Headless {
					where = filepath.Join(dirs.Config, "secrets", "backup-"+tg.Name) + " (mode 0600)"
				}
				_, _ = fmt.Fprintf(out, "  the password is asked twice on the terminal; restic init runs, then it is stored in %s\n", where)
			} else {
				_, _ = fmt.Fprintln(out, "  a mirror needs nothing created; only reachability is tested")
			}
			if !yes {
				if !backupTTY(cmd) {
					return errors.New("refusing to initialise without confirmation: standard input is not a terminal; pass --yes")
				}
				ok, err := ask(ctx, cmd.InOrStdin(), out, "Initialise this target?")
				if err != nil {
					return err
				}
				if !ok {
					_, _ = fmt.Fprintln(out, "nothing changed")
					return nil
				}
			}
			if m := r.Tools.Missing(tg); len(m) > 0 {
				return fmt.Errorf("backup target %s: %s not installed", tg.Name, strings.Join(m, ", "))
			}
			if reason := r.Reachable(ctx, tg); reason != "" {
				return fmt.Errorf("backup target %s: unreachable: %s", tg.Name, reason)
			}
			if !tg.Snapshot() {
				_, _ = fmt.Fprintf(out, "%s: reachable\n", tg.Name)
				return nil
			}
			if err := initRepository(ctx, cmd, r, tg, dirs, force); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(out, "%s: repository initialised; check it with: cairn host backup test %s\n", tg.Name, tg.Name)
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation (the password is still asked on the terminal)")
	cmd.Flags().BoolVar(&force, "force", false, "replace an existing keyring entry for the target")
	return cmd
}

// initRepository creates the restic repository and only then stores its
// password, so a failed init stores nothing. A headless target whose
// password file exists uses it as it is. An existing keyring entry is
// never replaced without force. The new password reaches restic only
// through a 0600 file in a private runtime directory, removed afterwards.
func initRepository(ctx context.Context, cmd *cobra.Command, r backup.Runner, tg backup.Target, dirs xdg.Dirs, force bool) error {
	file := filepath.Join(dirs.Config, "secrets", "backup-"+tg.Name)
	runInit := func(pw backup.PasswordSource) error {
		c := backup.ResticInit(tg, pw)
		if b, err := backupRunner.RunEnv(ctx, c.Env, c.Argv[0], c.Argv[1:]...); err != nil {
			return fmt.Errorf("restic init: %s", ui.SafeLine(strings.TrimSpace(string(b))+" "+err.Error()))
		}
		return nil
	}
	if tg.Headless {
		if _, err := os.Lstat(file); err == nil {
			cmd.Printf("%s exists; using it\n", file)
			pw, err := backup.Password(tg, dirs, r.Tools, fsx.Root{Dir: "/"})
			if err != nil {
				return err
			}
			return runInit(pw)
		}
	} else {
		// lookup prints the password: it is only tested for, then cleared.
		b, err := backupRunner.Run(ctx, "secret-tool", "lookup", "service", "cairn-backup", "target", tg.Name)
		exists := err == nil && len(bytes.TrimSpace(b)) > 0
		clear(b)
		if exists && !force {
			return fmt.Errorf("the keyring already has a password for backup target %s; nothing changed (pass --force to replace it)", tg.Name)
		}
	}
	pw, err := backupReadPassword("Repository password for " + tg.Name + ": ")
	if err != nil {
		return err
	}
	defer clear(pw)
	again, err := backupReadPassword("Repeat the password: ")
	if err != nil {
		return err
	}
	defer clear(again)
	if len(pw) == 0 {
		return errors.New("empty password; nothing stored")
	}
	if !bytes.Equal(pw, again) {
		return errors.New("the passwords differ; nothing stored")
	}
	if err := os.MkdirAll(dirs.Runtime, 0o700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dirs.Runtime, "init-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	pwFile := filepath.Join(tmp, "password")
	if err := writePrivate(pwFile, pw); err != nil {
		return err
	}
	if err := runInit(backup.PasswordSource{File: pwFile}); err != nil {
		return err
	}
	if tg.Headless {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return err
		}
		return writePrivate(file, pw)
	}
	label := "cairn backup " + tg.Name
	if b, err := backupStdinRunner(bytes.NewReader(pw)).Run(ctx, "secret-tool", "store", "--label", label,
		"service", "cairn-backup", "target", tg.Name); err != nil {
		return fmt.Errorf("repository created, but secret-tool store failed: %s", ui.SafeLine(strings.TrimSpace(string(b))+" "+err.Error()))
	}
	return nil
}

// writePrivate creates p (mode 0600, never over an existing file) with b.
func writePrivate(p string, b []byte) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	return errors.Join(werr, f.Close())
}

// readPasswordTTY prints prompt on /dev/tty and reads one line from it
// with echo off; the terminal state is restored afterwards.
func readPasswordTTY(prompt string) ([]byte, error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("no terminal to ask the password on: %w", err)
	}
	defer func() { _ = tty.Close() }()
	fd := int(tty.Fd())
	old, err := unix.IoctlGetTermios(fd, term.IoctlGetTermios)
	if err != nil {
		return nil, fmt.Errorf("no terminal to ask the password on: %w", err)
	}
	noEcho := *old
	noEcho.Lflag &^= unix.ECHO
	noEcho.Lflag |= unix.ICANON | unix.ISIG
	if err := unix.IoctlSetTermios(fd, term.IoctlSetTermios, &noEcho); err != nil {
		return nil, err
	}
	defer func() { _ = unix.IoctlSetTermios(fd, term.IoctlSetTermios, old) }()
	if _, err := tty.WriteString(prompt); err != nil {
		return nil, err
	}
	line, err := bufio.NewReader(tty).ReadBytes('\n')
	_, _ = tty.WriteString("\n")
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return bytes.TrimRight(line, "\r\n"), nil
}
