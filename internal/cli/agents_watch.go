package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/agents/notify"
	"github.com/mrqwer/cairn/internal/config"
	"github.com/mrqwer/cairn/internal/execx"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/host"
	"github.com/mrqwer/cairn/internal/inventory"
	"github.com/mrqwer/cairn/internal/plan"
	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/workspace"
	"github.com/mrqwer/cairn/internal/xdg"
)

// Seams for tests: how notify-send is found and run. The cli tests' TestMain
// makes it "not found", so no test sends a real notification.
var (
	notifyLookPath              = exec.LookPath
	notifyRunner   execx.Runner = execx.OSRunner{}
)

// Watch unit (opt-in), kept in its own inventory so the tmux service's
// uninstall never removes it and the other way round.
const (
	watchUnit   = "cairn-agents-watch.service"
	watchPolicy = "agents-watch"
)

func newAgentsWatchCmd() *cobra.Command {
	var once bool
	var interval time.Duration
	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Send a desktop notification when a conversation waits for you, finishes or fails",
		Long: "Polls the conversation records (no tmux, no tool is called) and runs notify-send when a\n" +
			"conversation's state changes to waiting, done or failed. Only transitions notify: the first run\n" +
			"only records the current states. The same state of one conversation notifies again only after\n" +
			"agents.notify.min_interval, and at most agents.notify.max_per_minute go out per minute.\n" +
			"agents.notify.enabled = false keeps it quiet. One watcher runs at a time.\n\n" +
			"Run it in a terminal, or install the opt-in user unit: cairn agents watch install.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dirs, err := stateDirs()
			if err != nil {
				return err
			}
			unlock, err := lockWatch(dirs.State)
			if err != nil {
				return err
			}
			defer unlock()
			w := &watcher{dirs: dirs, store: agentStore(dirs), out: cmd.OutOrStdout()}
			ctx := ctxOf(cmd)
			if once {
				return w.tick(ctx, time.Now().UTC())
			}
			if interval < 100*time.Millisecond {
				return fmt.Errorf("--interval %s is too short (at least 100ms)", interval)
			}
			ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, os.Interrupt)
			defer stop()
			t := time.NewTicker(interval)
			defer t.Stop()
			for {
				if err := w.tick(ctx, time.Now().UTC()); err != nil {
					_, _ = fmt.Fprintln(w.out, "watch:", err)
				}
				select {
				case <-ctx.Done():
					return nil
				case <-t.C:
				}
			}
		},
	}
	cmd.Flags().BoolVar(&once, "once", false, "check once and exit")
	cmd.Flags().DurationVar(&interval, "interval", 2*time.Second, "how often the records are read")
	cmd.AddCommand(newAgentsWatchInstallCmd(), newAgentsWatchUninstallCmd())
	return cmd
}

// lockWatch takes the single-watcher lock under the state dir.
func lockWatch(state string) (func(), error) {
	dir := filepath.Join(state, "agents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "watch.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, errors.New("cairn agents watch is already running")
		}
		return nil, err
	}
	return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }, nil
}

// watcher is one cairn agents watch.
type watcher struct {
	dirs  xdg.Dirs
	store conv.Store
	out   io.Writer
	// said keeps one-time notes from repeating every tick.
	said map[string]bool
	// good is the last notification config that loaded and validated.
	good *notify.Config
}

func (w *watcher) note(key, format string, a ...any) {
	if w.said == nil {
		w.said = map[string]bool{}
	}
	if w.said[key] {
		return
	}
	w.said[key] = true
	_, _ = fmt.Fprintf(w.out, format+"\n", a...)
}

// config reads agents.notify again each tick, so a change applies without
// a restart. It fails closed: a configuration that does not load, or whose
// agents.notify keys are invalid, keeps the last good one, and with none
// yet notifications stay off. An error never turns them on.
func (w *watcher) config() notify.Config {
	fallback := func(why string) notify.Config {
		if w.good != nil {
			w.note("config:"+why, "note: %s; keeping the last good notification settings", why)
			return *w.good
		}
		w.note("config:"+why, "note: %s; notifications stay off until it is fixed", why)
		return notify.Config{}
	}
	c, _, err := config.Load(wsRoot, w.dirs, os.Getenv)
	if err != nil {
		return fallback(err.Error())
	}
	for _, fe := range c.Validate() {
		if strings.HasPrefix(fe.Key, "agents.notify.") {
			return fallback(fe.Error())
		}
	}
	n := c.Agents.Notify
	good := notify.Config{Enabled: n.Enabled, MinInterval: n.MinInterval.Duration, MaxPerMinute: n.MaxPerMinute}
	w.good = &good
	return good
}

// effectiveState is the recorded state, except that a live state whose
// tool is not running (its lock is dead: a crash or reboot) is stopped, as
// cairn status counts it.
func (w *watcher) effectiveState(c conv.Conversation) string {
	s := view.StateOf(c)
	if view.LiveState(s) && !w.store.LockLive(c.Tool, "cairn-"+c.ID) {
		return conv.StateStopped
	}
	return s
}

func (w *watcher) ledgerPath() string { return filepath.Join(w.dirs.State, "agents", "notify.json") }

// tick reads the records once, sends what changed and saves the ledger.
func (w *watcher) tick(ctx context.Context, now time.Time) error {
	cfg := w.config()
	if !cfg.Enabled {
		w.note("off", "notifications are off (agents.notify.enabled = false); states are still followed")
	}
	root := fsx.Root{Dir: "/"}
	l, err := notify.LoadLedger(root, w.ledgerPath())
	if err != nil {
		return err
	}
	before, _ := json.Marshal(l)
	cs, err := w.store.List(conv.Filter{})
	if err != nil {
		return err
	}
	notices, held := notify.Decide(&l, cs, w.effectiveState, cfg, now)
	if len(notices) > 0 {
		bin, err := notifyLookPath("notify-send")
		if err != nil || bin == "" {
			w.note("bin", "notify-send is not installed (package libnotify); no desktop notifications are shown")
		} else {
			for _, n := range notices {
				if err := notify.Send(ctx, notifyRunner, bin, n); err != nil {
					_, _ = fmt.Fprintln(w.out, "watch:", err)
					continue
				}
				_, _ = fmt.Fprintf(w.out, "notified: %s %s\n", ui.SafeLine(convTitle(conv.Conversation{ID: n.ID, Name: n.Name})), n.State)
			}
		}
	}
	if held > 0 {
		_, _ = fmt.Fprintf(w.out, "held back %d notification(s): more than %d a minute (agents.notify.max_per_minute)\n", held, cfg.MaxPerMinute)
	}
	// Written only when it changed: the loop runs every 2 s.
	if after, _ := json.Marshal(l); bytes.Equal(before, after) {
		return nil
	}
	return notify.SaveLedger(root, w.ledgerPath(), l)
}

// watchUnitActions installs the watch unit in userUnitDir, reloads systemd
// and enables it (never starts it).
func watchUnitActions(self, userUnitDir string) []plan.Action {
	unit := fsx.Header(watchPolicy) + `[Unit]
Description=cairn agent notifications (cairn agents watch)

[Service]
ExecStart=` + self + ` agents watch
Restart=on-failure
RestartSec=10s

[Install]
WantedBy=default.target
`
	return []plan.Action{
		{Kind: plan.WriteFile, Path: filepath.Join(userUnitDir, watchUnit), Content: []byte(unit), Mode: 0o644,
			Class: inventory.DropIn, Policy: watchPolicy, Reason: "desktop notifications for agent conversations"},
		{Kind: plan.RunCommand, Cmd: []string{"systemctl", "--user", "daemon-reload"}, Policy: watchPolicy},
		{Kind: plan.EnableUnit, Unit: watchUnit, UserUnit: true, Class: inventory.UnitEnable, Policy: watchPolicy},
	}
}

// loadWatchSvc is the tmux service's environment with the watch unit's own
// inventory, <State>/agents/managed.json.
func loadWatchSvc() (*svcState, error) {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return nil, err
	}
	invPath := filepath.Join(dirs.State, "agents", "managed.json")
	inv, err := inventory.Load(wsRoot, invPath)
	if err != nil {
		return nil, err
	}
	return &svcState{
		dirs: dirs, unitDir: host.UserUnitDir(dirs), invPath: invPath, inv: inv,
		env: plan.Env{
			Root: wsRoot, Runner: hostRunner, UserInv: inv, UserInvPath: invPath,
			UserBackupDir: filepath.Join(dirs.State, "agents", "backup"),
		},
	}, nil
}

func newAgentsWatchInstallCmd() *cobra.Command {
	var yes, force bool
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Install and enable the opt-in user unit " + watchUnit + " (nothing is started)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			self, err := selfPath()
			if err != nil {
				return err
			}
			if err := workspace.CheckServiceInput(self, ""); err != nil {
				return err
			}
			s, err := loadWatchSvc()
			if err != nil {
				return err
			}
			p := plan.Resolve(watchUnitActions(self, s.unitDir), wsRoot, s.inv)
			applied, err := s.applyPlan(cmd, p, "agent notifications user service", yes, force)
			if err != nil {
				return err
			}
			if !applied && len(p.Pending()) > 0 {
				return nil // declined
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "enabled: it starts at your next login, or now with: systemctl --user start %s\n", watchUnit)
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "apply without asking")
	cmd.Flags().BoolVar(&force, "force", false, "overwrite a unit file changed by hand (a backup is kept)")
	return cmd
}

func newAgentsWatchUninstallCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Disable the watch unit and remove the file cairn recorded (a running watcher is not stopped)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := loadWatchSvc()
			if err != nil {
				return err
			}
			p := host.UninstallPlan(nil, s.inv)
			if len(p.Actions) == 0 {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "nothing to uninstall")
				return nil
			}
			applied, err := s.applyPlan(cmd, p, "remove agent notifications user service", yes, false)
			if err != nil || !applied {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "stop a running watcher with: systemctl --user stop %s\n", watchUnit)
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "apply without asking")
	return cmd
}

func newAgentsJumpCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "jump [<id|name>]",
		Short: "Go to a conversation's pane; without an argument, the one waiting for you longest",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			var c conv.Conversation
			if len(args) == 1 {
				if c, err = e.resolve(args[0]); err != nil {
					return err
				}
			} else if c, err = e.longestWaiting(); err != nil {
				return err
			}
			ws, err := loadWorkspace()
			if err != nil {
				return err
			}
			p, key, ok := view.BindingOf(ws, c.ID)
			if !ok {
				return fmt.Errorf("%s is not in a pane; open it with: cairn agents resume %s", ui.SafeLine(convTitle(c)), c.ID)
			}
			return jumpToPane(cmd, p.ID, key)
		},
	}
}

// longestWaiting is the waiting conversation (tool running) whose state is
// oldest.
func (e *agentsEnv) longestWaiting() (conv.Conversation, error) {
	cs, err := e.store.List(conv.Filter{State: conv.StateWaiting})
	if err != nil {
		return conv.Conversation{}, err
	}
	var best conv.Conversation
	found := false
	for _, c := range cs {
		if !e.store.LockLive(c.Tool, "cairn-"+c.ID) {
			continue
		}
		if !found || c.LastActivityAt.Before(best.LastActivityAt) {
			best, found = c, true
		}
	}
	if !found {
		return best, errors.New("no conversation is waiting for you")
	}
	return best, nil
}
