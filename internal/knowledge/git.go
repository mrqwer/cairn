package knowledge

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/mrqwer/cairn/internal/execx"
)

// Git runs read-only git commands: no pager, no prompts, no optional locks
// (so a status never rewrites the index), no fsmonitor hook, a minimal
// environment and a bounded runtime. Callers pass only read commands.
type Git struct {
	// Timeout per call; 0 means 10 s.
	Timeout time.Duration
	// hook observes every call's args (tests only).
	hook func(args []string)
}

// envKeep lists the inherited variables a read-only git needs. Every other
// GIT_* variable (GIT_DIR, GIT_INDEX_FILE, GIT_PAGER, ...) is dropped.
func keepEnv(kv string) bool {
	k, _, _ := strings.Cut(kv, "=")
	switch k {
	case "PATH", "HOME", "LANG", "TMPDIR", "USER", "LOGNAME",
		"GIT_CONFIG_GLOBAL", "GIT_CONFIG_NOSYSTEM":
		return true
	}
	return strings.HasPrefix(k, "XDG_") || strings.HasPrefix(k, "LC_")
}

func (g Git) env() []string {
	var env []string
	for _, kv := range os.Environ() {
		if keepEnv(kv) {
			env = append(env, kv)
		}
	}
	return append(env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat", "GIT_ASKPASS=true")
}

// Run runs `git --no-pager -C dir args...` and returns its output. A failure
// carries git's message.
func (g Git) Run(ctx context.Context, dir string, stdin []byte, args ...string) ([]byte, error) {
	if g.hook != nil {
		g.hook(args)
	}
	to := g.Timeout
	if to <= 0 {
		to = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, to)
	defer cancel()
	r := execx.OSRunner{Env: g.env()}
	if stdin != nil {
		r.Stdin = bytes.NewReader(stdin)
	}
	full := append([]string{"--no-pager", "-c", "core.fsmonitor=false", "-C", dir}, args...)
	out, err := r.Run(ctx, "git", full...)
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		if msg == "" {
			return out, fmt.Errorf("git %s: %w", args[0], err)
		}
		return out, fmt.Errorf("git %s: %w: %s", args[0], err, msg)
	}
	return out, nil
}
