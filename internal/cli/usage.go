package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v4/internal/agents/account"
	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/agents/usage"
	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/ui/term"
)

var (
	// usageFetcher asks the tools (tests point it at fake endpoints).
	usageFetcher = usage.Fetcher{}
	// usageSpawn starts a refresh in the background, detached: a reader
	// never waits for the network.
	usageSpawn = spawnUsageRefresh
)

// usageRefreshWait bounds how long --refresh waits for a refresh that
// another process runs.
const usageRefreshWait = 20 * time.Second

// usageTargets are the accounts of every tool whose adapter names a
// limits source: main, then the registered ones.
func (e *agentsEnv) usageTargets() ([]usage.Target, error) {
	r, _, _, err := e.registry()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(e.adapters))
	for n, a := range e.adapters {
		if a.Limits != "" {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	var out []usage.Target
	for _, n := range names {
		a := e.adapters[n]
		accts := []string{account.Main}
		if a.HasAccounts() {
			accts = append(accts, r[n]...)
		}
		for _, name := range accts {
			t := usage.Target{Tool: n, Name: name, Source: a.Limits, Home: e.dirs.Home, Binary: a.Binary}
			if a.HasAccounts() {
				t.Dir, t.LoggedIn, t.Env, t.EnvVar = account.Path(a, e.dirs, name), a.Account.LoggedIn, account.Env(a, e.dirs, name), a.Account.Env
			}
			out = append(out, t)
		}
	}
	return out, nil
}

// usageLive counts, per tool/account, the conversations running (their
// lock is held) and waiting, and lists their ids (running first). Cheap:
// the records and lock files only.
func (e *agentsEnv) usageLive() (map[string]usage.Local, map[string][]string) {
	counts, ids := map[string]usage.Local{}, map[string][]string{}
	cs, err := e.store.List(conv.Filter{})
	if err != nil {
		return counts, ids
	}
	var waiting []string
	for _, c := range cs {
		k := c.Tool + "/" + accountOf(c)
		l := counts[k]
		switch {
		case e.store.LockLive(c.Tool, "cairn-"+c.ID) || (c.NativeID != "" && e.store.LockLive(c.Tool, c.NativeID)):
			l.Running++
			ids[k] = append(ids[k], c.ID)
		case c.State == conv.StateWaiting:
			l.Waiting++
			waiting = append(waiting, k, c.ID)
		}
		counts[k] = l
	}
	for i := 0; i < len(waiting); i += 2 {
		ids[waiting[i]] = append(ids[waiting[i]], waiting[i+1])
	}
	return counts, ids
}

// usageTranscripts are the transcripts of the conversations active in the
// last 7 days, each with the account its record names.
func (e *agentsEnv) usageTranscripts(now time.Time) []usage.Transcript {
	cs, err := e.store.List(conv.Filter{Archived: true, Since: now.Add(-7 * 24 * time.Hour)})
	if err != nil {
		return nil
	}
	var out []usage.Transcript
	for _, c := range cs {
		a, ok := e.adapters[c.Tool]
		if !ok {
			continue
		}
		if p := e.transcriptPath(c, a); p != "" {
			out = append(out, usage.Transcript{Key: c.Tool + "/" + accountOf(c), Path: p, Parser: a.History.Parser})
		}
	}
	return out
}

// transcriptPath is c's transcript: its transcript_ref, else the one
// file a's history.locator finds for its native id ("" when none).
func (e *agentsEnv) transcriptPath(c conv.Conversation, a adapter.Adapter) string {
	if c.TranscriptRef != "" {
		return c.TranscriptRef
	}
	return e.transcriptOfID(a, c.NativeID)
}

// transcriptOfID is the transcript of the tool's conversation id by
// the adapter's locator ("" when not exactly one file matches).
func (e *agentsEnv) transcriptOfID(a adapter.Adapter, id string) string {
	if a.History.Locator == "" || id == "" || strings.ContainsAny(id, `*?[\/`) {
		return ""
	}
	loc := a.History.Locator
	if strings.HasPrefix(loc, "~/") {
		loc = filepath.Join(e.dirs.Home, loc[2:])
	}
	if ms, _ := filepath.Glob(wsRoot.Path(strings.ReplaceAll(loc, "{native_id}", id))); len(ms) == 1 {
		return ms[0]
	}
	return ""
}

// usageTokens counts transcript tokens incrementally across refreshes of
// one process (the web server's refresher reads only what was appended).
var usageTokens = usage.NewTokenCounter()

// refreshUsage asks every account and writes the cache (waiting up to
// wait for a refresh another process runs; unless force, a cache that
// refresh just wrote is kept).
func refreshUsage(ctx context.Context, wait time.Duration, force bool) (usage.Report, error) {
	e, err := loadAgents()
	if err != nil {
		return usage.Report{}, err
	}
	ts, err := e.usageTargets()
	if err != nil {
		return usage.Report{}, err
	}
	local := func() map[string]usage.Local {
		l, _ := e.usageLive()
		now := time.Now()
		for k, n := range usageTokens.Count(e.usageTranscripts(now), now) {
			x := l[k]
			x.Tokens = n
			l[k] = x
		}
		return l
	}
	return usage.Refresh(ctx, e.dirs, usageFetcher, ts, local, wait, force)
}

// spawnUsageRefresh runs cairn account usage --background detached (a
// refresh that skips when another runs or just ran), its output dropped.
func spawnUsageRefresh() {
	self, err := selfPath()
	if err != nil {
		return
	}
	c := exec.Command(self, "account", "usage", "--background") //nolint:gosec // this binary
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if c.Start() == nil {
		go func() { _ = c.Wait() }()
	}
}

// usageView is the cache with the live counts over it, and whether it is
// too old (a refresh is then started).
func usageView(e *agentsEnv) (usage.Report, map[string][]string, bool) {
	r, ok := usage.Load(e.dirs)
	live, ids := e.usageLive()
	for i := range r.Accounts {
		a := &r.Accounts[i]
		l := live[a.Tool+"/"+a.Name]
		a.Running, a.Waiting = l.Running, l.Waiting
	}
	return r, ids, !ok || time.Since(r.UpdatedAt) > usage.MaxAge
}

func newAccountsUsageCmd() *cobra.Command {
	var asJSON, refresh, popup, background bool
	cmd := &cobra.Command{
		Use:   "usage [--json] [--refresh] [--popup]",
		Short: "Plan limits of every account (5-hour, weekly, per model), its conversations and tokens; from a cache refreshed in the background",
		Example: "  cairn account usage\n" +
			"  cairn account usage --refresh   # ask every tool now\n" +
			"  cairn account usage --popup     # for a tmux popup: r refreshes, q closes",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if background {
				if _, err := refreshUsage(ctxOf(cmd), 0, false); err != nil && !errors.Is(err, usage.ErrBusy) {
					return err
				}
				return nil
			}
			if refresh {
				if _, err := refreshUsage(ctxOf(cmd), usageRefreshWait, true); err != nil && !errors.Is(err, usage.ErrBusy) {
					return err
				}
			}
			e, err := loadAgents()
			if err != nil {
				return err
			}
			if popup {
				return usagePopup(cmd, e)
			}
			r, ids, old := usageView(e)
			if old && !refresh {
				usageSpawn()
			}
			out := cmd.OutOrStdout()
			if asJSON {
				if r.Accounts == nil {
					r.Accounts = []usage.Account{}
				}
				return writeJSON(out, r)
			}
			st, _ := styleFor(out)
			_, err = io.WriteString(out, renderUsage(r, ids, st.Color, old && !refresh, time.Now()))
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output (the cache, with the live conversation counts)")
	cmd.Flags().BoolVar(&refresh, "refresh", false, "ask every tool now and wait for the answers (5 s claude, 8 s codex, 1 s agy)")
	cmd.Flags().BoolVar(&background, "background", false, "refresh quietly unless another refresh runs or just ran (what a reader starts)")
	_ = cmd.Flags().MarkHidden("background")
	cmd.Flags().BoolVar(&popup, "popup", false, "full screen until a key: r refreshes, q or Esc closes (for tmux display-popup)")
	return cmd
}

// The owner's palette (spec ux-v2 §2.8) as 24-bit terminal colours.
const (
	cAccent = "127;167;189"
	cOK     = "143;201;138"
	cWarn   = "246;193;119"
	cCrit   = "235;111;146"
	cMuted  = "119;125;133"
)

type painter bool

func (p painter) c(rgb, s string) string {
	if !p || s == "" {
		return s
	}
	return "\x1b[38;2;" + rgb + "m" + s + "\x1b[0m"
}

func (p painter) bold(s string) string {
	if !p || s == "" {
		return s
	}
	return "\x1b[1m" + s + "\x1b[0m"
}

func toneRGB(pct float64) string {
	return map[string]string{"ok": cOK, "warn": cWarn, "crit": cCrit}[usage.Tone(pct)]
}

// usageWidth is the widest line renderUsage makes.
const usageWidth = 78

// renderUsage draws the report: per tool, per account its address and
// plan, a bar per window with the percent and the reset, its
// conversations and tokens; then a switch hint for an account at its
// limit.
func renderUsage(r usage.Report, ids map[string][]string, color, refreshing bool, now time.Time) string {
	p := painter(color)
	var b strings.Builder
	head := "AI usage"
	switch {
	case r.UpdatedAt.IsZero():
		head += " · no figures yet"
	default:
		head += " · updated " + ago(now.Sub(r.UpdatedAt))
	}
	if refreshing {
		head += " · refreshing…"
	}
	b.WriteString(p.bold(head) + "\n")
	if len(r.Accounts) == 0 {
		b.WriteString(p.c(cMuted, "\n  nothing cached yet: cairn account usage --refresh") + "\n")
		return b.String()
	}
	var tools []string
	by := map[string][]usage.Account{}
	for _, a := range r.Accounts {
		if by[a.Tool] == nil {
			tools = append(tools, a.Tool)
		}
		by[a.Tool] = append(by[a.Tool], a)
	}
	for _, t := range tools {
		as := by[t]
		b.WriteString("\n" + p.bold(p.c(cAccent, ui.SafeLine(t))) + "\n")
		nw, lw := 4, 2
		for _, a := range as {
			nw = max(nw, ui.Width(a.Name))
			for _, w := range a.Windows {
				lw = max(lw, ui.Width(ui.SafeLine(w.Label)))
			}
		}
		lw = min(lw, 16)
		for _, a := range as {
			b.WriteString(accountLines(p, a, nw, lw, now))
		}
		for _, h := range switchHints(as, ids, now) {
			b.WriteString("  " + p.c(cCrit, "▲") + " " + h + "\n")
		}
	}
	return b.String()
}

// accountLines are one account's lines.
func accountLines(p painter, a usage.Account, nw, lw int, now time.Time) string {
	var b strings.Builder
	var who []string
	if a.Email != "" {
		who = append(who, ui.SafeLine(a.Email))
	}
	if a.Plan != "" {
		who = append(who, ui.SafeLine(a.Plan))
	}
	var act []string
	if a.Running > 0 {
		act = append(act, fmt.Sprintf("%d running", a.Running))
	}
	if a.Waiting > 0 {
		act = append(act, fmt.Sprintf("%d waiting", a.Waiting))
	}
	right := strings.Join(act, " · ")
	left := "  " + ui.Pad(ui.SafeLine(a.Name), nw) + "  "
	room := usageWidth - ui.Width(left) - ui.Width(right) - 2
	whoText := ui.Truncate(strings.Join(who, " · "), max(room, 0))
	gap := usageWidth - ui.Width(left) - ui.Width(whoText) - ui.Width(right)
	line := "  " + p.bold(ui.Pad(ui.SafeLine(a.Name), nw)) + "  " + p.c(cMuted, whoText)
	if right != "" {
		line += strings.Repeat(" ", max(gap, 2)) + p.c(cAccent, right)
	}
	b.WriteString(strings.TrimRight(line, " ") + "\n")
	for _, w := range a.Windows {
		pct := fmt.Sprintf("%3.0f%%", w.Percent)
		reset := resetsIn(w.ResetsAt, now)
		if a.Stale {
			reset = strings.TrimSpace(reset + " (as of " + ago(now.Sub(a.FetchedAt)) + ")")
		}
		tone := toneRGB(w.Percent)
		if a.Stale {
			tone = cMuted
		}
		// The bar gives way to a long label or reset: the line stays in
		// usageWidth.
		bw := min(20, max(6, usageWidth-4-lw-1-1-4-2-ui.Width(reset)))
		b.WriteString("    " + ui.Pad(ui.Truncate(ui.SafeLine(w.Label), lw), lw) + " " + p.c(tone, bar(w.Percent, bw)) + " " + p.c(tone, pct) + "  " + p.c(cMuted, reset) + "\n")
	}
	if a.State != usage.StateOK {
		note := a.Note
		if note == "" {
			note = a.State
		}
		col := cWarn
		if a.State == usage.StateNotRunning || a.State == usage.StateIdle {
			col = cMuted
		}
		b.WriteString("    " + p.c(col, ui.Truncate(ui.SafeLine(note), usageWidth-4)) + "\n")
	}
	if a.Tokens7d > 0 {
		b.WriteString("    " + p.c(cMuted, "tokens "+shortN(a.TokensToday)+" today · "+shortN(a.Tokens7d)+" in 7 days") + "\n")
	}
	return b.String()
}

// switchHints: for an account at its limit (crit) with an account of the
// same tool below warn, the command that moves work there.
func switchHints(as []usage.Account, ids map[string][]string, now time.Time) []string {
	var out []string
	for _, hot := range as {
		w := hot.Worst()
		if w < usage.Crit {
			continue
		}
		// A candidate: below warn now, or by its last known figures
		// (idle or a failed fetch); fresh figures win.
		var best *usage.Account
		for i := range as {
			c := &as[i]
			if c.Name == hot.Name || len(c.Windows) == 0 || c.Worst() >= usage.Warn ||
				(c.State != usage.StateOK && !c.Stale) {
				continue
			}
			if best == nil || (best.Stale && !c.Stale) || (best.Stale == c.Stale && c.Worst() < best.Worst()) {
				best = c
			}
		}
		head := fmt.Sprintf("%s %.0f%%", ui.SafeLine(hot.Name), w)
		known := ""
		if best != nil && best.Stale {
			known = fmt.Sprintf(" (%s last known %.0f%%, %s)", ui.SafeLine(best.Name), best.Worst(), ago(now.Sub(best.FetchedAt)))
		}
		switch convs := ids[hot.Tool+"/"+hot.Name]; {
		case best == nil:
			out = append(out, head+" — no other "+ui.SafeLine(hot.Tool)+" account below 70%")
		case len(convs) > 0:
			more := ""
			if len(convs) > 1 {
				more = fmt.Sprintf(" (+%d more)", len(convs)-1)
			}
			out = append(out, head+" — switch: cairn agent switch "+convs[0]+" --account "+best.Name+more+known)
		default:
			out = append(out, head+" — use "+best.Name+": cairn account default "+hot.Tool+" "+best.Name+known)
		}
	}
	return out
}

// bar is a bar of width cells, filled to pct.
func bar(pct float64, width int) string {
	n := int(pct/100*float64(width) + 0.5)
	n = min(max(n, 0), width)
	return strings.Repeat("█", n) + strings.Repeat("░", width-n)
}

// resetsIn is "resets in 2h 14m" ("" when unknown).
func resetsIn(at, now time.Time) string {
	if at.IsZero() {
		return ""
	}
	d := at.Sub(now)
	if d <= 0 {
		return "reset"
	}
	days, hours, mins := int(d.Hours())/24, int(d.Hours())%24, int(d.Minutes())%60
	switch {
	case days > 0:
		return fmt.Sprintf("resets in %dd %dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("resets in %dh %dm", hours, mins)
	}
	return fmt.Sprintf("resets in %dm", max(mins, 1))
}

// ago is "just now", "40 s ago", "2 min ago", "3 h ago", "2 d ago".
func ago(d time.Duration) string {
	switch {
	case d < 10*time.Second:
		return "just now"
	case d < time.Minute:
		return fmt.Sprintf("%d s ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d d ago", int(d.Hours())/24)
}

// shortN is 1.2M, 340k, 12.
func shortN(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.0fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

// usagePopup draws the report full screen and waits for a key: r
// refreshes (in the background; the screen follows the cache), q, Esc
// or Ctrl-C closes. A cache older than a minute is refreshed at once.
func usagePopup(cmd *cobra.Command, e *agentsEnv) error {
	in, out := cmd.InOrStdin(), cmd.OutOrStdout()
	color := os.Getenv("NO_COLOR") == ""
	if f, ok := in.(*os.File); ok && isTerminal(f) {
		fd := int(f.Fd())
		if saved, err := unix.IoctlGetTermios(fd, term.IoctlGetTermios); err == nil {
			raw := *saved
			raw.Lflag &^= unix.ECHO | unix.ICANON | unix.ISIG | unix.IEXTEN
			raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 1, 0
			if unix.IoctlSetTermios(fd, term.IoctlSetTermios, &raw) == nil {
				defer func() { _ = unix.IoctlSetTermios(fd, term.IoctlSetTermios, saved) }()
			}
		}
		_, _ = io.WriteString(out, "\x1b[?25l")
		defer func() { _, _ = io.WriteString(out, "\x1b[?25h") }()
	}
	keys := make(chan byte, 16)
	go func() {
		buf := make([]byte, 16)
		for {
			n, err := in.Read(buf)
			if n == 1 || (n > 0 && buf[0] != 0x1b) {
				for _, k := range buf[:n] {
					keys <- k
				}
			}
			if err != nil {
				close(keys)
				return
			}
		}
	}()
	// Closing ends a refresh too: its codex child is killed on the way.
	ctx, cancel := context.WithCancel(ctxOf(cmd))
	done := make(chan struct{}, 1)
	refreshing := false
	defer func() {
		cancel()
		if refreshing {
			select {
			case <-done:
			case <-time.After(2 * time.Second):
			}
		}
	}()
	refresh := func(force bool) {
		if refreshing {
			return
		}
		refreshing = true
		go func() {
			wait := time.Duration(0)
			if force {
				wait = usageRefreshWait
			}
			_, _ = refreshUsage(ctx, wait, force)
			done <- struct{}{}
		}()
	}
	draw := func() {
		r, ids, old := usageView(e)
		if old && !refreshing {
			refresh(false)
		}
		s := renderUsage(r, ids, color, refreshing, time.Now()) + "\n" + painter(color).c(cMuted, "r refresh · q close")
		_, _ = io.WriteString(out, "\x1b[H\x1b[2J"+strings.ReplaceAll(s, "\n", "\r\n"))
	}
	draw()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-done:
			refreshing = false
			draw()
		case <-tick.C:
			draw()
		case k, ok := <-keys:
			switch {
			case !ok, k == 'q', k == 'Q', k == 0x1b, k == 0x03:
				return nil
			case k == 'r' || k == 'R':
				refresh(true)
				draw()
			}
		}
	}
}
