package view

import (
	"errors"
	"fmt"

	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"github.com/mrqwer/cairn/v4/internal/ui"
)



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

