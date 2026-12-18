package workspace

import (
	"context"
	"strings"

	"github.com/mrqwer/cairn/v4/internal/execx"
)

// SessionEnvVars are the graphical session variables a tmux server started
// before the desktop session lacks (clipboard tools such as wl-copy need
// them); cairn copies them into the server's global environment.
var SessionEnvVars = []string{"WAYLAND_DISPLAY", "DISPLAY", "XDG_SESSION_TYPE", "XDG_CURRENT_DESKTOP", "HYPRLAND_INSTANCE_SIGNATURE"}

// SessionEnv returns the SessionEnvVars that are set (non-empty) in the
// systemd user manager's environment, where the desktop session imports
// them; when systemctl cannot answer, from lookup (the process). A value
// systemd prints quoted ($'...', special characters) is left out.
func SessionEnv(ctx context.Context, r execx.Runner, lookup func(string) (string, bool)) map[string]string {
	out := map[string]string{}
	b, err := r.Run(ctx, "systemctl", "--user", "show-environment")
	if err != nil {
		for _, k := range SessionEnvVars {
			if v, ok := lookup(k); ok && v != "" {
				out[k] = v
			}
		}
		return out
	}
	want := map[string]bool{}
	for _, k := range SessionEnvVars {
		want[k] = true
	}
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if ok && want[k] && v != "" && !strings.HasPrefix(v, "$'") {
			out[k] = v
		}
	}
	return out
}
