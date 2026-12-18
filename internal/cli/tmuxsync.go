package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/reconcile"
	"github.com/mrqwer/cairn/v4/internal/rev"
	"github.com/mrqwer/cairn/v4/internal/tmux"
	"github.com/mrqwer/cairn/v4/internal/workspace"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// tmux → cairn (spec v3 §5): cairn sync sets runtime hooks at the fixed
// index 77 on the server it manages (never in tmux.conf) that run
// "cairn system poke tmux", so open views see a hand change at once. A
// hand rename of a managed session or window is drift until cairn project
// import <p> --keep adopts it, or at once with sync.adopt_tmux_renames.

// hookDriver is the part of tmux.Client that sets cairn's global hooks.
// It is kept out of wsDriver so a driver without it (the test fake) sets
// none.
type hookDriver interface {
	SetHook(ctx context.Context, hook, command string) error
	UnsetHook(ctx context.Context, hook string) error
	Hooks(ctx context.Context) (map[string]string, error)
}

var _ hookDriver = tmux.Client{}

// tmuxHookEvents are the hooks cairn sets.
var tmuxHookEvents = []string{"session-renamed", "window-renamed", "window-linked", "window-unlinked", "session-closed", "pane-exited"}

// hookSafe is what a path or socket name in a hook command may hold: no
// quoting is then needed, in tmux or in sh.
var hookSafe = regexp.MustCompile(`^[A-Za-z0-9_./+-]+$`)

// hookCommand is the tmux command of the hooks: the poke, run in the
// background by sh, marked as coming from tmux, on socket ("" = default).
func hookCommand(self, socket string) (string, error) {
	if !hookSafe.MatchString(self) {
		return "", fmt.Errorf("the cairn path %q has characters a tmux hook would need quoted", self)
	}
	env := "CAIRN_ORIGIN=tmux "
	if socket != "" {
		if !hookSafe.MatchString(socket) {
			return "", fmt.Errorf("the socket name %q has characters a tmux hook would need quoted", socket)
		}
		env += "CAIRN_TMUX_SOCKET=" + socket + " "
	}
	// Silent and always successful: a failing run-shell job puts the pane
	// the hook fired in into view mode, over whatever the user types.
	return `run-shell -b "` + env + self + ` system poke tmux >/dev/null 2>&1 || true"`, nil
}

// stableSelf refuses a cairn binary a hook must not point at: one in the
// temp directory (go run, test builds) or inside a source tree or worktree
// (a .git or go.mod above it, below the home directory), which goes away.
func stableSelf(self, home string) error {
	if self == "" || !filepath.IsAbs(self) {
		return fmt.Errorf("the cairn path %q is not absolute", self)
	}
	if t := filepath.Clean(os.TempDir()); strings.HasPrefix(self, t+"/") {
		return fmt.Errorf("cairn runs from the temp directory (%s); hooks point only at an installed cairn", self)
	}
	if strings.Contains(self, "/go-build") || strings.HasSuffix(self, ".test") {
		return fmt.Errorf("cairn runs from a build directory (%s); hooks point only at an installed cairn", self)
	}
	home = filepath.Clean(home)
	for d := filepath.Dir(self); d != "/" && d != home && strings.HasPrefix(d, home+"/"); d = filepath.Dir(d) {
		for _, m := range []string{".git", "go.mod"} {
			if _, err := wsRoot.Lstat(filepath.Join(d, m)); err == nil {
				return fmt.Errorf("cairn runs from a source tree or worktree (%s); hooks point only at an installed cairn", self)
			}
		}
	}
	return nil
}

// setTmuxHooks sets the hooks on the server of drv; ok is false when the
// driver cannot or this binary is a test binary (its hook would run the
// tests).
func setTmuxHooks(ctx context.Context, drv wsDriver, socket string) (ok bool, err error) {
	hd, can := drv.(hookDriver)
	if !can {
		return false, nil
	}
	self, err := selfPath()
	if err != nil {
		return false, err
	}
	if strings.HasSuffix(self, ".test") {
		return false, nil
	}
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return false, err
	}
	if err := stableSelf(self, dirs.Home); err != nil {
		return false, err
	}
	command, err := hookCommand(self, socket)
	if err != nil {
		return false, err
	}
	have, err := hd.Hooks(ctx)
	if err != nil {
		return false, err
	}
	for _, h := range tmuxHookEvents {
		if have[h] == command {
			continue
		}
		if err := hd.SetHook(ctx, h, command); err != nil {
			return false, err
		}
	}
	return true, nil
}

// unsetTmuxHooks removes cairn's hooks (index 77 of its six) from the
// server of drv; a hook that is not set is no error.
func unsetTmuxHooks(ctx context.Context, hd hookDriver) error {
	for _, h := range tmuxHookEvents {
		if err := hd.UnsetHook(ctx, h); err != nil && !strings.Contains(err.Error(), "no server running") {
			return err
		}
	}
	return nil
}

// syncTmuxHooks is the step of cairn sync and cairn up that sets the hooks
// when sync.tmux_hooks is on and the server runs, and removes them when it
// is false. A failure is a note: sync itself worked.
func syncTmuxHooks(cmd *cobra.Command, drv wsDriver, socket string) {
	cfg, err := loadValidConfig()
	if err != nil {
		return
	}
	ctx := ctxOf(cmd)
	if snap, err := drv.Snapshot(ctx); err != nil || len(snap.Sessions) == 0 {
		return
	}
	if !cfg.Sync.TmuxHooks {
		if hd, ok := drv.(hookDriver); ok {
			if have, err := hd.Hooks(ctx); err == nil && len(have) > 0 {
				if err := unsetTmuxHooks(ctx, hd); err != nil {
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "note: tmux hooks not removed (%v); run: cairn system tmux hooks off\n", err)
				}
			}
		}
		return
	}
	if _, err := setTmuxHooks(ctx, drv, socket); err != nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "note: tmux hooks not set (%v); hand changes in tmux show within 2 s instead\n", err)
	}
}

func newTmuxHooksCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hooks",
		Short: "The tmux hooks cairn sync sets (index 77) so cairn sees hand changes at once",
	}
	run := func(use, short string, fn func(cmd *cobra.Command, hd hookDriver, drv wsDriver) error) *cobra.Command {
		return &cobra.Command{
			Use:   use,
			Short: short,
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				drv, err := newDriver(socketName(cmd))
				if err != nil {
					return err
				}
				hd, ok := drv.(hookDriver)
				if !ok {
					return errors.New("this tmux driver cannot set hooks")
				}
				return fn(cmd, hd, drv)
			},
		}
	}
	cmd.AddCommand(
		run("status", "List the hooks cairn set", func(cmd *cobra.Command, hd hookDriver, _ wsDriver) error {
			have, err := hd.Hooks(ctxOf(cmd))
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(have) == 0 {
				_, _ = fmt.Fprintln(out, "no cairn tmux hooks are set; cairn sync sets them (unless sync.tmux_hooks = false)")
				return nil
			}
			names := make([]string, 0, len(have))
			for h := range have {
				names = append(names, h)
			}
			sort.Strings(names)
			for _, h := range names {
				_, _ = fmt.Fprintf(out, "%s[%d] %s\n", h, tmux.HookIndex, have[h])
			}
			if missing := missingHooks(have); len(missing) > 0 {
				_, _ = fmt.Fprintf(out, "missing: %s (a set-hook -gu without an index, e.g. in tmux.conf, drops them; cairn sync sets them again)\n",
					strings.Join(missing, " "))
			}
			return nil
		}),
		run("on", "Set the hooks now", func(cmd *cobra.Command, _ hookDriver, drv wsDriver) error {
			ok, err := setTmuxHooks(ctxOf(cmd), drv, socketName(cmd))
			if err != nil {
				return err
			}
			if !ok {
				return errors.New("hooks are not set from a test binary")
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "set %d tmux hooks at index %d\n", len(tmuxHookEvents), tmux.HookIndex)
			return nil
		}),
		run("off", "Remove the hooks (your own hooks at other indexes stay)", func(cmd *cobra.Command, hd hookDriver, _ wsDriver) error {
			if err := unsetTmuxHooks(ctxOf(cmd), hd); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "removed the cairn tmux hooks (index %d)\n"+
				"cairn sync sets them again; to keep them off put this in cairn.toml:\n  [sync]\n  tmux_hooks = false\n", tmux.HookIndex)
			return nil
		}),
	)
	return cmd
}

// missingHooks are cairn's hook names not in have.
func missingHooks(have map[string]string) []string {
	var out []string
	for _, h := range tmuxHookEvents {
		if _, ok := have[h]; !ok {
			out = append(out, h)
		}
	}
	return out
}

// kindAdoptRenames is the history kind of renames made in tmux taken into
// a project file.
const kindAdoptRenames = "project.adopt-renames"

// liveRenames are the renames in the live session of project id (none
// when it does not run).
func liveRenames(snap tmux.Snapshot, p workspace.Project) []reconcile.Rename {
	s, ok := liveSession(snap, p.ID)
	if !ok {
		return nil
	}
	return reconcile.Renames(p, s)
}

// adoptRenames writes renames rs of project id's live session into its file
// as one event. The caller holds the apply lock.
func adoptRenames(cmd *cobra.Command, id string, rs []reconcile.Rename) (bool, error) {
	var what []string
	for _, r := range rs {
		what = append(what, r.From+"→"+r.To)
	}
	return editProject(cmd, id, kindAdoptRenames, fmt.Sprintf("keep names changed in tmux in project %s: %s", id, strings.Join(what, ", ")),
		func(raw *workspace.Project, before []byte) (func(workspace.Project) ([]byte, bool), error) {
			text, ok := before, true
			for _, r := range rs {
				if r.Window == "" {
					if r.To == id {
						raw.Session, text = "", setTopKey(text, "session", "")
					} else {
						raw.Session, text = r.To, setTopKey(text, "session", "session = "+strconv.Quote(r.To))
					}
					continue
				}
				for i, w := range raw.Windows {
					if windowKeyOf(w) != r.Window {
						continue
					}
					raw.Windows[i].Key, raw.Windows[i].Name = r.Window, r.To
					if ok {
						text, ok = windowKeyLines(text, raw.Windows[i], i)
					}
				}
			}
			return func(want workspace.Project) ([]byte, bool) {
				if !ok {
					return nil, false
				}
				return accept(string(text), want)
			}, nil
		})
}

// keepRenames is the rename part of cairn project import <p> --keep (and
// --print): it shows the renames of project id's live session and, with
// write, adopts them (asking first on a terminal unless yes).
func keepRenames(cmd *cobra.Command, id string, write, yes bool) (n int, after string, err error) {
	r, err := prepareRead(cmd)
	if err != nil || r.drv == nil {
		return 0, "", err
	}
	p, ok := r.ws.Project(id)
	if !ok {
		return 0, "", nil
	}
	rs := liveRenames(r.snap, p)
	if len(rs) == 0 {
		return 0, "", nil
	}
	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintf(out, "# renamed in tmux, project %s:\n", id)
	for _, x := range rs {
		what := "session"
		if x.Window != "" {
			what = "window " + x.Window
		}
		_, _ = fmt.Fprintf(out, "~ %s: %s → %s\n", what, strconv.Quote(x.From), strconv.Quote(x.To))
	}
	if !write {
		return len(rs), "", nil
	}
	if !yes && interactive(cmd.InOrStdin()) {
		ok, err := ask(ctxOf(cmd), cmd.InOrStdin(), out, "Keep the new names in project "+id+"?")
		if err != nil || !ok {
			return 0, "", err
		}
	}
	unlock, err := lockApply(cmd)
	if err != nil {
		return 0, "", err
	}
	defer unlock()
	if err := checkProjectRev(id, expectedRevs(cmd)); err != nil {
		return 0, "", err
	}
	if _, err := adoptRenames(cmd, id, rs); err != nil {
		return 0, "", err
	}
	data, err := wsRoot.ReadFile(projectFile(r.ws.Dirs, id))
	if err != nil {
		return 0, "", err
	}
	_, _ = fmt.Fprintf(out, "kept %d new names in project %s\n", len(rs), id)
	return len(rs), rev.Of(data), nil
}

// pokeAdopt adopts every rename in the managed sessions when
// sync.adopt_tmux_renames is on: the step of cairn system poke tmux.
func pokeAdopt(cmd *cobra.Command) error {
	cfg, err := loadValidConfig()
	if err != nil {
		return nil
	}
	if !cfg.Sync.AdoptTmuxRenames {
		return writePokeLog(nil)
	}
	unlock, err := lockApply(cmd)
	if err != nil {
		return err
	}
	defer unlock()
	r, err := prepareRead(cmd)
	if err != nil || r.drv == nil {
		return err
	}
	// A project whose renames cannot be kept is skipped, the others are
	// still adopted; the failures go to the poke log doctor shows.
	var failed []string
	for _, p := range r.ws.Projects {
		if p.Status != workspace.StatusActive || p.Drift == workspace.DriftIgnore {
			continue
		}
		if rs := liveRenames(r.snap, p); len(rs) > 0 {
			if _, err := adoptRenames(cmd, p.ID, rs); err != nil {
				failed = append(failed, p.ID+": "+err.Error())
			}
		}
	}
	return writePokeLog(failed)
}

// pokeLogPath is where cairn system poke tmux notes the renames it could
// not keep (doctor reads it); no file means none.
func pokeLogPath(d xdg.Dirs) string { return filepath.Join(d.State, "workspace", "poke-failures.txt") }

func writePokeLog(failed []string) error {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return err
	}
	path := pokeLogPath(dirs)
	if len(failed) == 0 {
		if err := wsRoot.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := wsRoot.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	text := time.Now().UTC().Format(time.RFC3339) + " renames made in tmux not kept:\n" + strings.Join(failed, "\n") + "\n"
	return wsRoot.WriteAtomic(path, []byte(text), 0o600)
}
