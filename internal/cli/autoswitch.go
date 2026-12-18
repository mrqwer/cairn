package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/agents/account"
	"github.com/mrqwer/cairn/v3/internal/agents/approval"
	"github.com/mrqwer/cairn/v3/internal/agents/notify"
	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Auto-switch on limit (spec v3 §8.6, opt-in agents.auto_switch): the
// event hook of a conversation that turns waiting or idle starts
// `cairn agent switch <id> --account auto --on-limit` detached; that run
// reads the pane and switches only when the tool's limit message shows,
// at most once per conversation per autoSwitchWindow, and notifies.
const (
	autoSwitchWindow = 5 * time.Hour
	// limitTail is how many of the pane's last non-empty lines are
	// searched for the limit message (older lines are history).
	limitTail = 15
)

var (
	// limitSettle is how long the on-limit run waits before it reads the
	// pane: the hook can fire before the tool has drawn the message.
	limitSettle = time.Second
	// autoSwitchSpawn starts the on-limit run detached (a seam for tests).
	autoSwitchSpawn = spawnAutoSwitch
	// autoSwitchNow is the clock of the once-per-window ledger.
	autoSwitchNow = time.Now
)

// maybeAutoSwitch is the event hook's part: with agents.auto_switch on and
// no switch of conversation id in the last window, the on-limit run is
// started. Cheap and silent: the hook must never stall its tool.
func maybeAutoSwitch(dirs xdg.Dirs, id string) {
	cfg, _, err := config.Load(wsRoot, dirs, os.Getenv)
	if err != nil || !cfg.Agents.AutoSwitch {
		return
	}
	if l, err := readAutoSwitched(dirs); err == nil {
		if at, ok := l[id]; ok && autoSwitchNow().Sub(at) < autoSwitchWindow {
			return
		}
	}
	autoSwitchSpawn(id)
}

// spawnAutoSwitch runs the on-limit switch in its own session (the tool
// may be stopped by it; the run must outlive the hook), output dropped.
func spawnAutoSwitch(id string) {
	self, err := selfPath()
	if err != nil {
		return
	}
	c := exec.Command(self, "agent", "switch", id, "--account", account.Auto, "--on-limit") //nolint:gosec // this binary, a conversation id
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "CAIRN_CONVERSATION=") {
			c.Env = append(c.Env, kv)
		}
	}
	if c.Start() == nil {
		_ = c.Process.Release()
	}
}

// limitShown reports whether the limit message rx matches one of the last
// limitTail non-empty lines of a pane capture.
func limitShown(rx *regexp.Regexp, capture string) bool {
	lines := strings.Split(approval.Normalize(capture), "\n")
	n := 0
	for i := len(lines) - 1; i >= 0 && n < limitTail; i-- {
		if lines[i] == "" {
			continue
		}
		n++
		if rx.MatchString(lines[i]) {
			return true
		}
	}
	return false
}

// switchOnLimit is agent switch <id> --account auto --on-limit: when
// auto_switch is on and the conversation's pane shows its tool's limit
// message, it claims the conversation's switch of this window, runs
// agent switch <id> --account auto --refresh and notifies the outcome.
// Every reason not to switch is a quiet success.
func switchOnLimit(cmd *cobra.Command, e *agentsEnv, ref string) error {
	out := cmd.OutOrStdout()
	cfg, _, err := loadConfig()
	if err != nil {
		return err
	}
	if !cfg.Agents.AutoSwitch {
		_, _ = fmt.Fprintln(out, "agents.auto_switch is off; nothing done")
		return nil
	}
	c, err := e.resolve(ref)
	if err != nil {
		return err
	}
	a, ok := e.adapter(c.Tool)
	if !ok || !a.HasAccounts() || a.Account.LimitMessage == "" {
		_, _ = fmt.Fprintf(out, "%s declares no limit message; nothing done\n", ui.SafeLine(c.Tool))
		return nil
	}
	rx, err := regexp.Compile(a.Account.LimitMessage)
	if err != nil {
		return err
	}
	ctx := ctxOf(cmd)
	select {
	case <-ctx.Done():
		return nil
	case <-time.After(limitSettle):
	}
	pane, err := livePane(cmd, c.ID)
	if err != nil {
		_, _ = fmt.Fprintf(out, "%s has no live pane; nothing done\n", convTitle(c))
		return nil
	}
	text, err := pane.Capture(ctx)
	if err != nil || !limitShown(rx, text) {
		_, _ = fmt.Fprintf(out, "%s shows no limit message; nothing done\n", convTitle(c))
		return nil
	}
	first, err := claimAutoSwitch(e.dirs, c.ID, autoSwitchNow())
	if err != nil {
		return err
	}
	if !first {
		_, _ = fmt.Fprintf(out, "%s was switched in the last %d h; nothing done\n", convTitle(c), int(autoSwitchWindow.Hours()))
		return nil
	}
	sub := newAgentsSwitchCmd()
	sub.SetArgs([]string{c.ID, "--account", account.Auto, "--refresh"})
	sub.SetOut(out)
	sub.SetErr(cmd.ErrOrStderr())
	sub.SilenceUsage, sub.SilenceErrors = true, true
	runErr := sub.ExecuteContext(ctx)
	n := notify.Notice{ID: c.ID, Name: c.Name, Project: c.Project, Reason: c.Tool + "@" + accountOf(c) + " hit its limit", URL: notify.OpenURL(cfg.UI.Web.Origin, c.ID)}
	after, ok, _ := e.store.Get(c.ID)
	switch {
	case runErr != nil:
		n.State, n.Reason = "hit its limit; the switch failed", n.Reason+": "+runErr.Error()
	case ok && after.Account != c.Account:
		n.State = "moved to account " + accountOf(after)
	default:
		n.State = "hit its limit; no account has more headroom"
	}
	sendNotice(ctx, e.dirs, cfg, n, out)
	return runErr
}

// noticeAllowed counts one notification at now in the watcher's ledger
// against its per-minute cap limit: false when the cap is reached. A
// ledger that cannot be read or written does not hold it back.
func noticeAllowed(dirs xdg.Dirs, limit int, now time.Time) bool {
	p := filepath.Join(dirs.State, "agents", "notify.json")
	l, err := notify.LoadLedger(wsRoot, p)
	if err != nil {
		return true
	}
	if !l.Take(limit, now) {
		return false
	}
	_ = notify.SaveLedger(wsRoot, p, l)
	return true
}

// sendNotice shows n as the watcher does: a desktop notification when
// agents.notify.enabled, a push to notify.url when set; within the
// watcher's per-minute cap (agents.notify.max_per_minute).
func sendNotice(ctx context.Context, dirs xdg.Dirs, cfg *config.Config, n notify.Notice, out interface{ Write([]byte) (int, error) }) {
	if !cfg.Agents.Notify.Enabled && cfg.Notify.URL == "" {
		return
	}
	if !noticeAllowed(dirs, cfg.Agents.Notify.MaxPerMinute, autoSwitchNow()) {
		_, _ = fmt.Fprintf(out, "notification held back: more than %d a minute (agents.notify.max_per_minute)\n", cfg.Agents.Notify.MaxPerMinute)
		return
	}
	if cfg.Agents.Notify.Enabled {
		if nf, err := notify.FindNotifier(notifyOS, notifyLookPath); err == nil {
			if err := notify.Send(ctx, notifyRunner, nf, n); err != nil {
				_, _ = fmt.Fprintln(out, "notify:", ui.SafeLine(err.Error()))
			}
		}
	}
	if cfg.Notify.URL != "" {
		for _, err := range notify.PushAll(ctx, pushClient, cfg.Notify.URL, []notify.Notice{n}) {
			_, _ = fmt.Fprintln(out, "notify:", ui.SafeLine(err.Error()))
		}
	}
}

// autoSwitchPath is the ledger of auto-switches: conversation id → when.
func autoSwitchPath(dirs xdg.Dirs) string {
	return filepath.Join(dirs.State, "agents", "autoswitch.json")
}

func readAutoSwitched(dirs xdg.Dirs) (map[string]time.Time, error) {
	l := map[string]time.Time{}
	b, err := wsRoot.ReadFile(autoSwitchPath(dirs))
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return map[string]time.Time{}, nil // a damaged ledger starts over
	}
	return l, nil
}

// claimAutoSwitch records a switch of id at now unless one is recorded
// within autoSwitchWindow (false then); entries older than the window are
// dropped. Two runs at once: the file lock lets one claim.
func claimAutoSwitch(dirs xdg.Dirs, id string, now time.Time) (bool, error) {
	dir := filepath.Dir(autoSwitchPath(dirs))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "autoswitch.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		return false, err
	}
	defer func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN) }()
	l, err := readAutoSwitched(dirs)
	if err != nil {
		return false, err
	}
	if at, ok := l[id]; ok && now.Sub(at) < autoSwitchWindow {
		return false, nil
	}
	for k, at := range l {
		if now.Sub(at) >= autoSwitchWindow {
			delete(l, k)
		}
	}
	l[id] = now.UTC()
	b, _ := json.Marshal(l) // a map of times cannot fail
	return true, wsRoot.WriteAtomic(autoSwitchPath(dirs), b, 0o600)
}
