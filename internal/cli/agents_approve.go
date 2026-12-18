package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/agents"
	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/approval"
	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/tmux"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/view/run"
)

// exitChanged is the exit status of an approve, deny or send refused
// because the pane no longer shows what the user saw (spec §8.1): the
// same 3 as a stale --expect-rev.
const exitChanged = run.ExitChanged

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
func (p tmuxPane) Keys(ctx context.Context, keys ...string) error {
	return p.c.SendKeys(ctx, p.id, keys...)
}
func (p tmuxPane) Line(ctx context.Context, text string) error { return p.c.SendLine(ctx, p.id, text) }
func (p tmuxPane) Paste(ctx context.Context, text string) error {
	return p.c.PasteText(ctx, p.id, text)
}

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

// hooked: the tool's hooks announce each call (claude), so an answer is
// bound to the pending call; otherwise the screen is the only source and
// an answer to a one-time nonce.
func (t answerTarget) hooked() bool { return t.a.HooksReport(agents.KindTool) }

// current re-reads the conversation's record.
func (t answerTarget) current() (conv.Conversation, error) {
	c, ok, err := t.e.store.Get(t.c.ID)
	if err == nil && !ok {
		err = fmt.Errorf("%w (the conversation is gone)", approval.ErrChanged)
	}
	return c, err
}

// checkOf is the check of an answer with token fp against record c. A
// hooked tool must be waiting for permission on a recorded call, and the
// token is bound to that call; any other tool must be running.
func (t answerTarget) checkOf(c conv.Conversation, fp string) (approval.Check, error) {
	if t.hooked() {
		if c.State != conv.StateWaiting || c.WaitingFor != conv.WaitingPermission || c.PendingTool == nil {
			return approval.Check{}, fmt.Errorf("%w (%s is not waiting for permission)", approval.ErrChanged, convTitle(c))
		}
		pt := c.PendingTool
		call := pt.Identity()
		return approval.Check{FP: fp, Call: call, Need: true,
			Pending: approval.Call{Kind: pt.Kind, Summary: pt.Summary, Cut: pt.Cut, Cwd: c.Cwd},
			Moved: func() bool {
				r, err := t.current()
				return err == nil && (r.State != conv.StateWaiting || r.PendingTool.Identity() != call)
			}}, nil
	}
	switch c.State {
	case conv.StateStarting, conv.StateWorking, conv.StateWaiting, conv.StateIdle:
		return approval.Check{FP: fp, Nonce: true}, nil
	}
	return approval.Check{}, fmt.Errorf("%w (%s is not running)", approval.ErrChanged, convTitle(c))
}

// load is the check of an answer with token fp, read when called (under
// the guard's lock).
func (t answerTarget) load(fp string) func() (approval.Check, error) {
	return func() (approval.Check, error) {
		c, err := t.current()
		if err != nil {
			return approval.Check{}, err
		}
		return t.checkOf(c, fp)
	}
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
	Approve []string `json:"approve,omitempty"`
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

// approveOff is the refusal of approve for a tool whose table does not
// turn it on.
func (t answerTarget) approveOff() error {
	return fmt.Errorf("approve %s in its pane (not verified on real %s yet); cairn agent deny works", t.a.Name, t.a.Name)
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
		Use:     verb + " <id|name> [--prompt FP]",
		Short:   map[bool]string{false: "Approve the permission prompt a conversation shows, once", true: "Deny the permission prompt a conversation shows"}[deny],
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
			if !deny && !t.a.Approval.Approve {
				return t.approveOff()
			}
			answer := approval.Approve
			keys := t.a.Approval.ApproveKeys
			if deny {
				answer, keys = approval.Deny, t.a.Approval.DenyKeys
			}
			p, err := answer(ctx, t.guard(), t.a.Approval, t.pane, t.load(fp))
			switch {
			case errors.Is(err, approval.ErrChanged):
				return refuse(cmd, err)
			case errors.Is(err, approval.ErrNotConfirmed):
				return fmt.Errorf("%s %s: %w", verb, view.Safe(convTitle(t.c)), err)
			case err != nil:
				return err
			}
			summary := fmt.Sprintf("%s %s in %s: %s", verb, t.a.Name, convTitle(t.c), p.Command)
			if err := t.record(kind, summary, map[string]any{"conversation": t.c.ID, "fp": fp, "command": p.Command, "keys": keys}); err != nil {
				return err
			}
			if asJSON {
				return writeJSON(out, map[string]any{"id": t.c.ID, "fp": fp, "command": p.Command, "keys": keys})
			}
			_, _ = fmt.Fprintf(out, "%s %s in %s: %s\n", map[bool]string{false: "approved", true: "denied"}[deny], t.a.Name,
				view.Safe(convTitle(t.c)), view.Safe(p.Command))
			return nil
		},
	}
	cmd.Flags().StringVar(&fp, "prompt", "", "the prompt being answered, as shown by the command without --prompt")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

// show prints the prompt on screen, checked as an answer to it would be,
// and the --prompt that answers it: the token bound to the pending call,
// or a fresh one-time nonce for a tool without hooks.
func (t answerTarget) show(cmd *cobra.Command, asJSON bool) error {
	ctx := ctxOf(cmd)
	s, err := t.pane.Capture(ctx)
	if err != nil {
		return err
	}
	ch, err := t.checkOf(t.c, "")
	if err != nil {
		return refuse(cmd, err)
	}
	p, ok := approval.Find(t.a.Approval, s, ch.Call)
	if !ok {
		return refuse(cmd, fmt.Errorf("%w (no permission prompt on screen)", approval.ErrChanged))
	}
	ch.FP, ch.Nonce, ch.Approve = p.FP, false, t.a.Approval.Approve
	if _, err := approval.Verify(t.a.Approval, s, ch); err != nil {
		return refuse(cmd, err)
	}
	token := p.FP
	if !t.hooked() {
		if token, err = t.guard().Issue(ctx, p.Screen); err != nil {
			return err
		}
	}
	j := pendingJSON{ID: t.c.ID, Tool: t.a.Name, Command: p.Command, Option: p.Option, FP: token,
		Deny: []string{"cairn", "agent", "deny", t.c.ID, "--prompt", token}}
	if t.a.Approval.Approve {
		j.Approve = []string{"cairn", "agent", "approve", t.c.ID, "--prompt", token}
	}
	if pt := t.c.PendingTool; pt != nil && t.hooked() {
		j.Call, j.Summary = pt.Tool, pt.Summary
	}
	out := cmd.OutOrStdout()
	if asJSON {
		return writeJSON(out, j)
	}
	_, _ = fmt.Fprintf(out, "%s (%s) asks: %s\n", view.Safe(convTitle(t.c)), t.a.Name, view.Safe(p.Command))
	if j.Approve != nil {
		_, _ = fmt.Fprintf(out, "yes presses %s (%s):\n  %s\n", strings.Join(t.a.Approval.ApproveKeys, " "), view.Safe(p.Option), strings.Join(j.Approve, " "))
	} else {
		_, _ = fmt.Fprintf(out, "yes: %v\n", t.approveOff())
	}
	_, _ = fmt.Fprintf(out, "no presses Escape:\n  %s\n", strings.Join(j.Deny, " "))
	return nil
}

// newAgentsSendCmd is "agent send": type one reply line, or paste a
// multi-line text read from stdin (--stdin), into a conversation's pane.
func newAgentsSendCmd() *cobra.Command {
	var stdin bool
	cmd := &cobra.Command{
		Use:   "send <id|name> (-- <text> | --stdin)",
		Short: "Type a reply and Enter into a conversation's pane (idle, waiting for input, or working)",
		Example: "  cairn agent send 01J9 -- 'yes, use the second approach'\n" +
			"  cairn agent send 01J9 --stdin < prompt.md",
		Args: func(cmd *cobra.Command, args []string) error {
			if stdin {
				return cobra.ExactArgs(1)(cmd, args)
			}
			return cobra.MinimumNArgs(2)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			var text string
			if stdin {
				b, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), approval.MaxText+1))
				if err != nil {
					return err
				}
				// Refuse before the CRLF replace: a longer input must not
				// shrink under the limit and be sent cut short.
				if len(b) > approval.MaxText {
					return fmt.Errorf("the text is longer than %d bytes", approval.MaxText)
				}
				// A browser sends a textarea's line ends as CRLF.
				text = strings.ReplaceAll(string(b), "\r\n", "\n")
				if err := approval.CheckText(text); err != nil {
					return err
				}
			} else {
				text = strings.Join(args[1:], " ")
				if err := approval.CheckLine(text); err != nil {
					return err
				}
			}
			t, err := target(cmd, args[0])
			if errors.Is(err, approval.ErrChanged) {
				return refuse(cmd, err)
			}
			if err != nil {
				return err
			}
			c := t.c
			// claude and codex queue what is typed during a turn, so a
			// working conversation takes a send too; the pane check
			// (InputReady) refuses whenever a prompt or menu shows.
			switch {
			case c.State == conv.StateWaiting && c.WaitingFor == conv.WaitingPermission:
				return refuse(cmd, fmt.Errorf("%w (%s waits on a permission prompt: answer it first)", approval.ErrChanged, convTitle(c)))
			case c.State != conv.StateIdle && c.State != conv.StateWorking && c.State != conv.StateWaiting:
				return refuse(cmd, fmt.Errorf("%w (%s is not running)", approval.ErrChanged, convTitle(c)))
			}
			if stdin {
				err = approval.SendText(ctxOf(cmd), t.guard(), t.a.Approval, t.pane, text)
			} else {
				err = approval.Send(ctxOf(cmd), t.guard(), t.a.Approval, t.pane, text)
			}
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
	cmd.Flags().BoolVar(&stdin, "stdin", false, "read a multi-line text (at most 32 KiB) from stdin and paste it")
	return cmd
}
