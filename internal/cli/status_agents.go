package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/account"
	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/usage"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// printStatusTmux is status --tmux: the badge for a tmux status line.
// Errors print nothing (a status line must not show them) and exit 0.
func printStatusTmux(out, errOut io.Writer, withUsage bool) {
	dirs, err := stateDirs()
	if err != nil {
		_, _ = fmt.Fprintln(errOut, "cairn status:", err)
		return
	}
	st, err := view.ReadAgentsStatus(agentStore(dirs), true)
	if err != nil {
		_, _ = fmt.Fprintln(errOut, "cairn status:", err)
		return
	}
	b := tmuxBadge(st)
	if withUsage {
		if u := tmuxUsage(dirs); u != "" && b != "" {
			b += " " + u
		} else if u != "" {
			b = u
		}
	}
	if b != "" {
		_, _ = fmt.Fprintln(out, b)
	}
}

// tmuxUsage is the fullest window of any account in the usage cache,
// "claude 71%" (its account after @ unless main), in its tone's colour,
// muted with "~" when the cache is older than 5 minutes; "" without
// figures. The cache only: never the network.
func tmuxUsage(dirs xdg.Dirs) string {
	r, ok := usage.Load(dirs)
	if !ok {
		return ""
	}
	w, a := r.Worst()
	if w < 0 {
		return ""
	}
	name := ui.SafeLine(a.Tool)
	if a.Name != account.Main {
		name += "@" + ui.SafeLine(a.Name)
	}
	col, mark := map[string]string{"ok": "#[fg=#8fc98a]", "warn": tmuxWaiting, "crit": tmuxRisk}[usage.Tone(w)], ""
	if time.Since(r.UpdatedAt) > 5*time.Minute {
		col, mark = tmuxWorking, "~"
	}
	return fmt.Sprintf("%s%s %.0f%%%s%s", col, name, w, mark, tmuxReset)
}

// The owner's palette (spec ux-v2 §2.8) as tmux style codes.
const (
	tmuxWaiting = "#[fg=#f6c177]"
	tmuxWorking = "#[fg=#777d85]"
	tmuxRisk    = "#[fg=#eb6f92]"
	tmuxReset   = "#[fg=default]"
)

// tmuxBadge is "● 2 ◐ 1" (waiting, working) in the palette colours, "!"
// first when a risky profile runs; "" when nobody waits or works.
func tmuxBadge(st view.AgentsStatus) string {
	var parts []string
	if n := st.Counts[conv.StateWaiting]; n > 0 {
		parts = append(parts, fmt.Sprintf("%s● %d%s", tmuxWaiting, n, tmuxReset))
	}
	if n := st.Counts[conv.StateWorking]; n > 0 {
		parts = append(parts, fmt.Sprintf("%s◐ %d%s", tmuxWorking, n, tmuxReset))
	}
	if len(parts) == 0 {
		return ""
	}
	for _, r := range st.Risky {
		if r.State == conv.StateWorking || r.State == conv.StateWaiting {
			parts = append([]string{tmuxRisk + "!" + tmuxReset}, parts...)
			break
		}
	}
	return strings.Join(parts, " ")
}

// printAgentsStatus appends the agent summary to the plain status; nothing
// when there are no conversations.
func printAgentsStatus(w io.Writer, st view.AgentsStatus) {
	if st.Total() == 0 {
		return
	}
	b := st.Badge()
	if b == "" {
		b = "none waiting or working"
	}
	_, _ = fmt.Fprintf(w, "\nagents: %s\n", b)
	for _, c := range st.Waiting {
		name := c.Name
		if name == "" {
			name = c.ID
		}
		_, _ = fmt.Fprintf(w, "  waiting  %s %s %s\n", ui.Pad(ui.SafeLine(name), 24), ui.Pad(ui.SafeLine(c.Project), 12), ui.SafeLine(c.Reason))
	}
	for _, c := range st.Risky {
		name := c.Name
		if name == "" {
			name = c.ID
		}
		_, _ = fmt.Fprintf(w, "  ! %s %s %s, launched with flags that skip permission checks\n",
			ui.Pad(ui.SafeLine(name), 24), ui.Pad(ui.SafeLine(c.Project), 12), c.State)
	}
}

// stateDirs resolves the XDG dirs for commands that use only the state dir
// (hooks, the tmux status line). They may run with a reduced environment
// (a tool's hook, tmux's #()), so a missing XDG_RUNTIME_DIR is not an error.
func stateDirs() (xdg.Dirs, error) {
	return xdg.Resolve(func(k string) string {
		v := os.Getenv(k)
		if k == "XDG_RUNTIME_DIR" && !filepath.IsAbs(v) {
			return "/run/user/" + strconv.Itoa(os.Getuid())
		}
		return v
	})
}
