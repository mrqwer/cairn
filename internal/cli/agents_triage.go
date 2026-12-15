package cli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/agents/index"
	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/view"
)

// resolveMany resolves refs to distinct conversations, in order.
func (e *agentsEnv) resolveMany(refs []string) ([]conv.Conversation, error) {
	var out []conv.Conversation
	seen := map[string]bool{}
	for _, ref := range refs {
		c, err := e.resolve(ref)
		if err != nil {
			return nil, err
		}
		if !seen[c.ID] {
			seen[c.ID] = true
			out = append(out, c)
		}
	}
	return out, nil
}

// lockAll takes the locks of cs (notRunningOrQueued); when one is in use
// the ones taken are released and its error returned.
func (e *agentsEnv) lockAll(cs []conv.Conversation) (func(), error) {
	var rels []func()
	release := func() {
		for _, r := range rels {
			r()
		}
	}
	for _, c := range cs {
		rel, err := e.notRunningOrQueued(c)
		if err != nil {
			release()
			return nil, err
		}
		rels = append(rels, rel)
	}
	return release, nil
}

// archiveMany archives cs (their locks held) as one history event; one
// archived already keeps its archive time.
func (e *agentsEnv) archiveMany(cmd *cobra.Command, cs []conv.Conversation, summary string) error {
	t := time.Now().UTC()
	return e.unbindMany(cmd, cs, func(cu *conv.Curated) {
		if cu.ArchivedAt == nil {
			cu.ArchivedAt = &t
		}
	}, "agents.archive", summary,
		func() (wsDriver, error) { return newDriver(socketName(cmd)) })
}

func titles(cs []conv.Conversation) string {
	ts := make([]string, len(cs))
	for i, c := range cs {
		ts[i] = convTitle(c)
	}
	return strings.Join(ts, ", ")
}

func newAgentsArchiveCmd() *cobra.Command {
	var revs []string
	cmd := &cobra.Command{
		Use:   "archive <id|name>...",
		Short: "Hide conversations and remove their panes (resumable, undoable)",
		Example: "  cairn agent archive \"fix login\"\n" +
			"  cairn agent archive 01J9 01JA",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			cs, release, err := e.lockResolve(args, revs)
			if err != nil {
				return err
			}
			defer release()
			rel, err := e.lockAll(cs)
			if err != nil {
				return err
			}
			defer rel()
			summary := "archive agent " + titles(cs)
			if len(cs) > 1 {
				summary = fmt.Sprintf("archive %d agents: %s", len(cs), titles(cs))
			}
			if err := e.archiveMany(cmd, cs, summary); err != nil {
				return err
			}
			for _, c := range cs {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "archived %s (cairn agent open %s brings it back; cairn undo reverts)\n", convTitle(c), c.ID)
			}
			return nil
		},
	}
	addExpectRev(cmd, &revs)
	return cmd
}

func newAgentsUnarchiveCmd() *cobra.Command {
	var revs []string
	cmd := &cobra.Command{
		Use:   "unarchive <id|name>...",
		Short: "Show archived conversations again (no pane is opened; undoable)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadAgents()
			if err != nil {
				return err
			}
			cs, release, err := e.lockResolve(args, revs)
			if err != nil {
				return err
			}
			defer release()
			var edits []fileEdit
			var done []conv.Conversation
			out := cmd.OutOrStdout()
			for _, c := range cs {
				if c.ArchivedAt == nil {
					_, _ = fmt.Fprintf(out, "%s is not archived\n", convTitle(c))
					continue
				}
				ed, err := e.curatedEdit(c.ID, func(cu *conv.Curated) { cu.ArchivedAt = nil })
				if err != nil {
					return err
				}
				edits = append(edits, ed)
				done = append(done, c)
			}
			if len(done) == 0 {
				return nil
			}
			if err := commitEdits(e.dirs, "agents.unarchive", "unarchive "+titles(done), edits); err != nil {
				return err
			}
			for _, c := range done {
				_, _ = fmt.Fprintf(out, "unarchived %s\n", convTitle(c))
			}
			return nil
		},
	}
	addExpectRev(cmd, &revs)
	return cmd
}

// Markers agents mark takes: set one, clear one, done (clears open), none
// (clears both).
var markerOps = map[string]struct{ add, del []string }{
	conv.MarkOpen:            {add: []string{conv.MarkOpen}},
	conv.MarkImportant:       {add: []string{conv.MarkImportant}},
	"-" + conv.MarkOpen:      {del: []string{conv.MarkOpen}},
	"-" + conv.MarkImportant: {del: []string{conv.MarkImportant}},
	"done":                   {del: []string{conv.MarkOpen}},
	"none":                   {del: []string{conv.MarkOpen, conv.MarkImportant}},
}

func newAgentsMarkCmd() *cobra.Command {
	var revs []string
	cmd := &cobra.Command{
		Use:   "mark <id|name>... open|important|done|none|-open|-important",
		Short: "Mark conversations open (unfinished) or important (keep); done clears open, none both (undoable)",
		Example: "  cairn agent mark \"fix login\" open\n" +
			"  cairn agent mark 01J9 important\n" +
			"  cairn agent mark 01J9 done",
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			marker := args[len(args)-1]
			op, ok := markerOps[marker]
			if !ok {
				return fmt.Errorf("unknown marker %q: one of open, important, done, none, -open, -important", marker)
			}
			e, err := loadAgents()
			if err != nil {
				return err
			}
			cs, release, err := e.lockResolve(args[:len(args)-1], revs)
			if err != nil {
				return err
			}
			defer release()
			var edits []fileEdit
			var lines []string
			for _, c := range cs {
				var tags []string
				ed, err := e.curatedEdit(c.ID, func(cu *conv.Curated) {
					cu.Tags = slices.DeleteFunc(cu.Tags, func(t string) bool { return slices.Contains(op.del, t) })
					for _, t := range op.add {
						if !slices.Contains(cu.Tags, t) {
							cu.Tags = append(cu.Tags, t)
						}
					}
					tags = cu.Tags
				})
				if err != nil {
					return err
				}
				edits = append(edits, ed)
				g := conv.MarkGlyph(conv.Conversation{Tags: tags})
				if g == "" {
					g = "unmarked"
				}
				lines = append(lines, convTitle(c)+": "+g)
			}
			if err := commitEdits(e.dirs, "agents.mark", fmt.Sprintf("mark %s %s", titles(cs), marker), edits); err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), strings.Join(lines, "\n"))
			return err
		},
	}
	// "-open" after the ids is the marker, not a flag.
	cmd.Flags().SetInterspersed(false)
	addExpectRev(cmd, &revs)
	return cmd
}

// parseAge reads an age: "30d", "12h", "90m".
func parseAge(s string) (time.Duration, error) {
	if d, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(d)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid age %q: a number of days (30d) or a duration (12h)", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid age %q: a number of days (30d) or a duration (12h)", s)
	}
	return d, nil
}

// curated reports a conversation the owner shaped by hand: a name of
// their own (not the default one), a project chosen with agents move, or
// any tag (the marks included). agents clean never proposes it.
func curated(c conv.Conversation) bool {
	return c.Name != "" && !view.IsAutoName(c) || c.ProjectManual || len(c.Tags) > 0
}

// firstLabels names the first three of cs for a history summary.
func firstLabels(cs []conv.Conversation, ts map[string]index.TitleInfo) string {
	var out []string
	for i, c := range cs {
		if i == 3 {
			out = append(out, fmt.Sprintf("+%d more", len(cs)-3))
			break
		}
		out = append(out, strconv.Quote(view.ConvLabel(c, ts[c.ID].Title)))
	}
	return strings.Join(out, ", ")
}

func newAgentsCleanCmd() *cobra.Command {
	var project, older string
	var empty, yes bool
	cmd := &cobra.Command{
		Use:   "clean [--project p|none] [--older 30d] [--empty] [--yes]",
		Short: "Archive (never delete) empty conversations, or with --older old ones, that you did not curate",
		Example: "  cairn agent clean\n" +
			"  cairn agent clean --older 30d --project api\n" +
			"  cairn agent clean --yes",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if older == "" {
				empty = true // the default: empty ones only; age needs --older
			}
			var cutoff time.Time
			if older != "" {
				d, err := parseAge(older)
				if err != nil {
					return err
				}
				if d <= 0 {
					return fmt.Errorf("--older %s would take every conversation: give an age above zero", older)
				}
				cutoff = time.Now().Add(-d)
			}
			if project != "" && project != "none" {
				ws, err := loadWorkspace()
				if err != nil {
					return err
				}
				if _, ok := ws.Project(project); !ok {
					return fmt.Errorf("no project %q (or none for conversations without one)", project)
				}
			}
			e, err := loadAgents()
			if err != nil {
				return err
			}
			all, err := e.store.List(conv.Filter{})
			if err != nil {
				return err
			}
			ts := view.ConvTitles(envFor(e.dirs), all)
			at := func(c conv.Conversation) time.Time {
				if ti, ok := ts[c.ID]; ok && !ti.LastActive.IsZero() {
					return ti.LastActive
				}
				return c.LastActivityAt
			}
			type cand struct {
				c   conv.Conversation
				why string
			}
			var cands []cand
			for _, c := range all {
				switch {
				case project == "none" && c.Project != "",
					project != "" && project != "none" && c.Project != project,
					curated(c), liveState(c.State):
					continue
				}
				why := ""
				switch {
				case empty && ts[c.ID].NoPrompt:
					why = "empty"
				case !cutoff.IsZero() && !at(c).IsZero() && at(c).Before(cutoff):
					why = "old"
				default:
					continue
				}
				cands = append(cands, cand{c, why})
			}
			// A conversation whose tool runs holds its lock: it stays.
			var rels []func()
			defer func() {
				for _, r := range rels {
					r()
				}
			}()
			var cs []conv.Conversation
			var shown []cand
			for _, cd := range cands {
				rel, err := e.notRunning(cd.c)
				if err != nil {
					continue
				}
				rels = append(rels, rel)
				cs = append(cs, cd.c)
				shown = append(shown, cd)
			}
			out := cmd.OutOrStdout()
			if len(cs) == 0 {
				_, _ = fmt.Fprintln(out, "nothing to clean")
				return nil
			}
			now := time.Now()
			_, _ = fmt.Fprintf(out, "archive %s (nothing is deleted; cairn undo brings them back):\n", ui.Plural(len(cs), "conversation", "conversations"))
			for _, cd := range shown {
				_, _ = fmt.Fprintf(out, "  %s %s %s %s\n", ui.Pad(ui.Truncate(view.ConvLabel(cd.c, ts[cd.c.ID].Title), 48), 48),
					ui.Pad(ui.SafeLine(orDash(cd.c.Project)), 14), ui.Pad(view.Age(now.Sub(at(cd.c))), 8), cd.why)
			}
			if !yes {
				if !interactive(cmd.InOrStdin()) {
					_, _ = fmt.Fprintln(out, "nothing archived: re-run with --yes to archive them")
					return nil
				}
				ok, err := ask(ctxOf(cmd), cmd.InOrStdin(), out, "Archive them?")
				if err != nil {
					return err
				}
				if !ok {
					_, _ = fmt.Fprintln(out, "nothing archived")
					return nil
				}
			}
			if err := e.archiveMany(cmd, cs, fmt.Sprintf("clean: archive %d agents: %s", len(cs), firstLabels(cs, ts))); err != nil {
				return err
			}
			_, err = fmt.Fprintf(out, "archived %s; cairn undo brings them back\n", ui.Plural(len(cs), "conversation", "conversations"))
			return err
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&project, "project", "", "only this project (none: those without one)")
	fl.StringVar(&older, "older", "", "last active before this age (30d, 12h)")
	fl.BoolVar(&empty, "empty", false, "without a user prompt")
	fl.BoolVar(&yes, "yes", false, "archive without asking")
	return cmd
}
