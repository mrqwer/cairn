package plan

import (
	"fmt"
	"io"
	"text/tabwriter"
)

// Render prints the pending actions, one line per action: state, kind,
// target, reason. Unchanged actions are summarised as a count.
func Render(w io.Writer, p Plan) {
	pending := p.Pending()
	if len(pending) == 0 {
		_, _ = fmt.Fprintln(w, "nothing to do")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for _, a := range pending {
		reason := ""
		if a.Reason != "" {
			reason = "# " + a.Reason
		}
		_, _ = fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", a.State, a.Kind, describe(a), reason)
	}
	_ = tw.Flush()
	if unchanged := len(p.Actions) - len(pending); unchanged > 0 {
		_, _ = fmt.Fprintf(w, "  (%d unchanged)\n", unchanged)
	}
}

func describe(a Action) string {
	if (a.Kind == EnableUnit || a.Kind == DisableUnit) && a.UserUnit {
		return a.Unit + " (user)"
	}
	if a.Kind == EnableUnit || a.Kind == DisableUnit {
		return a.Unit
	}
	return a.target()
}
