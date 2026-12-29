package index

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// EntryTextMax caps the Text of one history entry as shown (CapText,
// after redaction). EntryReadMax caps it as read (four times as much), so
// a secret across the shown cut is still whole when it is redacted.
const (
	EntryTextMax = 16 << 10
	EntryReadMax = 4 * EntryTextMax
)

// HistoryEntry is one item of a conversation as a person reads it: a
// text turn, a tool call, a tool's result or the summary that replaced the
// context at a compaction. (index.Entry is the index
// record of a transcript, hence the longer name.)
type HistoryEntry struct {
	Role    string // "user" | "assistant" | "tool"
	Kind    string // "text" | "tool_use" | "tool_result" | "compact"
	At      time.Time
	Text    string // capped at EntryReadMax: redact, then CapText
	Summary string // tool_use: "Bash · go test ./..."; tool_result: first line; else ""
	Off     int64  // byte offset of the source line
}

// HistoryReader pages through the whole history of one transcript file.
type HistoryReader interface {
	// Page returns up to n entries that start before offset `before`
	// (0 = end of file), oldest first, and the offset to pass for the
	// previous page (0 when the start was reached). The entries of one
	// line are never split across pages, so a page holds more than n
	// entries only when a single line alone holds more.
	Page(path string, before int64, n int) (entries []HistoryEntry, prev int64, err error)
}

// HistoryFor returns the history reader for a transcript parser name;
// claude and codex transcripts have one.
func HistoryFor(parser string) (HistoryReader, bool) {
	switch parser {
	case claudeJSONL1:
		return historyReader{decode: claudeEntries, big: claudeBig, drop: newImageDropper}, true
	case codexJSONL1:
		return historyReader{decode: codexEntries, big: codexBig, drop: newDataURLDropper}, true
	}
	return nil, false
}

const (
	// historyWindow is how much of the file one backward read takes.
	historyWindow = 256 << 10
	// historyDecodeMax bounds a line that is decoded, after pasted
	// images are dropped from it; a longer one shows as tooLargeText.
	historyDecodeMax = 1 << 20
	tooLargeText     = "(message too large to show)"
	summaryRunes     = 80
)

type historyReader struct {
	decode func(line []byte, at int64) []HistoryEntry
	// big is the placeholder entry of a line too large to decode, from
	// its first and last edgeSize bytes; false when the line is not a
	// conversation item.
	big  func(edge []byte, at int64) (HistoryEntry, bool)
	drop func(io.Reader) *imageDropper
}

func (h historyReader) Page(path string, before int64, n int) ([]HistoryEntry, int64, error) {
	if n <= 0 || before < 0 {
		return nil, 0, fmt.Errorf("history page: n %d, before %d", n, before)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if before == 0 || before > st.Size() {
		before = st.Size()
	}
	var lines [][]HistoryEntry // newest first
	count, prev := 0, int64(0)
	err = eachLineBack(f, before, MaxLine, func(off int64, line []byte, edge []byte) bool {
		es := h.entries(off, line, edge)
		if len(es) == 0 {
			return true
		}
		if count > 0 && count+len(es) > n {
			prev = lines[len(lines)-1][0].Off
			return false
		}
		lines = append(lines, es)
		count += len(es)
		if count >= n {
			prev = off
			return false
		}
		return true
	})
	if err != nil {
		return nil, 0, err
	}
	out := make([]HistoryEntry, 0, count)
	for i := len(lines) - 1; i >= 0; i-- {
		out = append(out, lines[i]...)
	}
	return out, prev, nil
}

// entries decodes the line at off; a line too long to hold (edge set)
// or to decode becomes one placeholder entry, read from its edges.
func (h historyReader) entries(off int64, line, edge []byte) []HistoryEntry {
	if edge != nil {
		return h.placeholder(edge, off)
	}
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return nil
	}
	if len(line) > historyDecodeMax {
		if b, err := io.ReadAll(h.drop(bytes.NewReader(line))); err == nil {
			line = b
		}
		if len(line) > historyDecodeMax {
			edge = append(append(line[:edgeSize:edgeSize], '\n'), line[len(line)-edgeSize:]...)
			return h.placeholder(edge, off)
		}
	}
	return h.decode(line, off)
}

func (h historyReader) placeholder(edge []byte, off int64) []HistoryEntry {
	if e, ok := h.big(edge, off); ok {
		return []HistoryEntry{e}
	}
	return nil
}

// eachLineBack calls fn with each line of f that ends at or before end,
// last line first, with the offset it starts at, until fn returns false.
// It reads backward in historyWindow pieces. A line longer than max is
// never held whole: it is passed with no content and edge set to its
// first and last edgeSize bytes, joined by a newline.
func eachLineBack(f io.ReaderAt, end int64, max int, fn func(off int64, line, edge []byte) bool) error {
	buf := make([]byte, historyWindow)
	var carry []byte // the end of the line being assembled
	tooLong := false
	lineEnd := end // where the line being assembled ends
	emit := func(off int64, seg []byte) bool {
		long := tooLong || len(seg)+len(carry) > max
		line := seg
		if !long && len(carry) > 0 {
			line = append(seg[:len(seg):len(seg)], carry...)
		}
		carry, tooLong = nil, false
		if long {
			head := make([]byte, edgeSize)
			k, _ := f.ReadAt(head, off)
			tail := make([]byte, edgeSize)
			j, _ := f.ReadAt(tail, lineEnd-edgeSize)
			return fn(off, nil, append(append(head[:k], '\n'), tail[:j]...))
		}
		if len(line) == 0 {
			return true
		}
		return fn(off, line, nil)
	}
	for pos := end; pos > 0; {
		start := max64(0, pos-historyWindow)
		w := buf[:pos-start]
		if _, err := f.ReadAt(w, start); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		for {
			i := bytes.LastIndexByte(w, '\n')
			if i < 0 {
				break
			}
			if !emit(start+int64(i)+1, w[i+1:]) {
				return nil
			}
			w, lineEnd = w[:i], start+int64(i)
		}
		switch {
		case tooLong:
		case len(w)+len(carry) > max:
			tooLong, carry = true, nil
		default:
			c := make([]byte, len(w)+len(carry))
			copy(c[copy(c, w):], carry)
			carry = c
		}
		pos = start
	}
	if len(carry) > 0 || tooLong {
		emit(0, nil)
	}
	return nil
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// capText cuts s to EntryReadMax bytes on a rune boundary.
func capText(s string) string { return cutBytes(s, EntryReadMax) }

// CapText cuts s to EntryTextMax bytes on a rune boundary: the shown
// text of an entry, after it was redacted.
func CapText(s string) string { return cutBytes(s, EntryTextMax) }

// cutBytes cuts s to at most max bytes on a rune boundary.
func cutBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	i := max
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i]
}

// cutRunes cuts s to n runes.
func cutRunes(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

// toolSummary is "<name> · <arg on one line, cut at summaryRunes>".
func toolSummary(name, arg string) string {
	arg = cutRunes(strings.Join(strings.Fields(arg), " "), summaryRunes)
	if arg == "" {
		return name
	}
	return name + " · " + arg
}

// resultSummary is the first non-empty line of s, cut at summaryRunes.
func resultSummary(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return cutRunes(l, summaryRunes)
		}
	}
	return ""
}

// firstStringField is the first non-empty string member of a JSON
// object, in document order.
func firstStringField(raw []byte) string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return ""
	}
	for dec.More() {
		if _, err := dec.Token(); err != nil {
			return ""
		}
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return ""
		}
		var s string
		if json.Unmarshal(v, &s) == nil && strings.TrimSpace(s) != "" {
			return s
		}
	}
	return ""
}

// stringField is the string member key of a JSON object, or "".
func stringField(raw []byte, key string) string {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return ""
	}
	var s string
	_ = json.Unmarshal(obj[key], &s)
	return s
}

func textEntry(role string, at time.Time, off int64, t string) HistoryEntry {
	return HistoryEntry{Role: role, Kind: "text", At: at, Text: capText(t), Off: off}
}

func toolUse(at time.Time, off int64, text, summary string) HistoryEntry {
	return HistoryEntry{Role: "assistant", Kind: "tool_use", At: at, Text: capText(text), Summary: summary, Off: off}
}

func toolResult(at time.Time, off int64, text string) HistoryEntry {
	return HistoryEntry{Role: "tool", Kind: "tool_result", At: at, Text: capText(text), Summary: resultSummary(text), Off: off}
}

// claudeToolArg names the main argument of Claude Code's known tools.
var claudeToolArg = map[string]string{"Bash": "command", "Read": "file_path", "Write": "file_path",
	"Edit": "file_path", "Grep": "pattern", "Glob": "pattern", "WebFetch": "url"}

type claudePart struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Name    string          `json:"name"`
	Input   json.RawMessage `json:"input"`
	Content json.RawMessage `json:"content"`
}

// claudeEntries decodes one Claude Code line (the claudeLine shape):
// text parts as text (tool-injected wrappers skipped, as Parse does),
// tool_use and tool_result parts as tool entries; thinking and images
// are left out. A compaction's summary, which claude writes as a user
// message, has its own kind.
func claudeEntries(b []byte, off int64) []HistoryEntry {
	var l struct {
		claudeLine
		Compact    bool `json:"isCompactSummary"`
		Attachment struct {
			Type   string          `json:"type"`
			Mode   string          `json:"commandMode"`
			Prompt json.RawMessage `json:"prompt"`
		} `json:"attachment"`
	}
	if json.Unmarshal(b, &l) != nil {
		return nil
	}
	if a := l.Attachment; l.Type == "attachment" && a.Type == "queued_command" && a.Mode == "prompt" {
		// A message the person sent while a turn was running.
		l.Type = "user"
		l.Message, _ = json.Marshal(map[string]any{"role": "user", "content": a.Prompt})
	}
	if (l.Type != "user" && l.Type != "assistant") || l.IsMeta || len(l.Message) == 0 {
		return nil
	}
	var m claudeMessage
	if json.Unmarshal(l.Message, &m) != nil {
		return nil
	}
	role := m.Role
	if role == "" {
		role = l.Type
	}
	at, _ := time.Parse(time.RFC3339Nano, l.Timestamp)
	var out []HistoryEntry
	addText := func(t string) {
		t = strings.TrimSpace(t)
		if t == "" || isToolWrapper(t) {
			return
		}
		if k := len(out) - 1; k >= 0 && out[k].Kind == "text" {
			out[k].Text = capText(out[k].Text + "\n" + t)
			return
		}
		out = append(out, textEntry(role, at, off, t))
	}
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		addText(s)
		if l.Compact && len(out) == 1 {
			out[0].Kind = "compact"
		}
		return out
	}
	var parts []claudePart
	if json.Unmarshal(m.Content, &parts) != nil {
		return nil
	}
	for _, p := range parts {
		switch p.Type {
		case "text":
			addText(p.Text)
		case "tool_use":
			arg := ""
			if key := claudeToolArg[p.Name]; key != "" {
				arg = stringField(p.Input, key)
			}
			if arg == "" {
				arg = firstStringField(p.Input)
			}
			out = append(out, toolUse(at, off, string(p.Input), toolSummary(p.Name, arg)))
		case "tool_result":
			out = append(out, toolResult(at, off, strings.TrimSpace(claudeText(p.Content))))
		}
	}
	return out
}

var headToolResult = regexp.MustCompile(`"type":"tool_result"`)

func claudeBig(head []byte, off int64) (HistoryEntry, bool) {
	m := headType.FindSubmatch(head)
	if m == nil {
		return HistoryEntry{}, false
	}
	role := string(m[1])
	if headToolResult.Match(head) {
		role = "tool"
	}
	return textEntry(role, headAt(head), off, tooLargeText), true
}

func headAt(head []byte) time.Time {
	var at time.Time
	if m := headTime.FindSubmatch(head); m != nil {
		at, _ = time.Parse(time.RFC3339Nano, string(m[1]))
	}
	return at
}

// codexHistItem is a response item with the tool call fields Parse does
// not read.
type codexHistItem struct {
	codexPayload
	Name      string          `json:"name"`
	Arguments string          `json:"arguments"`
	Input     string          `json:"input"`
	Output    json.RawMessage `json:"output"`
	Action    struct {
		Command []string `json:"command"`
	} `json:"action"`
}

// codexEntries decodes one Codex rollout line (the codexLine shape, or a
// first-layout item): user and assistant messages as text (injected
// context skipped, as Parse does), tool calls and their output as tool
// entries. Reasoning and the event_msg copies are left out.
func codexEntries(b []byte, off int64) []HistoryEntry {
	var l codexLine
	if json.Unmarshal(b, &l) != nil {
		return nil
	}
	raw := l.Payload
	if l.Type != "response_item" {
		if !codexItems[l.Type] {
			return nil
		}
		raw = b
	}
	var it codexHistItem
	if json.Unmarshal(raw, &it) != nil {
		return nil
	}
	at, _ := time.Parse(time.RFC3339Nano, l.Timestamp)
	switch it.Type {
	case "message":
		if it.Role != "user" && it.Role != "assistant" {
			return nil
		}
		if t := strings.TrimSpace(codexText(it.Content, it.Role == "user")); t != "" {
			return []HistoryEntry{textEntry(it.Role, at, off, t)}
		}
	case "function_call":
		return []HistoryEntry{toolUse(at, off, it.Arguments, codexCallSummary(it.Name, it.Arguments))}
	case "custom_tool_call":
		return []HistoryEntry{toolUse(at, off, it.Input, toolSummary(it.Name, it.Input))}
	case "local_shell_call":
		cmd := strings.Join(it.Action.Command, " ")
		return []HistoryEntry{toolUse(at, off, cmd, toolSummary("shell", cmd))}
	case "function_call_output", "custom_tool_call_output":
		return []HistoryEntry{toolResult(at, off, strings.TrimSpace(codexOutput(it.Output)))}
	}
	return nil
}

// codexCallSummary: shell and exec_command show their command joined
// with spaces, any other tool its first string argument.
func codexCallSummary(name, args string) string {
	if name == "shell" || name == "exec_command" {
		var obj map[string]json.RawMessage
		if json.Unmarshal([]byte(args), &obj) == nil {
			for _, k := range []string{"command", "cmd"} {
				var s string
				var list []string
				if json.Unmarshal(obj[k], &s) == nil && s != "" {
					return toolSummary(name, s)
				}
				if json.Unmarshal(obj[k], &list) == nil && len(list) > 0 {
					return toolSummary(name, strings.Join(list, " "))
				}
			}
		}
	}
	return toolSummary(name, firstStringField([]byte(args)))
}

// codexOutput is the text of a tool output: a string (older Codex wraps
// it as {"output": ...}) or a list of text parts.
func codexOutput(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		var wrapped struct {
			Output *string `json:"output"`
		}
		if strings.HasPrefix(s, "{") && json.Unmarshal([]byte(s), &wrapped) == nil && wrapped.Output != nil {
			return *wrapped.Output
		}
		return s
	}
	return codexText(raw, false)
}

var (
	codexHeadItem = regexp.MustCompile(`"payload":\{"type":"(message|function_call|function_call_output|custom_tool_call|custom_tool_call_output|local_shell_call)"`)
	codexHeadRole = regexp.MustCompile(`"role":"(user|assistant)"`)
)

func codexBig(head []byte, off int64) (HistoryEntry, bool) {
	m := codexHeadItem.FindSubmatch(head)
	if m == nil {
		return HistoryEntry{}, false
	}
	role := "assistant"
	switch t := string(m[1]); {
	case strings.HasSuffix(t, "_output"):
		role = "tool"
	case t == "message":
		r := codexHeadRole.FindSubmatch(head)
		if r == nil {
			return HistoryEntry{}, false
		}
		role = string(r[1])
	}
	return textEntry(role, headAt(head), off, tooLargeText), true
}
