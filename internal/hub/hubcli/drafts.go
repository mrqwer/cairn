package hubcli

import (
	"errors"
	"fmt"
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
	return cmd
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
			d, err := s.Get(args[0])
			if errors.Is(err, drafts.ErrNotFound) {
				return fmt.Errorf("no draft %s (%s handoff drafts lists them)", sl(args[0]), env.prog())
			}
			if err != nil {
				return err
			}
			c, _, err := env.Client(false)
			if err != nil {
				return err
			}
			v, err := s.Send(cmd.Context(), c, d)
			if err != nil {
				return fmt.Errorf("not sent, the draft is kept: %w", err)
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "sent %s: #%s %s (%s)\n", d.ID, v.ID, sl(v.Title), v.State)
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
