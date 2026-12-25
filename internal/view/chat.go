package view

import (
	"errors"
	"fmt"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"github.com/mrqwer/cairn/v4/internal/ui"
)

// Chat page bounds: n is 1..MaxChatMsgs, default DefaultChatMsgs.
const (
	MaxChatMsgs     = 200
	DefaultChatMsgs = 50
)

// ChatMsg is one item of a conversation: a text turn, a tool call or a
// tool result, as safe, redacted text.
type ChatMsg struct {
	Role    string    `json:"role"`
	Kind    string    `json:"kind"`
	At      time.Time `json:"at"`
	Text    string    `json:"text"`
	Summary string    `json:"summary"`
}

// ChatJSON is one page of a conversation's history, oldest first.
type ChatJSON struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Tool    string    `json:"tool"`
	Project string    `json:"project"`
	State   string    `json:"state"`
	Msgs    []ChatMsg `json:"msgs"`
	Prev    int64     `json:"prev"` // pass as before for the older page; 0: none
	Full    bool      `json:"full"` // false: tool without a history reader (text lines only)
}

// ConvChat is the page of up to n (1..MaxChatMsgs) items of c's history
// that start before offset `before` (0: the end), read with a's history
// reader. A tool without one gets the text lines of TranscriptTail
// (Full false, no paging). Text and Summary are made safe and redacted
// the way the transcript tail's lines are.
func ConvChat(e Env, a adapter.Adapter, c conv.Conversation, before int64, n int) (ChatJSON, error) {
	if n < 1 || n > MaxChatMsgs || before < 0 {
		return ChatJSON{}, fmt.Errorf("chat: n 1..%d and before >= 0", MaxChatMsgs)
	}
	state := StateOf(c)
	if c.ArchivedAt != nil {
		state = conv.StateArchived
	}
	out := ChatJSON{ID: ui.SafeLine(c.ID), Name: ui.SafeLine(c.Name), Tool: ui.SafeLine(c.Tool),
		Project: ui.SafeLine(c.Project), State: ui.SafeLine(state), Msgs: []ChatMsg{}}
	hr, ok := index.HistoryFor(a.History.Parser)
	if !ok {
		t, err := TranscriptTail(e, a, c, n)
		if err != nil {
			return out, err
		}
		for _, l := range t.Lines {
			out.Msgs = append(out.Msgs, ChatMsg{Role: l.Role, Kind: "text", At: l.At, Text: l.Text})
		}
		return out, nil
	}
	out.Full = true
	path, err := LocateTranscript(e, a, c)
	if err != nil {
		return out, nil // no transcript yet: an empty page
	}
	f, err := openTranscript(path) // a regular file, never through a symlink
	if errors.Is(err, errNoTranscript) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	_ = f.Close()
	msgs, prev, err := ChatPage(hr, path, a.History.SecretFields, before, n)
	if err != nil {
		return out, err
	}
	out.Msgs, out.Prev = append(out.Msgs, msgs...), prev
	return out, nil
}

// ChatPage is the page of up to n items of the transcript at path that
// start before offset before (0: the end), read with hr: every text made
// safe and redacted (secretFields: the adapter's extra secret keys), then
// cut. prev is the older page's offset (0: none).
func ChatPage(hr index.HistoryReader, path string, secretFields []string, before int64, n int) ([]ChatMsg, int64, error) {
	es, prev, err := hr.Page(path, before, n)
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %s", ui.SafeLine(path), ui.SafeLine(err.Error()))
	}
	out := make([]ChatMsg, 0, len(es))
	for _, x := range es {
		out = append(out, ChatMsg{Role: ui.SafeLine(x.Role), Kind: ui.SafeLine(x.Kind), At: x.At,
			// Redacted first, then cut (ruling L): a secret across the cut is
			// masked whole.
			Text:    index.CapText(index.RedactFields(ui.SafeText(x.Text), secretFields)),
			Summary: ui.SafeLine(index.RedactFields(ui.SafeLine(x.Summary), secretFields))})
	}
	return out, prev, nil
}
