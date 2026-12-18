package tmux

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v4/internal/execx"
)

// SessionAttached reports whether the session of pane paneID ("%n") has at
// least one client attached (control-mode clients count).
func (c Client) SessionAttached(ctx context.Context, paneID string) (bool, error) {
	if !strings.HasPrefix(paneID, "%") {
		return false, fmt.Errorf("tmux: %q is not a pane id", paneID)
	}
	out, err := c.output(ctx, "display-message", "-p", "-t", paneID, "#{session_attached}")
	if err != nil {
		return false, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return false, fmt.Errorf("tmux display-message: unexpected session_attached %q", strings.TrimSpace(out))
	}
	return n > 0, nil
}

// SelectPane makes pane paneID ("%n") the active pane of its window and that
// window the current one of its session.
func (c Client) SelectPane(ctx context.Context, paneID string) error {
	if !strings.HasPrefix(paneID, "%") {
		return fmt.Errorf("tmux: %q is not a pane id", paneID)
	}
	if err := c.run(ctx, "select-window", "-t", paneID); err != nil {
		return err
	}
	return c.run(ctx, "select-pane", "-t", paneID)
}

// AgentOption is the pane option holding an agent pane's conversation id.
const AgentOption = "@cairn_agent"

// ValidAgentID reports whether s is a usable conversation id marker
// ([A-Za-z0-9][A-Za-z0-9_-]{0,62}).
func ValidAgentID(s string) bool {
	if s == "" || len(s) > 63 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || (i > 0 && (c == '_' || c == '-'))
		if !ok {
			return false
		}
	}
	return true
}

// agentMarker keeps only a valid @cairn_agent value.
func agentMarker(v string) string {
	if ValidAgentID(v) {
		return v
	}
	return ""
}

// CapturePane returns the text of pane paneID ("%n") from line start
// (negative: scrollback) to the end, wrapped lines joined (capture-pane
// -p -J), without escape sequences.
func (c Client) CapturePane(ctx context.Context, paneID string, start int) (string, error) {
	if !strings.HasPrefix(paneID, "%") {
		return "", fmt.Errorf("tmux: %q is not a pane id", paneID)
	}
	return c.output(ctx, "capture-pane", "-p", "-J", "-t", paneID, "-S", strconv.Itoa(start))
}

// SendKeys sends tmux key names (Enter, Escape, 1) to pane paneID in one
// tmux command.
func (c Client) SendKeys(ctx context.Context, paneID string, keys ...string) error {
	if !strings.HasPrefix(paneID, "%") || len(keys) == 0 {
		return fmt.Errorf("tmux: send-keys to %q: no pane id or keys", paneID)
	}
	return c.run(ctx, append([]string{"send-keys", "-t", paneID}, keys...)...)
}

// SendLine types text literally into pane paneID and then presses Enter,
// both in one tmux invocation (so nothing else reaches the server between
// them).
func (c Client) SendLine(ctx context.Context, paneID, text string) error {
	if !strings.HasPrefix(paneID, "%") {
		return fmt.Errorf("tmux: %q is not a pane id", paneID)
	}
	return c.run(ctx, "send-keys", "-t", paneID, "-l", "--", escSemi(text), ";", "send-keys", "-t", paneID, "Enter")
}

// pasteSettle is the pause between the paste and the Enter: a TUI that
// is still taking a large paste in reads an Enter sent with it as part of
// the text, and the prompt is not submitted.
var pasteSettle = 200 * time.Millisecond

// PasteText pastes text into pane paneID and presses Enter: load-buffer
// reads the text from stdin into a buffer of its own name and
// paste-buffer -p pastes it (bracketed when the program asked for it, so
// a newline inside does not submit) and deletes it, in one tmux
// invocation; after pasteSettle (cut short by ctx, then no Enter) a
// send-keys presses Enter. The caller holds the pane's guard lock across
// the whole call. Trailing newlines are dropped first, so one Enter
// submits. Only a real tmux (an OSRunner) can take stdin.
func (c Client) PasteText(ctx context.Context, paneID, text string) error {
	if !strings.HasPrefix(paneID, "%") {
		return fmt.Errorf("tmux: %q is not a pane id", paneID)
	}
	text = strings.TrimRight(text, "\n")
	if text == "" {
		return errors.New("tmux: nothing to paste")
	}
	r, ok := c.runner().(execx.OSRunner)
	if !ok {
		return errors.New("tmux: pasting needs the real tmux")
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	buf := "cairn-paste-" + hex.EncodeToString(nonce[:])
	r.Stdin = strings.NewReader(text)
	in := Client{R: r, Socket: c.Socket, SocketFile: c.SocketFile}
	err := in.run(ctx, "load-buffer", "-b", buf, "-", ";",
		"paste-buffer", "-p", "-d", "-b", buf, "-t", paneID)
	if err != nil {
		// paste-buffer -d deletes the buffer only once it pasted.
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = c.run(dctx, "delete-buffer", "-b", buf)
		return err
	}
	t := time.NewTimer(pasteSettle)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("tmux: pasted, Enter not sent: %w", ctx.Err())
	case <-t.C:
	}
	return c.run(ctx, "send-keys", "-t", paneID, "Enter")
}
