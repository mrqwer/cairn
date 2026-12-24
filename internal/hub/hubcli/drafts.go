package hubcli

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/hub/drafts"
)

// The owner's side of the drafts agents leave (handoff_draft, replies in review/manual mode):
// nothing an agent drafts reaches the hub until the owner sends it here or in the web inbox.

func (e Env) drafts() (*drafts.Store, error) {
	state, err := e.StateDir()
	if err != nil {
		return nil, err
	}
	return drafts.ForState(state), nil
}

func newDraftsCmd(env Env) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "drafts",
		Short: "List the handoffs and replies your agents drafted; send-draft or drop-draft each",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := env.drafts()
			if err != nil {
				return err
			}
			ds, err := s.List()
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(cmd, ds)
			}
			out := cmd.OutOrStdout()
			if len(ds) == 0 {
				_, err := fmt.Fprintln(out, "no drafts")
				return err
			}
			now := time.Now()
			for _, d := range ds {
				_, _ = fmt.Fprintf(out, "%s  %s  %s ago\n", d.ID, draftLine(d), ago(int64(now.Sub(d.Created)/time.Second)))
				if d.Note != "" {
					_, _ = fmt.Fprintf(out, "    note: %s\n", sl(d.Note))
				}
			}
			_, err = fmt.Fprintf(out, "%s handoff send-draft ID sends one; drop-draft ID deletes it\n", env.prog())
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON (with the full spec or reply)")
	cmd.AddCommand(newShowDraftCmd(env))
	return cmd
}

func newShowDraftCmd(env Env) *cobra.Command {
	return &cobra.Command{
		Use:   "show ID",
		Short: "Print every field a draft will send: read it before send-draft",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := env.drafts()
			if err != nil {
				return err
			}
			d, err := s.Get(args[0])
			if errors.Is(err, drafts.ErrNotFound) {
				return fmt.Errorf("no draft %s (%s handoff drafts lists them)", sl(args[0]), env.prog())
			}
			if err != nil {
				return err
			}
			printDraft(cmd.OutOrStdout(), d)
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "\n%s handoff send-draft %s sends exactly this; drop-draft %s deletes it\n", env.prog(), d.ID, d.ID)
			return err
		},
	}
}

// printDraft prints every field the hub will receive (empty ones as "-"), so nothing an agent
// put in the file goes out unseen.
func printDraft(w io.Writer, d drafts.Draft) {
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }
	f := func(name, v string) {
		if v == "" {
			v = "-"
		}
		p("%-16s %s\n", name+":", sl(v))
	}
	block := func(name, v string) {
		if v == "" {
			p("--- %s: none ---\n", name)
			return
		}
		p("--- %s ---\n%s\n", name, strings.TrimRight(safe(v, false), "\n"))
	}
	p("draft %s by %s's agent, %s", d.ID, sl(d.Author), d.Created.Local().Format("2006-01-02 15:04"))
	if d.Sending {
		p("  (being sent)")
	}
	p("\n")
	if d.Note != "" {
		f("agent note", d.Note)
	}
	if n := d.New; n != nil {
		p("new handoff\n")
		f("to", n.To)
		f("kind", string(n.Kind))
		f("title", n.Title)
		f("mode", string(n.Mode))
		f("direct", strconv.FormatBool(n.Direct))
		f("verify_by", n.VerifyBy)
		f("parent", n.Parent)
		f("ref", n.Ref)
		due := ""
		if n.Due != nil {
			due = n.Due.Local().Format("2006-01-02 15:04")
		}
		f("due", due)
		turns := ""
		if n.MaxAgentTurns > 0 {
			turns = strconv.Itoa(n.MaxAgentTurns)
		}
		f("max_agent_turns", turns)
		block("spec", n.Spec)
		block("contract", n.Contract)
		return
	}
	m := d.Msg
	p("message to handoff #%s\n", sl(d.HandoffID))
	f("op", m.Op)
	pt := ""
	if m.Point > 0 {
		pt = strconv.Itoa(m.Point)
	}
	f("point", pt)
	f("class", m.Class)
	f("point kind", m.PKind)
	for i, o := range m.Options {
		f(fmt.Sprintf("option %d", i+1), o)
	}
	for _, e := range m.Evidence {
		f("evidence", strings.TrimSpace(e.Ref+" "+e.Note))
	}
	if m.Op == "revise" {
		block("new spec (empty: unchanged)", m.Text)
		block("new contract (empty: unchanged)", m.Contract)
		return
	}
	block("text", m.Text)
	if m.Contract != "" {
		block("contract", m.Contract)
	}
}

// draftLine is one draft in a line: a new handoff (kind, recipient, title) or a reply.
func draftLine(d drafts.Draft) string {
	switch {
	case d.New != nil:
		return fmt.Sprintf("new %s to %s: %s", sl(string(d.New.Kind)), sl(d.New.To), sl(d.New.Title))
	case d.Msg != nil:
		s := fmt.Sprintf("reply on #%s: %s", sl(d.HandoffID), sl(d.Msg.Op))
		if d.Msg.Point > 0 {
			s += fmt.Sprintf(" point %d", d.Msg.Point)
		}
		if t := strings.TrimSpace(d.Msg.Text); t != "" && d.Msg.Op != "revise" {
			if r := []rune(t); len(r) > 80 {
				t = string(r[:79]) + "…"
			}
			s += ": " + sl(t)
		}
		return s
	}
	return "(empty)"
}

func newSendDraftCmd(env Env) *cobra.Command {
	return &cobra.Command{
		Use:   "send-draft ID",
		Short: "Send a draft your agent left (as you), then delete it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := env.drafts()
			if err != nil {
				return err
			}
			c, t, err := env.Client(false)
			if err != nil {
				return err
			}
			id := args[0]
			v, err := s.Send(cmd.Context(), c, id, drafts.SendOptions{Member: t.Member, Mode: env.Mode("")})
			switch {
			case errors.Is(err, drafts.ErrNotFound):
				return fmt.Errorf("no draft %s (%s handoff drafts lists them)", sl(id), env.prog())
			case errors.Is(err, drafts.ErrSending):
				return fmt.Errorf("draft %s is already being sent (or was just sent): %s handoff ls shows it", sl(id), env.prog())
			case err != nil:
				return fmt.Errorf("not sent, the draft is kept: %w", err)
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "sent %s: #%s %s (%s)\n", id, v.ID, sl(v.Title), v.State)
			for _, w := range v.Warnings {
				_, _ = fmt.Fprintf(out, "warning: %s\n", sl(w))
			}
			return nil
		},
	}
}

func newDropDraftCmd(env Env) *cobra.Command {
	return &cobra.Command{
		Use:   "drop-draft ID",
		Short: "Delete a draft without sending it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := env.drafts()
			if err != nil {
				return err
			}
			if err := s.Delete(args[0]); errors.Is(err, drafts.ErrNotFound) {
				return fmt.Errorf("no draft %s (%s handoff drafts lists them)", sl(args[0]), env.prog())
			} else if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "dropped %s\n", sl(args[0]))
			return err
		},
	}
}
