package view

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// KeyAllow is every tmux key name the phone's key row (and cairn agent
// keys) may send to a conversation's pane. The web and the CLI both
// refuse anything else before tmux runs.
var KeyAllow = []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "Enter", "Escape", "Up", "Down", "Tab", "BTab", "C-c"}

// PaneKeyOK reports whether k is exactly one of KeyAllow.
func PaneKeyOK(k string) bool { return slices.Contains(KeyAllow, k) }

// ScreenLines is how many lines of the pane GET /ui/screen shows.
const ScreenLines = 60

// ScreenJSON is a conversation's pane as text; Live false: no live pane.
type ScreenJSON struct {
	Text string `json:"text"`
	Live bool   `json:"live"`
}

// ScreenText is the last ScreenLines lines of a pane capture, without
// trailing blank lines, safe to show and redacted.
func ScreenText(raw string) string {
	s := index.Redact(ui.SafeText(raw))
	ls := strings.Split(strings.TrimRight(s, " \t\r\n"), "\n")
	if len(ls) > ScreenLines {
		ls = ls[len(ls)-ScreenLines:]
	}
	return strings.Join(ls, "\n")
}

// paneCapturer is a Tmux that can read a pane (tmux.Client does).
type paneCapturer interface {
	CapturePane(ctx context.Context, paneID string, start int) (string, error)
}

func (s realSource) Screen(ctx context.Context, convID string) (ScreenJSON, error) {
	if _, ok, err := AgentStore(s.e.Dirs, s.e.Root).Get(convID); err != nil || !ok {
		if err == nil {
			err = fmt.Errorf("no conversation %s", Safe(convID))
		}
		return ScreenJSON{}, err
	}
	t, snap, err := s.snapshot(ctx)
	if err != nil {
		return ScreenJSON{}, err
	}
	cp, ok := t.(paneCapturer)
	if !ok {
		return ScreenJSON{}, ErrTmuxUnavailable
	}
	for _, se := range snap.Sessions {
		for _, w := range se.Windows {
			for _, p := range w.Panes {
				if p.Agent != convID || p.Dead {
					continue
				}
				raw, err := cp.CapturePane(ctx, p.ID, -ScreenLines)
				if err != nil {
					return ScreenJSON{}, err
				}
				return ScreenJSON{Text: ScreenText(raw), Live: true}, nil
			}
		}
	}
	return ScreenJSON{}, nil
}
