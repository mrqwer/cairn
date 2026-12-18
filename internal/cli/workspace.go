package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/agents/account"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/knowledge"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// wsDriver is the part of tmux.Client the workspace commands use.
type wsDriver interface {
	Snapshot(ctx context.Context) (tmux.Snapshot, error)
	NewSession(ctx context.Context, name string, w, h int, win tmux.WindowSpec) (sessionID, windowID, paneID string, err error)
	NewWindow(ctx context.Context, sessionID string, win tmux.WindowSpec) (windowID, paneID string, err error)
	SplitPane(ctx context.Context, targetPane, dir string, percent int, p tmux.PaneSpec) (paneID string, err error)
	SelectLayout(ctx context.Context, windowID, layoutString string) error
	SetOption(ctx context.Context, scope, target, name, value string) error
	UnsetOption(ctx context.Context, scope, target, name string) error
	RespawnPane(ctx context.Context, paneID string, argv []string) error
	SwapPanes(ctx context.Context, paneA, paneB string) error
	KillWindow(ctx context.Context, id string) error
	RenameWindow(ctx context.Context, id, name string) error
	RenameSession(ctx context.Context, id, name string) error
	MoveWindow(ctx context.Context, src, dst string, before bool) error
	KillSession(ctx context.Context, id string) error
	BreakPane(ctx context.Context, paneID, name string) (windowID string, err error)
	KillPane(ctx context.Context, id string) error
	PaneIdle(pid int) (bool, error)
	SessionIDByKey(ctx context.Context, key string) (string, bool, error)
	SocketPath(ctx context.Context) (string, error)
	SwitchClientHere(ctx context.Context, sessionID, client, tmuxEnv, tmuxPane string) error
	SelectPane(ctx context.Context, paneID string) error
	SetEnvironment(ctx context.Context, name, value string) error
}

var errNoTmux = errors.New("tmux not found in PATH")

// realDriver returns the tmux client for socket ("" = tmux's default server).
func realDriver(socket string) (wsDriver, error) {
	if _, err := exec.LookPath("tmux"); err != nil {
		return nil, errNoTmux
	}
	return tmux.NewClient(socket), nil
}

// Seams for tests: the tmux driver, process replacement (attach) and the
// editor run by project edit.
var (
	newDriver   = realDriver
	execProcess = func(argv []string) error {
		path, err := exec.LookPath(argv[0])
		if err != nil {
			return errNoTmux
		}
		return execx.Exec(path, argv, os.Environ())
	}
	runEditor = func(argv []string) error {
		c := exec.Command(argv[0], argv[1:]...)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
		return c.Run()
	}
	// attachTTY reports whether tmux attach can take over this process's
	// terminal: stdin is one.
	attachTTY = func() bool { return isTerminal(os.Stdin) }
	// interactive reports whether answers can be read from in (a terminal).
	interactive = func(in io.Reader) bool {
		f, ok := in.(*os.File)
		if !ok {
			return false
		}
		return isTerminal(f)
	}
)

// isTerminal reports whether f is a terminal: /dev/null and other character
// devices answer no, only a tty accepts the termios query.
func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), term.IoctlGetTermios)
	return err == nil
}

// wsRoot is the filesystem the workspace commands read and write.
var wsRoot = fsx.Root{Dir: "/"}

// socketName is --socket, else $CAIRN_TMUX_SOCKET, else inside tmux ""
// (the server this runs in: tmux reads $TMUX), else tmux.socket of
// cairn.toml ("default": tmux's default server), else outsideTmuxSocket.
func socketName(cmd *cobra.Command) string {
	if s, _ := cmd.Flags().GetString("socket"); s != "" {
		return s
	}
	if s := os.Getenv("CAIRN_TMUX_SOCKET"); s != "" || os.Getenv("TMUX") != "" {
		return s
	}
	if cfg, _, err := loadConfig(); err == nil && cfg.Tmux.Socket != "" {
		if cfg.Tmux.Socket == stampSocketDefault {
			return ""
		}
		return cfg.Tmux.Socket
	}
	return outsideTmuxSocket()
}

// wsState is the loaded workspace configuration (view.Workspace).
type wsState = view.Workspace

// loadWorkspace resolves the XDG dirs and loads every project file. A broken
// file is reported in LoadErrs; the other projects stay usable.
func loadWorkspace() (*wsState, error) {
	e, err := baseEnv()
	if err != nil {
		return nil, err
	}
	return view.LoadWorkspace(e)
}

// printLoadErrors warns about project files that could not be loaded.
func printLoadErrors(w io.Writer, lerrs []workspace.LoadError) {
	st, styled := styleFor(w)
	for _, le := range lerrs {
		line := le.Error() + "; fix: cairn project edit " + strings.TrimSuffix(filepath.Base(le.File), ".toml") + " (cairn doctor lists every broken file)"
		if styled {
			_, _ = fmt.Fprintf(w, " %s %s\n", st.Yellow("!"), line)
			continue
		}
		_, _ = fmt.Fprintf(w, "skipped %s\n", line)
	}
}

func projectsDir(d xdg.Dirs) string { return filepath.Join(d.Config, "projects") }

// projectFile is the config file of id. Callers must have checked id with
// checkID, so it cannot contain '/' or "..".
func projectFile(d xdg.Dirs, id string) string { return filepath.Join(projectsDir(d), id+".toml") }

// checkID applies the project id slug rule before any path is built from id.
func checkID(id string) error { return view.CheckID(id) }

// historyLockWait bounds how long undo and restore wait for each writer
// lock (a seam for tests).
var historyLockWait = 30 * time.Second

// configUndoHook replaces the config hub's per-entry undo of config.*
// events (a seam for tests; nil uses confighub.UndoHook over the hub
// environment as configured when the undo runs).
var configUndoHook history.UndoHook

// hubBasesFn computes the config-hub tool bases (a seam for tests).
var hubBasesFn = hubHistoryBases

// historyStore is the config history. Undo may write project files, the
// curated overlays of agent conversations (names, tags, archive, removal)
// and knowledge notes; for accounts.default events also cairn.toml; for config.* events only, also the AI tools' config
// files below their bases and the hub layers' hub.toml (KindRoots, loaded
// only by undo and restore), and then only paths a currently enabled
// target produces (KindGuards); config.* events are undone per entry.
func historyStore(d xdg.Dirs) history.Store {
	return historyStoreCtx(context.Background(), d)
}

// historyStoreCtx is historyStore whose lock waits end when ctx is done
// (Ctrl-C during undo or restore).
func historyStoreCtx(ctx context.Context, d xdg.Dirs) history.Store {
	// Finish records are history events too: their directory is allowed
	// as configured now (an unreadable configuration allows the defaults only).
	configured := ""
	if cfg, _, err := config.Load(wsRoot, d, os.Getenv); err == nil && len(cfg.Validate()) == 0 {
		configured = cfg.Knowledge.Root
	}
	kroots := knowledge.HistoryRoots(d, configured)
	roots := append([]string{projectsDir(d), agentStore(d).CuratedDir(), task.Dir(d), account.RegistryDir(d)}, kroots...)
	// Knowledge roots and tool bases are confined: undo never follows a
	// symlink below them and refuses when one is missing. Undo and restore
	// take the confighub lock, then the knowledge lock (the fixed order; both
	// with a bounded wait) and release them in reverse.
	h := history.Store{Root: wsRoot, Path: filepath.Join(d.State, "history.jsonl"), AllowedRoots: roots, Confined: kroots,
		Origin: view.OriginFromEnv(os.Getenv), Notify: noteHistory(d),
		KindRoots: map[string]history.RootsFunc{"config.": func() ([]string, error) { return hubBasesFn(d) },
			// account default without --project writes cairn.toml.
			"accounts.default": func() ([]string, error) { return configRoots(d), nil }},
		Lock: func() (func(), error) {
			releaseHub, err := confighub.WriterLockCtx(ctx, d, historyLockWait)()
			if err != nil {
				return nil, err
			}
			releaseKnowledge, err := knowledge.WriterLock(d, historyLockWait)()
			if err != nil {
				releaseHub()
				return nil, err
			}
			return func() { releaseKnowledge(); releaseHub() }, nil
		}}
	h.KindGuards = map[string]history.GuardFunc{"config.": func() func(string) error {
		e, ds, _ := hubHistoryEnv(d)
		return func(p string) error { return confighub.CheckUndoPath(e, ds, p) }
	}, "accounts.default": func() func(string) error {
		// Of the config directory only cairn.toml and the project files.
		return func(p string) error {
			if _, ok := strings.CutPrefix(p, projectsDir(d)+"/"); ok || isUserConfig(d, p) {
				return nil
			}
			return fmt.Errorf("%s: an account default writes only cairn.toml and project files", p)
		}
	}}
	settingsHooks(&h, d)
	hook := configUndoHook
	if hook == nil {
		hook = func(ev history.Event, cur func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
			e, ds, _ := hubHistoryEnv(d)
			return confighub.UndoHook(e, ds)(ev, cur)
		}
	}
	h.UndoHooks = map[string]history.UndoHook{"config.": hook}
	hooksHistory(&h, d)
	h.RestoreChecks = map[string]func(history.Event) error{"config.": func(ev history.Event) error {
		e, ds, _ := hubHistoryEnv(d)
		return confighub.RestoreCheck(e, ds)(ev)
	}}
	addTrashHooks(&h, d)
	boardHistory(&h, d)
	return h
}

// hubHistoryBases is every existing writable config-hub tool base and hub
// layer directory, as configured now. A descriptor or project that cannot
// be loaded leaves out only what it cannot resolve, and is returned as the
// hint of why.
func hubHistoryBases(d xdg.Dirs) ([]string, error) {
	e, ds, hint := hubHistoryEnv(d)
	return confighub.UndoBases(e, ds), hint
}

// hubHistoryEnv is the config hub environment undo and restore check
// paths against: profile, follow roots and projects as configured now, and
// the descriptors; hint says what could not be loaded.
func hubHistoryEnv(d xdg.Dirs) (confighub.Env, []confighub.Descriptor, error) {
	var hints []string
	e := confighub.Env{XDG: d, Getenv: os.Getenv, LookPath: hubLookPath, Now: time.Now}
	if cfg, _, err := config.Load(wsRoot, d, os.Getenv); err == nil {
		e.Profile, e.Tools, e.FollowRoots = cfg.Profile, cfg.Confighub.Tools, view.HubFollowRoots(cfg, d)
	}
	ps, lerrs, err := workspace.Load(wsRoot, d)
	if err != nil {
		hints = append(hints, "projects: "+err.Error())
	}
	for _, le := range lerrs {
		hints = append(hints, le.Error())
	}
	for _, p := range ps {
		e.Projects = append(e.Projects, confighub.Project{ID: p.ID, Root: p.Root})
	}
	e = e.WithMemo()
	ds, dps := confighub.LoadDescriptors(e)
	for _, p := range dps {
		if !p.Warn {
			hints = append(hints, p.String())
		}
	}
	var hint error
	if len(hints) > 0 {
		hint = errors.New(ui.SafeLine(strings.Join(hints, "; ")))
	}
	return e, ds, hint
}

// prompting is true while ask waits for an answer; main does not announce
// "finishing the current step" for an interrupt that lands on a prompt.
var prompting atomic.Bool

// Prompting reports whether a confirmation prompt is waiting for input.
func Prompting() bool { return prompting.Load() }

// exitInterrupted is the exit code of a prompt abandoned with Ctrl-C (128+SIGINT).
const exitInterrupted = 130

// ask prints question and reports whether the answer is yes. When ctx is
// cancelled (Ctrl-C, SIGTERM) before an answer arrives it returns an
// ExitError with code 130 and nothing is applied; the goroutine still
// reading in is left behind and ends with the process.
func ask(ctx context.Context, in io.Reader, out io.Writer, question string) (bool, error) {
	line, err := askLine(ctx, in, out, question+" [y/N] ")
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes", err
}

// askLine prints prompt and returns the line typed (ask's handling of an
// interrupt).
func askLine(ctx context.Context, in io.Reader, out io.Writer, prompt string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", &ExitError{Code: exitInterrupted}
	}
	_, _ = fmt.Fprint(out, prompt)
	prompting.Store(true)
	defer prompting.Store(false)
	lines := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(in).ReadString('\n')
		lines <- line
	}()
	select {
	case <-ctx.Done():
		_, _ = fmt.Fprintln(out, "\ninterrupted, nothing changed")
		return "", &ExitError{Code: exitInterrupted}
	case line := <-lines:
		return line, nil
	}
}

// mayBeMidApply reports whether c, with its flags as parsed, can be in the
// middle of changing the system or the tmux server.
func mayBeMidApply(c *cobra.Command) bool {
	if c == nil {
		return false
	}
	flag := func(name string) bool {
		v, _ := c.Flags().GetBool(name)
		return v
	}
	path, _ := currentSpelling(c) // old spellings count as their current one
	switch path {
	case "cairn sync":
		return !flag("plan")
	case "cairn open", "cairn undo", "cairn new",
		"cairn history restore", "cairn config init", "cairn host apply", "cairn host uninstall", "cairn host repair",
		"cairn config apply", "cairn config rm", "cairn config release", "cairn config adopt", "cairn config trust", "cairn config untrust",
		"cairn system tmux service install", "cairn system tmux service uninstall", "cairn system init",
		"cairn agent new", "cairn agent open", "cairn agent archive", "cairn agent rm",
		"cairn task new", "cairn task open", "cairn task recover", "cairn task finish":
		return true
	case "cairn project import":
		return !flag("print") && !flag("list")
	case "cairn project import --keep": // capture --write
		return true
	}
	return false
}

// running is the command main is executing (set before its RunE).
var running atomic.Pointer[cobra.Command]

// MayBeMidApply reports whether the running command is one that can be
// interrupted in the middle of applying changes, so that main may say it is
// finishing the current step. Prompts and read-only commands are not.
func MayBeMidApply() bool { return !Prompting() && mayBeMidApply(running.Load()) }

// tmuxClientSocket is the socket path of the tmux client cairn runs in
// (TMUX is "<socket path>,<pid>,<session>"), or "" outside tmux.
func tmuxClientSocket() string {
	path, _, _ := strings.Cut(os.Getenv("TMUX"), ",")
	return path
}
