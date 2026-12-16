package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/agents"
	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/hooks"
	"github.com/mrqwer/cairn/v3/internal/agents/index"
)

// Bounds of one cairn event run: a hook must never stall its tool.
const (
	eventLockWait  = 2 * time.Second
	eventStdinWait = time.Second
	eventStdinMax  = 64 << 10
)

// newEventCmd is "cairn event", run by tool hooks. It never fails and never
// prints to stdout (a tool may read a hook's stdout as input): problems are
// one line on stderr and exit status 0, so a hook never breaks the tool.
func newEventCmd() *cobra.Command {
	var id, kind, reason, nativeID, tool string
	var stdinJSON, fromHook bool
	cmd := &cobra.Command{
		Use:                "event --conversation <id> --kind <kind>",
		Short:              "Record a state event of an agent conversation (run by tool hooks)",
		Args:               cobra.ArbitraryArgs,
		FParseErrWhitelist: cobra.FParseErrWhitelist{UnknownFlags: true},
		RunE: func(cmd *cobra.Command, args []string) error {
			note := func(format string, a ...any) {
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "cairn event: "+format+"\n", a...)
			}
			var in hookInput
			if fromHook {
				// A hook of the user's settings (agent hooks install): the
				// conversation is found, or recorded, by the tool's session id.
				if os.Getenv("CAIRN_CONVERSATION") != "" {
					return nil // cairn started it: its own per-process hook reports
				}
				var err error
				if id, kind, in, err = fromHookEvent(cmd, tool, args); err != nil {
					note("%v", err)
					return nil
				}
				if id == "" {
					return nil // an event cairn does not track
				}
				reason, nativeID = in.Message, in.SessionID
			}
			if id == "" {
				note("--conversation is required")
				return nil
			}
			if stdinJSON && !fromHook && !interactive(cmd.InOrStdin()) {
				in = readHookInput(cmd.InOrStdin())
				if reason == "" {
					reason = in.Message
				}
				if nativeID == "" {
					nativeID = in.SessionID
				}
			}
			dirs, err := stateDirs()
			if err != nil {
				note("%v", err)
				return nil
			}
			ev := agents.Event{TS: time.Now().UTC(), Conversation: id, Kind: kind, Reason: reason, NativeID: nativeID}
			switch kind {
			case conv.StateWaiting:
				ev.WaitingFor = conv.WaitingInput
				if hooks.Permission(in.NotificationType, reason) {
					ev.WaitingFor = conv.WaitingPermission
				}
			case agents.KindTool:
				call := hooks.ToolSummary(in.ToolName, in.ToolInput)
				ev.Tool, ev.ToolKind, ev.Summary, ev.Cut = hooks.CleanReason(in.ToolName), call.Kind, call.Summary, call.Cut
				if agents.ValidNativeID(in.ToolUseID) {
					ev.CallID = in.ToolUseID
				}
			}
			s := agentStore(dirs)
			if _, err := hooks.Post(s, ev, eventLockWait); err != nil {
				note("%v", err)
				return nil
			}
			// A conversation that stopped taking a slot lets the oldest
			// queued one start.
			switch kind {
			case conv.StateIdle, conv.StateDone, conv.StateFailed, conv.StateStopped:
				if _, _, err := agents.Promote(s, agentQueue(dirs, s, nil), time.Now().UTC(), eventLockWait); err != nil {
					note("queue: %v", err)
				}
			}
			// A turn that stopped may have stopped on the account's limit
			// (agents.auto_switch, spec v3 §8.6). A hand-started tool
			// (--from-hook) has no cairn pane to switch in.
			if (kind == conv.StateWaiting || kind == conv.StateIdle) && !fromHook {
				maybeAutoSwitch(dirs, id)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&id, "conversation", "", "conversation id")
	f.StringVar(&kind, "kind", "", "working | waiting | idle | done | failed | stopped | ready | activity | tool")
	f.StringVar(&reason, "reason", "", "why the conversation waits")
	f.StringVar(&nativeID, "native-id", "", "the tool's own id of the conversation (fills an unknown one)")
	f.BoolVar(&stdinJSON, "stdin-json", false, "read the hook's JSON input (message, session_id) from stdin")
	f.BoolVar(&fromHook, "from-hook", false, "run by an installed hook: key by session id")
	f.StringVar(&tool, "tool", "", "with --from-hook: claude or codex")
	return cmd
}

// fromHookEvent reads the input of a hook installed in the tool's own
// settings (claude: JSON on stdin, the event in hook_event_name; codex:
// the notify JSON as the last argument) and returns the conversation id
// for its session (recording a new one, unnamed, when cairn has none),
// the event kind and the input. An event cairn does not track gives no
// id.
func fromHookEvent(cmd *cobra.Command, tool string, args []string) (string, string, hookInput, error) {
	var in hookInput
	var kind string
	dirs, err := stateDirs()
	if err != nil {
		return "", "", in, err
	}
	as, _, err := adapter.Load(wsRoot, dirs)
	if err != nil {
		return "", "", in, err
	}
	i := slices.IndexFunc(as, func(a adapter.Adapter) bool { return a.Name == tool })
	if i < 0 {
		return "", "", in, fmt.Errorf("unknown tool %q", tool)
	}
	a := as[i]
	switch a.Capabilities.Hooks {
	case "settings-file":
		if interactive(cmd.InOrStdin()) {
			return "", "", in, errors.New("--from-hook reads the hook's JSON from stdin")
		}
		in = readHookInput(cmd.InOrStdin())
		kind = a.Hooks.Events[in.HookEvent]
	case "config-override":
		if len(args) == 0 {
			return "", "", in, errors.New("--from-hook: no notify payload")
		}
		var p struct {
			Type     string `json:"type"`
			ThreadID string `json:"thread-id"`
			Cwd      string `json:"cwd"`
		}
		if json.Unmarshal([]byte(args[len(args)-1]), &p) != nil {
			return "", "", in, errors.New("--from-hook: the notify payload is not JSON")
		}
		in.SessionID, in.Cwd = p.ThreadID, p.Cwd
		if p.Type == "agent-turn-complete" {
			kind = a.Hooks.Kind
		}
	default:
		return "", "", in, fmt.Errorf("%s has no hooks", tool)
	}
	if kind == "" || !agents.ValidNativeID(in.SessionID) {
		return "", "", in, nil
	}
	s := agentStore(dirs)
	all, err := s.List(conv.Filter{Tool: tool, Archived: true})
	if err != nil {
		return "", "", in, err
	}
	for _, c := range all {
		if c.NativeID != in.SessionID {
			continue
		}
		// Resumed by hand: a live event of a conversation that had ended
		// is a new launch, which starts over (spec §9.3).
		switch c.State {
		case conv.StateStopped, conv.StateDone, conv.StateFailed:
			if kind != c.State && kind != conv.StateStopped {
				_, err = s.TryUpdate(c.ID, eventLockWait, func(r *conv.Conversation) error {
					r.State, r.WaitingReason, r.WaitingFor = conv.StateStarting, "", ""
					return nil
				})
			}
		}
		return c.ID, kind, in, err
	}
	now := time.Now().UTC()
	nc := conv.Conversation{ID: conv.NewID(now, nil), Tool: tool, NativeID: in.SessionID, Cwd: index.CleanCwd(in.Cwd),
		State: conv.StateStarting, StateSource: conv.SourceHook, CreatedAt: now, LastActivityAt: now}
	added, err := s.InsertNew([]conv.Conversation{nc})
	if err != nil {
		return "", "", in, err
	}
	if len(added) == 0 {
		// Another first event of this session won the insert: use its
		// record. None listed: removed by agent rm, and it stays removed.
		all, err := s.List(conv.Filter{Tool: tool, Archived: true})
		if i := slices.IndexFunc(all, func(c conv.Conversation) bool { return c.NativeID == in.SessionID }); err == nil && i >= 0 {
			return all[i].ID, kind, in, nil
		}
		return "", "", in, err
	}
	return nc.ID, kind, in, nil
}

// hookInput is the part of a hook's JSON input cairn event reads.
type hookInput struct {
	Message          string         `json:"message"`
	SessionID        string         `json:"session_id"`
	NotificationType string         `json:"notification_type"`
	ToolName         string         `json:"tool_name"`
	ToolInput        map[string]any `json:"tool_input"`
	ToolUseID        string         `json:"tool_use_id"`
	HookEvent        string         `json:"hook_event_name"`
	Cwd              string         `json:"cwd"`
}

// readHookInput reads a hook's JSON input, bounded in size and time;
// anything unreadable gives the zero input.
func readHookInput(in io.Reader) hookInput {
	done := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(io.LimitReader(in, eventStdinMax))
		// Drain the rest (a tool's output can be large) so the tool's
		// write to the hook does not fail.
		_, _ = io.Copy(io.Discard, in)
		done <- b
	}()
	var b []byte
	select {
	case b = <-done:
	case <-time.After(eventStdinWait):
		return hookInput{}
	}
	var v hookInput
	if json.Unmarshal(b, &v) != nil {
		return hookInput{}
	}
	return v
}
