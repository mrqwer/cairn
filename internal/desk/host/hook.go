package host

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mrqwer/cairn/v4/internal/agents/hooks"
	"github.com/mrqwer/cairn/v4/internal/agents/index"
)

// claudeEvents are the claude hooks the host adds.
var claudeEvents = []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PermissionRequest",
	"PostToolUse", "Notification", "Stop"}

// hookTimeout bounds one hook run, in seconds; the host answers at once.
const hookTimeout = 10

// shQuote makes s one shell word: claude runs hook commands through a
// shell (bash, also on Windows).
func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// claudeSettings is the --settings file whose hooks report to the host.
func claudeSettings(self, registry string) ([]byte, error) {
	type cmd struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	type group struct {
		Hooks []cmd `json:"hooks"`
	}
	for _, s := range []string{self, registry} {
		if !utf8.ValidString(s) || strings.ContainsAny(s, "\x00\n\r") {
			return nil, fmt.Errorf("host: unusable path %q for a hook", s)
		}
	}
	out := map[string][]group{}
	for _, e := range claudeEvents {
		c := shQuote(self) + " hook --registry " + shQuote(registry) + " " + e
		out[e] = []group{{Hooks: []cmd{{Type: "command", Command: c, Timeout: hookTimeout}}}}
	}
	return marshalNoEscape(map[string]any{"hooks": out})
}

// hookInput is what the host reads of a hook's JSON.
type hookInput struct {
	SessionID        string         `json:"session_id"`
	ToolName         string         `json:"tool_name"`
	ToolInput        map[string]any `json:"tool_input"`
	NotificationType string         `json:"notification_type"`
	Message          string         `json:"message"`
	Type             string         `json:"type"`      // codex notify
	ThreadID         string         `json:"thread-id"` // codex notify
}

// validConv: a conversation id is a short plain token.
func validConv(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if !wordRune(r) {
			return false
		}
	}
	return true
}

func wordRune(r rune) bool {
	return r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
}

// hook folds one hook event into the host's state.
func (h *host) hook(event string, payload json.RawMessage) {
	var in hookInput
	_ = json.Unmarshal(payload, &in)
	h.mu.Lock()
	defer h.mu.Unlock()
	conv := in.SessionID
	if event == "codex" {
		conv = in.ThreadID
	}
	if validConv(conv) && conv != h.info.Conversation {
		h.info.Conversation = conv
		_ = writeInfo(h.dir, h.info)
	}
	working := func() {
		h.state, h.graceAt = StateWorking, time.Time{}
		if len(h.approvals) > 0 { // a prompt is still on screen
			h.state = StateWaits
		}
	}
	idle := func() { h.state, h.graceAt, h.approvals = StateIdle, time.Time{}, nil }
	switch event {
	case "SessionStart", "Stop":
		idle()
		h.starting = false
	case "UserPromptSubmit":
		h.approvals = nil
		working()
		h.setDraft(0, "UserPromptSubmit", time.Now()) // the input line was sent
	case "PreToolUse":
		working()
		h.lastTool.name, h.lastTool.input = in.ToolName, in.ToolInput
	case "PostToolUse":
		// Only the prompt of the call that finished (parallel calls, or
		// one the UI answered already, leave the others open).
		sum := hooks.ToolSummary(in.ToolName, in.ToolInput).Summary
		for i, a := range h.approvals {
			if a.Tool == hooks.CleanReason(in.ToolName) && (sum == "" || a.Summary == sum) {
				h.approvals = append(h.approvals[:i], h.approvals[i+1:]...)
				break
			}
		}
		working()
	case "PermissionRequest":
		h.addApproval(in.ToolName, in.ToolInput)
	case "Notification":
		if hooks.Permission(in.NotificationType, in.Message) && len(h.approvals) == 0 {
			// A claude without the PermissionRequest hook: the last
			// announced tool call is the one asking.
			h.addApproval(h.lastTool.name, h.lastTool.input)
		}
	case "codex":
		if in.Type == "agent-turn-complete" {
			idle()
		}
	}
}

func (h *host) addApproval(tool string, input map[string]any) {
	sum := hooks.ToolSummary(tool, input).Summary
	if sum == "" && input != nil {
		b, _ := json.Marshal(input)
		sum = hooks.CleanReason(index.Redact(string(b)))
	}
	a := &approval{Approval: Approval{ID: randHex(4), Tool: hooks.CleanReason(tool), Summary: sum, At: time.Now().UTC()}}
	h.approvals = append(h.approvals, a)
	h.issued[a.ID] = true
	h.state, h.graceAt = StateWaits, time.Time{}
}

// maxHookInput bounds a hook's JSON input; a longer one is reported
// without it.
const maxHookInput = 1 << 20

// RunHook is `cairn-desk hook --registry FILE EVENT [JSON]`: it reports a
// tool hook to its host and prints the host's answer for the tool. claude
// passes the hook input on stdin; codex's notify passes it as the last
// argument. It always exits 0: a hook must never break the tool.
func RunHook(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) < 3 || args[0] != "--registry" {
		_, _ = fmt.Fprintln(stderr, "usage: cairn-desk hook --registry FILE EVENT [JSON]")
		return 0
	}
	reg, event := args[1], args[2]
	var payload []byte
	if len(args) > 3 {
		payload = []byte(args[3])
	} else if stdin != nil {
		payload, _ = io.ReadAll(io.LimitReader(stdin, maxHookInput+1))
	}
	if len(payload) > maxHookInput || !json.Valid(payload) {
		payload = nil
	}
	info, err := readInfo(reg)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "cairn-desk hook:", err)
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, err := (&Client{info: info}).call(ctx, request{Op: "hook", Event: event, Payload: payload})
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "cairn-desk hook:", err)
		return 0
	}
	_, _ = io.WriteString(stdout, r.Out)
	return 0
}
