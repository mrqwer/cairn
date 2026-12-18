package plan

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"

	"github.com/mrqwer/cairn/v4/internal/execx"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/inventory"
)

// ErrModifiedByUser is returned when managed files changed since cairn wrote
// them and Force is not set.
var ErrModifiedByUser = errors.New("modified since cairn wrote them (re-run with --force to overwrite; a backup is kept)")

// Env is where and how a plan is applied.
type Env struct {
	Root        fsx.Root
	Runner      execx.Runner
	UserInv     *inventory.Inventory
	UserInvPath string
	// UserBackupDir receives backups of foreign files.
	UserBackupDir string
}

// Options constrain what Apply executes. UserOnly is kept for callers:
// every action is user-level.
type Options struct {
	Force    bool
	UserOnly bool
}

// Apply executes the pending actions of p in order. Every pending action
// is validated first (CheckUserAction); nothing runs unless all pass.
// Foreign files are backed up before being overwritten or removed. The
// inventory is saved even when an action fails, so completed work stays
// recorded.
func Apply(ctx context.Context, p Plan, env Env, opts Options) error {
	sel := p.Pending()
	if len(sel) == 0 {
		return nil
	}
	var errs []error
	var modified []string
	for _, a := range sel {
		if err := CheckUserAction(a); err != nil {
			errs = append(errs, err)
		}
		if a.State == ModifiedByUser {
			modified = append(modified, a.target())
		}
	}
	if env.UserInv == nil {
		errs = append(errs, errors.New("plan: inventory not loaded"))
	}
	if env.UserBackupDir == "" {
		errs = append(errs, errors.New("plan: no backup directory"))
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	if len(modified) > 0 && !opts.Force {
		return fmt.Errorf("%w: %s", ErrModifiedByUser, strings.Join(modified, ", "))
	}
	var runErr error
	for _, a := range sel {
		if err := env.applyOne(ctx, a); err != nil {
			runErr = fmt.Errorf("%s %s: %w", a.Kind, a.target(), err)
			break
		}
	}
	return errors.Join(runErr, env.UserInv.Save(env.Root, env.UserInvPath))
}

func classOr(c, def inventory.Class) inventory.Class {
	if c == "" {
		return def
	}
	return c
}

func (env Env) run(ctx context.Context, cmd ...string) ([]byte, error) {
	out, err := env.Runner.Run(ctx, cmd[0], cmd[1:]...)
	if err != nil {
		return out, fmt.Errorf("%s: %w: %s", strings.Join(cmd, " "), err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

func systemctl(a Action, verb string) []string {
	if a.UserUnit {
		return []string{"systemctl", "--user", verb, a.Unit}
	}
	return []string{"systemctl", verb, a.Unit}
}

// applyOne executes a and records the result in the inventory.
// Semantics beyond the obvious: RemoveFile of a managed file with a
// backup restores the backup; MakeDir on a pre-existing directory only
// records it (no chmod).
func (env Env) applyOne(ctx context.Context, a Action) error {
	inv, backupDir := env.UserInv, env.UserBackupDir
	key := a.target()
	prev, managed := inv.Get(key)
	switch a.Kind {
	case WriteFile:
		e := inventory.Entry{Path: a.Path, Policy: a.Policy, Class: classOr(a.Class, inventory.DropIn), SHA256: fsx.SHA256(a.Content)}
		if managed {
			e.Backup, e.Previous = prev.Backup, prev.Previous
		}
		switch a.State {
		case Foreign:
			b, err := env.backup(a.Path, backupDir)
			if err != nil {
				return err
			}
			e.Backup = b
		case ModifiedByUser: // keep the user's edit, but uninstall restores the original
			if _, err := env.backup(a.Path, backupDir); err != nil {
				return err
			}
		}
		mode, err := fileMode(a.Mode, defaultFileMode)
		if err != nil {
			return err
		}
		if err := env.Root.WriteAtomic(a.Path, a.Content, mode); err != nil {
			return err
		}
		inv.Upsert(e)
	case RemoveFile:
		if managed && prev.Class == inventory.ManagedDir {
			if prev.Previous == preexisting {
				inv.Delete(key) // it existed before cairn: only forget it
				return nil
			}
			return env.removeManagedDir(a.Path, inv, key)
		}
		if a.State == Foreign || a.State == ModifiedByUser {
			if _, err := env.backup(a.Path, backupDir); err != nil {
				return err
			}
		}
		if managed && prev.Backup != "" {
			data, err := env.Root.ReadFile(prev.Backup)
			if err != nil {
				return fmt.Errorf("restore backup: %w", err)
			}
			mode, err := fileMode(a.Mode, defaultFileMode)
			if err != nil {
				return err
			}
			if err := env.Root.WriteAtomic(a.Path, data, mode); err != nil {
				return err
			}
		} else if err := env.Root.Remove(a.Path); err != nil {
			return err
		}
		inv.Delete(key)
	case MakeDir:
		e := inventory.Entry{Path: a.Path, Policy: a.Policy, Class: classOr(a.Class, inventory.ManagedDir)}
		if managed {
			e.Previous = prev.Previous
		}
		if a.State == Foreign {
			e.Previous = preexisting
		}
		if e.Previous != preexisting {
			if err := env.makeDir(a); err != nil {
				return err
			}
		}
		inv.Upsert(e)
	case EnableUnit:
		previous := prev.Previous
		if !managed {
			// is-enabled exits non-zero for disabled units; its output is the state.
			out, _ := env.Runner.Run(ctx, "systemctl", systemctl(a, "is-enabled")[1:]...)
			if previous = strings.TrimSpace(firstLine(out)); previous == "" {
				previous = "unknown"
			}
		}
		if _, err := env.run(ctx, systemctl(a, "enable")...); err != nil {
			return err
		}
		inv.Upsert(inventory.Entry{Path: key, Policy: a.Policy, Class: classOr(a.Class, inventory.UnitEnable), Previous: previous})
	case DisableUnit:
		if _, err := env.run(ctx, systemctl(a, "disable")...); err != nil {
			return err
		}
		inv.Delete(key)
	case RunCommand:
		if len(a.Cmd) == 0 {
			return errors.New("empty command")
		}
		if _, err := env.run(ctx, a.Cmd...); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown action kind %q", a.Kind)
	}
	return nil
}

// removeManagedDir removes a managed directory only when it is empty; a
// non-empty one stays, together with its inventory record.
func (env Env) removeManagedDir(p string, inv *inventory.Inventory, key string) error {
	full := env.Root.Path(p)
	st, err := os.Lstat(full)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		inv.Delete(key)
		return nil
	case err != nil:
		return err
	case !st.IsDir():
		return fmt.Errorf("%s is not a directory", p)
	}
	if err := os.Remove(full); err != nil {
		if errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, syscall.EEXIST) {
			return nil
		}
		return err
	}
	inv.Delete(key)
	return nil
}

func firstLine(b []byte) string {
	s, _, _ := strings.Cut(string(b), "\n")
	return s
}

// backup copies p into dir as "<p with / replaced by %>" (mode 0600) and
// returns the backup path. An existing backup with different content is
// never overwritten; a numbered name is used instead.
func (env Env) backup(p, dir string) (string, error) {
	data, err := env.Root.ReadFile(p)
	if err != nil {
		return "", fmt.Errorf("backup %s: %w", p, err)
	}
	if err := env.Root.MkdirAll(path.Dir(dir), 0o755); err != nil {
		return "", err
	}
	if err := env.Root.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	base := dir + "/" + strings.ReplaceAll(p, "/", "%")
	for i := 0; ; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s.%d", base, i)
		}
		old, err := env.Root.ReadFile(name)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return name, env.Root.WriteAtomic(name, data, 0o600)
		case err != nil:
			return "", err
		case bytes.Equal(old, data):
			return name, nil
		}
	}
}

// makeDir creates (if missing) and chmods the directory a.Path without
// following symlinks; its parents are made as needed.
func (env Env) makeDir(a Action) error {
	mode, err := fileMode(a.Mode, defaultDirMode)
	if err != nil {
		return err
	}
	p := path.Clean(a.Path)
	full := env.Root.Path(p)
	st, err := os.Lstat(full)
	switch {
	case err == nil && st.Mode()&fs.ModeSymlink != 0:
		return fmt.Errorf("%s is a symlink; refusing to use it", p)
	case err == nil && !st.IsDir():
		return fmt.Errorf("%s exists and is not a directory", p)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	}
	missing := err != nil
	if err := env.Root.MkdirAll(path.Dir(p), 0o755); err != nil {
		return err
	}
	if missing {
		if err := os.Mkdir(full, mode); err != nil {
			return err
		}
	}
	fd, err := syscall.Open(full, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", p, err)
	}
	defer func() { _ = syscall.Close(fd) }()
	if err := syscall.Fchmod(fd, uint32(mode)); err != nil {
		return fmt.Errorf("chmod %s: %w", p, err)
	}
	return nil
}
