package cli

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/tmux"
)

// TestAdoptCaptureDashSessionAfterDoubleDash: a session name that starts
// with "-" is passed after "--" (as the UI's actions do) and is then a
// session name, never a flag.
func TestAdoptCaptureDashSessionAfterDoubleDash(t *testing.T) {
	_, fd := wsTestEnv(t)
	fd.live = liveSnapshot()
	for _, args := range [][]string{{"adopt", "--", "-rf"}, {"capture", "--", "-rf"}, {"adopt", "--", "--write"}, {"capture", "--", "--write"}} {
		_, _, err := runSplit(t, args...)
		if err == nil || !strings.Contains(err.Error(), "no tmux session") {
			t.Fatalf("%v: err %v, want the session looked up", args, err)
		}
	}
	// A live session named "-x" is captured by name.
	fd.live.Sessions = append(fd.live.Sessions, tmux.Session{ID: "$9", Name: "-x",
		Windows: []tmux.Window{{ID: "@9", Name: "main", W: 200, H: 50, Panes: []tmux.Pane{{ID: "%9", PID: 109, W: 200, H: 50, Cwd: "/home/u/x", Cmd: "zsh"}}}}})
	out, _, err := runSplit(t, "capture", "--", "-x")
	if err != nil || !strings.Contains(out, `tmux session "-x"`) {
		t.Fatalf("capture -- -x: %v\n%s", err, out)
	}
	if m := fd.mutations(); len(m) != 0 {
		t.Fatalf("tmux changed: %v", m)
	}
}
