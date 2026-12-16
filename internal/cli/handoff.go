package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// handoffClient is the part of the tmux client a command without a
// terminal uses to reach the owner's tmux.
type handoffClient interface {
	LastClient(ctx context.Context) (name, sessionID string, err error)
	SwitchClient(ctx context.Context, name, sessionID string) error
	OpenWindow(ctx context.Context, sessionID, name, dir string, env, argv []string) error
}

// handoffTmux is the tmux client of socket for a handoff (tests swap it).
var handoffTmux = func(socket string) handoffClient { return tmux.NewClient(socket) }

// handoffWindow runs argv, which needs a terminal, in a new tmux window
// named name in the session the owner's client shows (the client used
// last on socket's server): the way a command started by cairn web, which
// has no terminal, reaches the owner. It prints where; ok is false when no
// client is attached (the caller says what to run instead).
func handoffWindow(cmd *cobra.Command, socket, name, dir string, env, argv []string) (bool, error) {
	c := handoffTmux(socket)
	ctx := ctxOf(cmd)
	client, sid, err := c.LastClient(ctx)
	if errors.Is(err, tmux.ErrNoClient) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := c.OpenWindow(ctx, sid, name, dir, env, argv); err != nil {
		return false, err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "opened in tmux window %q of client %s\n", name, ui.SafeLine(client))
	return true, err
}

// noTerminal reports whether this process has no terminal and is not
// inside tmux: a cairn web job.
func noTerminal() bool {
	return os.Getenv("TMUX") == "" && !attachTTY()
}

// openNote is cairn open <project> --note: the project's DevLog note in
// the editor, in a tmux popup inside tmux, here on a terminal, else in a
// new window of the owner's tmux client; without one it prints the path.
func openNote(cmd *cobra.Command, id string) error {
	ws, err := loadWorkspace()
	if err != nil {
		return err
	}
	p, err := ws.RequireProject(id)
	if err != nil {
		return err
	}
	env, err := baseEnv()
	if err != nil {
		return err
	}
	path := env.NotePath(p)
	if path == "" {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "no DevLog note for %s: set note = \"~/DevLog/25_Projects/<Name>.md\" in its project file "+
			"(cairn project edit %s) or devlog_note in ~/DevLog/99_System/system/project_registry.json\n", id, id)
		return &ExitError{Code: 1}
	}
	argv := append(editorArgv(), path)
	switch {
	case os.Getenv("TMUX") != "":
		return runEditor([]string{"tmux", "display-popup", "-E", "-w", "90%", "-h", "85%", shellLine(argv)})
	case attachTTY():
		return runEditor(argv)
	}
	ok, err := handoffWindow(cmd, socketName(cmd), "note "+id, filepath.Dir(path), nil, argv)
	if err != nil || ok {
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "note: %s\nno tmux client is attached; open it with: %s\n", ui.SafeLine(path), ui.SafeLine(shellLine(argv)))
	return err
}

// shellLine is argv as one POSIX shell line, each word single-quoted
// when it needs it.
func shellLine(argv []string) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		if a != "" && !strings.ContainsFunc(a, func(r rune) bool { return !strings.ContainsRune(shellSafe, r) }) {
			out[i] = a
			continue
		}
		out[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(out, " ")
}

// shellSafe are the characters a word may hold unquoted.
const shellSafe = "/.-_%=:+,0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"
