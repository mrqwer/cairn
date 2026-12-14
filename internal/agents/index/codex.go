package index

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/mrqwer/cairn/internal/agents"
)

const codexJSONL1 = "codex-jsonl@1"

// codexParser reads Codex CLI rollout files
// (~/.codex/sessions/YYYY/MM/DD/rollout-<time>-<id>.jsonl): one JSON
// object per line, {"timestamp", "type", "payload"}. The first
// "session_meta" payload holds the session id and cwd ("turn_context" also
// has a cwd); "response_item" payloads of type "message" with role "user"
// or "assistant" hold the conversation as input_text/output_text parts.
// Only those texts are kept: developer and injected context messages,
// reasoning, tool calls and their output, images and the "event_msg"
// records that repeat the messages never reach the index. The first
// layout (a header object with id and timestamp, then the items at the
// top level) is read too. Unknown records are ignored.
type codexParser struct{}

func (codexParser) Name() string { return codexJSONL1 }

func (codexParser) Parse(r io.Reader) (Transcript, error) { return parseCodex(r, nil) }

// ParseHead is Parse that stops after the line during which limit bytes of
// r were consumed, once the session id, cwd and start time are known.
func (codexParser) ParseHead(r io.Reader, limit int64) (Transcript, error) {
	cr := &countingReader{r: r}
	return parseCodex(cr, func(tr *Transcript) bool {
		return cr.n >= limit && tr.NativeID != "" && tr.Cwd != "" && !tr.StartedAt.IsZero()
	})
}

type codexLine struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Payload   json.RawMessage `json:"payload"`
	// The first layout: a header with id, items at the top level.
	ID         string          `json:"id"`
	RecordType string          `json:"record_type"`
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
}

type codexPayload struct {
	Type    string          `json:"type"`
	ID      string          `json:"id"`
	Cwd     string          `json:"cwd"`
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

// codexRecords are the rollout record types; anything else is a newer
// record cairn does not read.
var codexRecords = map[string]bool{"session_meta": true, "response_item": true, "event_msg": true,
	"turn_context": true, "compacted": true}

// codexItems are the response item types of the first layout, written at
// the top level.
var codexItems = map[string]bool{"message": true, "reasoning": true, "function_call": true,
	"function_call_output": true, "local_shell_call": true, "custom_tool_call": true,
	"custom_tool_call_output": true, "web_search_call": true}

// codexTagWrappers are the tags of context Codex injects as a user
// message part (environment, instructions, interruptions, skills,
// subagent reports); a part is injected only when it is one whole
// element, <tag>...</tag>.
var codexTagWrappers = []string{"environment_context", "user_instructions", "turn_aborted",
	"recommended_plugins", "subagent_notification", "skill", "user_shell_command"}

// codexAgentsHeader starts the project instructions part, which is the
// header line, a blank line and one <INSTRUCTIONS> block.
const codexAgentsHeader = "# AGENTS.md instructions"

// codexHarnessWarning starts a fixed warning Codex sends as a user part.
const codexHarnessWarning = "Warning: apply_patch was requested via exec_command."

// isCodexInjected reports whether one (trimmed) user text part is
// context Codex injected rather than the user's text.
func isCodexInjected(t string) bool {
	for _, tag := range codexTagWrappers {
		if strings.HasPrefix(t, "<"+tag+">") && strings.HasSuffix(t, "</"+tag+">") {
			return true
		}
	}
	if strings.HasPrefix(t, codexAgentsHeader) {
		header, rest, _ := strings.Cut(t, "\n")
		return !strings.Contains(header, "<") && strings.HasPrefix(rest, "\n<INSTRUCTIONS>\n") &&
			strings.HasSuffix(rest, "</INSTRUCTIONS>")
	}
	return strings.HasPrefix(t, codexHarnessWarning)
}

// codexImageTag is a text part Codex puts around a pasted image.
var codexImageTag = regexp.MustCompile(`^(<image\b[^>]*>|</image>)$`)

// Metadata of a line too long to decode, read from its head. The record
// type and time come first on a rollout line; a session_meta payload
// starts with its id and cwd.
var (
	codexHeadType = regexp.MustCompile(`"type":"(session_meta|response_item|event_msg|turn_context|compacted)"`)
	codexHeadID   = regexp.MustCompile(`"id":"([^"\\]*)"`)
)

// parseCodex reads r line by line; stop, when set, ends the read early.
// Base64 image data (data URLs) is dropped while streaming; a line still
// over MaxLine is skipped, its head giving the time (and for session_meta
// the id and cwd).
func parseCodex(r io.Reader, stop func(*Transcript) bool) (Transcript, error) {
	var tr Transcript
	valid, text := 0, 0
	more := func() bool { return stop == nil || !stop(&tr) }
	err := eachLine(newDataURLDropper(r), MaxLine, func(b []byte, tooLong bool, edge []byte) bool {
		if tooLong {
			tr.Skipped++
			head, _, _ := bytes.Cut(edge, []byte("\n"))
			if m := codexHeadType.FindSubmatch(head); m != nil {
				valid++
				if string(m[1]) == "session_meta" {
					var sid, cwd string
					if m := codexHeadID.FindSubmatch(head); m != nil {
						sid = string(m[1])
					}
					if m := headCwd.FindSubmatch(head); m != nil {
						_ = json.Unmarshal(m[1], &cwd)
					}
					tr.noteIDs(sid, cwd)
				}
				if m := headTime.FindSubmatch(head); m != nil {
					at, _ := time.Parse(time.RFC3339Nano, string(m[1]))
					tr.noteTime(at)
				}
			}
			return more()
		}
		b = bytes.TrimSpace(b)
		if len(b) == 0 {
			return true
		}
		var l codexLine
		if json.Unmarshal(b, &l) != nil {
			tr.Skipped++
			return true
		}
		at, _ := time.Parse(time.RFC3339Nano, l.Timestamp)
		switch {
		case codexRecords[l.Type]:
			valid++
			tr.noteTime(at)
			var p codexPayload
			if json.Unmarshal(l.Payload, &p) != nil {
				return more()
			}
			switch {
			case l.Type == "session_meta":
				tr.noteIDs(p.ID, p.Cwd)
			case l.Type == "turn_context":
				tr.noteIDs("", p.Cwd)
			case l.Type == "response_item" && p.Type == "message":
				tr.addCodexMessage(p.Role, p.Content, at, &text)
			}
		case codexItems[l.Type]:
			valid++
			tr.noteTime(at)
			if l.Type == "message" {
				tr.addCodexMessage(l.Role, l.Content, at, &text)
			}
		case l.Type == "" && l.RecordType != "":
			valid++ // first layout: a state record
		case l.Type == "" && l.ID != "" && !at.IsZero():
			valid++ // first layout: the header
			tr.noteIDs(l.ID, "")
			tr.noteTime(at)
		case l.Type == "":
			tr.Skipped++
			return true
		}
		return more()
	})
	if err != nil {
		return tr, err
	}
	if valid == 0 {
		return tr, ErrNoTranscript
	}
	return tr, nil
}

// addCodexMessage keeps the text of one user or assistant message, at
// most MaxText of text in all.
func (tr *Transcript) addCodexMessage(role string, content json.RawMessage, at time.Time, text *int) {
	if role != "user" && role != "assistant" {
		return
	}
	t := strings.TrimSpace(codexText(content, role == "user"))
	if t == "" {
		return
	}
	if tr.FirstPrompt == "" && role == "user" {
		tr.FirstPrompt = agents.RealPrompt(t)
	}
	if *text+len(t) > MaxText {
		tr.Truncated = true
		return
	}
	*text += len(t)
	tr.Messages = append(tr.Messages, Message{Role: role, Text: t, At: at})
}

// codexText is the text of a message's content: its text parts, without
// image tags and, for a user message, without injected context parts (a
// string content is one part).
func codexText(raw json.RawMessage, user bool) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if user && isCodexInjected(strings.TrimSpace(s)) {
			return ""
		}
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var out []string
	for _, p := range parts {
		switch p.Type {
		case "input_text", "output_text", "text":
			t := strings.TrimSpace(p.Text)
			if t != "" && !codexImageTag.MatchString(t) && (!user || !isCodexInjected(t)) {
				out = append(out, p.Text)
			}
		}
	}
	return strings.Join(out, "\n")
}
