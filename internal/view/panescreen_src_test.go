package view_test

import (
	"context"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
)

type capTmux struct {
	*viewtest.Tmux
	text string
}

func (c capTmux) CapturePane(context.Context, string, int) (string, error) { return c.text, nil }

// TestSourceScreen: the pane of a conversation is read and redacted; a
// conversation without a live pane is live:false; an unknown one errors.
func TestSourceScreen(t *testing.T) {
	h := viewtest.NewHome(t)
	h.PutConv(conv.Conversation{ID: "01C1", Tool: "claude", Name: "c", State: conv.StateWorking})
	h.PutConv(conv.Conversation{ID: "01C2", Tool: "claude", Name: "d", State: conv.StateWorking})
	key := "sk-ant-api03-" + strings.Repeat("Ab1_", 10)
	h.Tmux.Snap = tmux.Snapshot{Sessions: []tmux.Session{{ID: "$1", Windows: []tmux.Window{{Panes: []tmux.Pane{
		{ID: "%1", Agent: "01C1"}, {ID: "%2", Agent: "01C2", Dead: true}}}}}}}
	h.Env.NewTmux = func(string) (view.Tmux, error) { return capTmux{h.Tmux, "hi " + key + "\n\n"}, nil }
	src := h.Source()
	got, err := src.Screen(context.Background(), "01C1")
	if err != nil || !got.Live || strings.Contains(got.Text, key) || !strings.HasPrefix(got.Text, "hi [redacted]") {
		t.Fatalf("%+v %v", got, err)
	}
	if got, err := src.Screen(context.Background(), "01C2"); err != nil || got.Live || got.Text != "" {
		t.Fatalf("dead pane: %+v %v", got, err)
	}
	if _, err := src.Screen(context.Background(), "01ZZ"); err == nil {
		t.Fatal("unknown conversation")
	}
}
