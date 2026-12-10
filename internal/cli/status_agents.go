package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/xdg"
)

// printStatusTmux is status --tmux: the badge for a tmux status line.
// Errors print nothing (a status line must not show them) and exit 0.
func printStatusTmux(out, errOut io.Writer) {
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
	if b := st.Badge(); b != "" {
		for _, r := range st.Risky {
			if r.State == conv.StateWorking || r.State == conv.StateWaiting {
				b = "! " + b
				break
			}
		}
		_, _ = fmt.Fprintln(out, b)
	}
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
