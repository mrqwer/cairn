package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/agents"
	"github.com/mrqwer/cairn/internal/agents/adapter"
	"github.com/mrqwer/cairn/internal/agents/approval"
	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/tmux"
	"github.com/mrqwer/cairn/internal/view"
)

// exitChanged is the exit status of an approve, deny or send refused
// because the pane no longer shows what the user saw (spec §8.1).
const exitChanged = 3

// History kinds of answers sent to a pane: recorded, never undone.
const (
	kindApprove = "agent.approve"
	kindDeny    = "agent.deny"
	kindSend    = "agent.send"
)

// tmuxPane is approval.Pane on a live tmux pane.
type tmuxPane struct {
	c  tmux.Client
	id string
}

func (p tmuxPane) Capture(ctx context.Context) (string, error) {
	return p.c.CapturePane(ctx, p.id, approval.CaptureStart)
}
func (p tmuxPane) Keys(ctx context.Context, keys ...string) error { return p.c.SendKeys(ctx, p.id, keys...) }
func (p tmuxPane) Line(ctx context.Context, text string) error   { return p.c.SendLine(ctx, p.id, text) }

// approvalPane opens the pane paneID of the tmux server socket (a seam
// for tests).
var approvalPane = func(socket, paneID string) approval.Pane {
	return tmuxPane{c: tmux.NewClient(socket), id: paneID}
}

// refuse prints why nothing was sent and exits 3.
func refuse(cmd *cobra.Command, err error) error {
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "cairn: %s\n", view.Safe(err.Error()))
	return &ExitError{Code: exitChanged}
}

// answerTarget is a conversation that can be answered and its live pane.
type answerTarget struct {
	e    *agentsEnv
	c    conv.Conversation
	a    adapter.Adapter
	pane approval.Pane
}

// livePane finds the pane of conversation id (its @cairn_agent marker) on
// the cairn tmux server; a dead or missing pane is an ErrChanged.
func livePane(cmd *cobra.Command, id string) (approval.Pane, error) {
	socket := socketName(cmd)
	drv, err := newDriver(socket)
	if err != nil {
		return nil, err
	}
	snap, err := drv.Snapshot(ctxOf(cmd))
	if err != nil {
		return nil, err
	}
	for _, s := range snap.Sessions {
		for _, w := range s.Windows {
			for _, p := range w.Panes {
				if p.Agent == id && !p.Dead {
					return approvalPane(socket, p.ID), nil
				}
			}
		}
	}
	return nil, fmt.Errorf("%w (the conversation has no live pane)", approval.ErrChanged)
}

// target resolves ref to a conversation whose tool has an [approval]
// table and finds its live pane.
func target(cmd *cobra.Command, ref string) (answerTarget, error) {
	e, err := loadAgents()
	if err != nil {
		return answerTarget{}, err
	}
	c, err := e.resolve(ref)
	if err != nil {
		return answerTarget{}, err
	}
	a, ok := e.adapter(c.Tool)
	if !ok {
		return answerTarget{}, fmt.Errorf("%s: unknown tool %q", convTitle(c), c.Tool)
	}
	if !a.HasApproval() {
		return answerTarget{}, fmt.Errorf("cairn cannot answer %s prompts (its adapter has no [approval] table); open it: cairn agent open %s", a.Name, c.ID)
	}
	pane, err := livePane(cmd, c.ID)
	if err != nil {
		return answerTarget{}, err
	}
	return answerTarget{e: e, c: c, a: a, pane: pane}, nil
}

// check is the state an approve or deny needs. A tool whose hooks
// announce tool calls must be waiting for permission and the screen must
// show the recorded call; for any other tool the screen is the only
// source, and the conversation must be live.
func (t answerTarget) check(fp string) (approval.Check, error) {
	c := t.c
	if t.a.HooksReport(agents.KindTool) {
		if c.State != conv.StateWaiting || c.WaitingFor != conv.WaitingPermission {
			return approval.Check{}, fmt.Errorf("%w (%s is not waiting for permission)", approval.ErrChanged, convTitle(c))
		}
		ch := approval.Check{FP: fp, NeedSummary: true}
		if c.PendingTool != nil {
			ch.Summary = c.PendingTool.Summary
		}
		return ch, nil
	}
	switch c.State {
	case conv.StateStarting, conv.StateWorking, conv.StateWaiting, conv.StateIdle:
		return approval.Check{FP: fp}, nil
	}
	return approval.Check{}, fmt.Errorf("%w (%s is not running)", approval.ErrChanged, convTitle(c))
}

func (t answerTarget) guard() approval.Guard {
	return approval.Guard{Dir: t.e.store.Root.Path(t.e.store.Dir + "/approve"), ID: t.c.ID}
}

// pendingJSON is agent approve|deny without --prompt, as --json.
type pendingJSON struct {
	ID      string   `json:"id"`
	Tool    string   `json:"tool"`
	Call    string   `json:"call,omitempty"`
	Summary string   `json:"summary,omitempty"`
	Command string   `json:"command"`
	Option  string   `json:"option"`
	FP      string   `json:"fp"`
	Approve []string `json:"approve"`
	Deny    []string `json:"deny"`
}

// record appends an answer to history (no files: it cannot be undone).
func (t answerTarget) record(kind, summary string, ops map[string]any) error {
	b, err := json.Marshal(ops)
	if err != nil {
		return err
	}
	if _, err := historyStore(t.e.dirs).AppendOps(kind, summary, nil, b); err != nil {
		return fmt.Errorf("sent, but not recorded in history: %w", err)
	}
	return nil
}

// newAgentsAnswerCmd is "agent approve" and "agent deny".
func newAgentsAnswerCmd(deny bool) *cobra.Command {
	verb, kind := "approve", kindApprove
	if deny {
		verb, kind = "deny", kindDeny
	}
	var fp string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   verb + " <id|name> [--prompt FP]",
		Short: map[bool]string{false: "Approve the permission prompt a conversation shows, once", true: "Deny the permission prompt a conversation shows"}[deny],
		Long: "Without --prompt: show the permission prompt on the conversation's pane, its fingerprint and the\n" +
			"command that answers it. With --prompt: answer it only if the pane still shows exactly that prompt\n" +
			"(and, for claude, the command its hook recorded); otherwise exit 3 and send nothing.\n" +
			"Approve presses the tool's one-time yes, never an \"always allow\" choice; deny presses Escape.",
		Example: "  cairn agent " + verb + " 01J9\n  cairn agent " + verb + " 01J9 --prompt 3f9c2a1b7d4e5f60",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := target(cmd, args[0])
			if errors.Is(err, approval.ErrChanged) {
				return refuse(cmd, err)
			}
			if err != nil {
				return err
			}
			ctx, out := ctxOf(cmd), cmd.OutOrStdout()
			if fp == "" {
				return t.show(cmd, asJSON)
			}
			ch, err := t.check(fp)
			if err != nil {
				return refuse(cmd, err)
			}
			answer := approval.Approve
			if deny {
				answer = approval.Deny
			}
			p, err := answer(ctx, t.guard(), t.a.Approval, t.pane, ch)
			if errors.Is(err, approval.ErrChanged) {
				return refuse(cmd, err)
			}
			if err != nil {
				return err
			}
			keys := t.a.Approval.ApproveKeys
			if deny {
				keys = t.a.Approval.DenyKeys
			}
			summary := fmt.Sprintf("%s %s in %s: %s", verb, t.a.Name, convTitle(t.c), p.Command)
			if err := t.record(kind, summary, map[string]any{"conversation": t.c.ID, "fp": p.FP, "command": p.Command, "keys": keys}); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(out, map[string]any{"id": t.c.ID, "fp": p.FP, "command": p.Command, "keys": keys})
			}
			_, _ = fmt.Fprintf(out, "%s %s in %s: %s\n", map[bool]string{false: "approved", true: "denied"}[deny], t.a.Name, view.Safe(convTitle(t.c)), view.Safe(p.Command))
			return nil
		},
	}
	cmd.Flags().StringVar(&fp, "prompt", "", "fingerprint of the prompt being answered (from the command without --prompt)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

// show prints the prompt on screen, checked as an approve of it would be.
func (t answerTarget) show(cmd *cobra.Command, asJSON bool) error {
	s, err := t.pane.Capture(ctxOf(cmd))
	if err != nil {
		return err
	}
	p, ok := approval.Find(t.a.Approval, s)
	if !ok {
		return refuse(cmd, fmt.Errorf("%w (no permission prompt on screen)", approval.ErrChanged))
	}
	ch, err := t.check(p.FP)
	if err == nil {
		_, err = approval.Verify(t.a.Approval, s, ch)
	}
	if err != nil {
		return refuse(cmd, err)
	}
	j := pendingJSON{ID: t.c.ID, Tool: t.a.Name, Command: p.Command, Option: p.Option, FP: p.FP,
		Approve: []string{"cairn", "agent", "approve", t.c.ID, "--prompt", p.FP},
		Deny:    []string{"cairn", "agent", "deny", t.c.ID, "--prompt", p.FP}}
	if pt := t.c.PendingTool; pt != nil {
		j.Call, j.Summary = pt.Tool, pt.Summary
	}
	out := cmd.OutOrStdout()
	if asJSON {
		return writeJSON(out, j)
	}
	_, _ = fmt.Fprintf(out, "%s (%s) asks: %s\n", view.Safe(convTitle(t.c)), t.a.Name, view.Safe(p.Command))
	_, _ = fmt.Fprintf(out, "approve presses: %s (%s)\n", strings.Join(t.a.Approval.ApproveKeys, " "), view.Safe(p.Option))
	_, _ = fmt.Fprintf(out, "approve: %s\ndeny:    %s\n", strings.Join(j.Approve, " "), strings.Join(j.Deny, " "))
	return nil
}

// newAgentsSendCmd is "agent send": type one reply line into a
// conversation waiting for input.
func newAgentsSendCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "send <id|name> -- <text>",
		Short: "Type one line and Enter into a conversation waiting for input",
		Long: "Types the text and Enter into the conversation's pane, only if it is idle or waiting for input and\n" +
			"the pane shows the tool's input line (never while a permission prompt or a menu shows); otherwise\n" +
			"exit 3 and send nothing.",
		Example: "  cairn agent send 01J9 -- 'yes, use the second approach'",
		Args:    cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			text := strings.Join(args[1:], " ")
			if err := approval.CheckLine(text); err != nil {
				return err
			}
			t, err := target(cmd, args[0])
			if errors.Is(err, approval.ErrChanged) {
				return refuse(cmd, err)
			}
			if err != nil {
				return err
			}
			c := t.c
			if c.State != conv.StateIdle && (c.State != conv.StateWaiting || c.WaitingFor == conv.WaitingPermission) {
				return refuse(cmd, fmt.Errorf("%w (%s is not waiting for input)", approval.ErrChanged, convTitle(c)))
			}
			err = approval.Send(ctxOf(cmd), t.guard(), t.a.Approval, t.pane, text)
			if errors.Is(err, approval.ErrChanged) {
				return refuse(cmd, err)
			}
			if err != nil {
				return err
			}
			// The text is the user's own, but history keeps no transcript
			// text: only its length.
			if err := t.record(kindSend, fmt.Sprintf("send a reply to %s", convTitle(c)), map[string]any{"conversation": c.ID, "bytes": len(text)}); err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "sent to %s\n", view.Safe(convTitle(c)))
			return nil
		},
	}
	return cmd
}
