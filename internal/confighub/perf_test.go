package confighub_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/testtool"
	"github.com/mrqwer/cairn/v3/internal/confighub"
)

// Spec 15 targets: status over 200 items x 3 tools < 300 ms, a no-op apply
// < 500 ms. Timed only with CAIRN_PERF=1 and never under -race; the
// numbers are logged.
func needPerf(t *testing.T) {
	t.Helper()
	if os.Getenv("CAIRN_PERF") != "1" {
		t.Skip("set CAIRN_PERF=1 to run timed tests")
	}
	if raceEnabled {
		t.Skip("timed tests do not run under -race")
	}
}

// largeHub writes n skills rendered into claude, codex and agy (n x 3
// renderings), applies them once and returns the rig.
func largeHub(t *testing.T, n int) *rig {
	t.Helper()
	r := newRig(t)
	var hub strings.Builder
	hub.WriteString("version = 1\n")
	files := map[string]string{}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("s%03d", i)
		fmt.Fprintf(&hub, "[skill.%s]\ntools = [\"claude\", \"codex\", \"agy\"]\n", id)
		files["skills/"+id+"/SKILL.md"] = "---\nname: " + id + "\ndescription: skill " + id + "\n---\n" + strings.Repeat("Body line.\n", 40)
	}
	r.hub(hub.String(), files)
	res, err := r.apply(confighub.Filter{}, nil)
	if err != nil || len(res.Skipped) != 0 {
		t.Fatalf("first apply: %v skipped %d", err, len(res.Skipped))
	}
	return r
}

// best runs f three times and returns the shortest duration.
func best(f func()) time.Duration {
	var min time.Duration
	for i := 0; i < 3; i++ {
		start := time.Now()
		f()
		if d := time.Since(start); i == 0 || d < min {
			min = d
		}
	}
	return min
}

func TestPerfStatus200x3(t *testing.T) {
	needPerf(t)
	r := largeHub(t, 200)
	var steps int
	d := best(func() {
		h, ps := confighub.Load(r.loadedEnv())
		if len(ps) != 0 {
			t.Fatalf("problems: %s", problems(ps))
		}
		p, err := confighub.BuildPlan(context.Background(), h, confighub.Filter{})
		if err != nil {
			t.Fatal(err)
		}
		rep := p.Report(false)
		steps = 0
		for _, it := range rep.Items {
			for _, rd := range it.Renderings {
				steps++
				if rd.State != confighub.StateInSync {
					t.Fatalf("%s@%s: %s", it.ID, rd.Tool, rd.State)
				}
			}
		}
	})
	t.Logf("PERF status %d renderings: %s (limit 300ms)", steps, d.Round(time.Millisecond))
	if steps != 600 {
		t.Fatalf("%d renderings, want 600", steps)
	}
	if d > 300*time.Millisecond {
		t.Errorf("status took %s, limit 300ms", d)
	}
}

func TestPerfNoopApply(t *testing.T) {
	needPerf(t)
	r := largeHub(t, 200)
	before := len(r.events())
	d := best(func() {
		if _, err := r.apply(confighub.Filter{}, nil); !errors.Is(err, confighub.ErrUnchanged) {
			t.Fatalf("no-op apply: %v", err)
		}
	})
	t.Logf("PERF no-op apply 600 renderings: %s (limit 500ms)", d.Round(time.Millisecond))
	if len(r.events()) != before {
		t.Fatal("a no-op apply recorded an event")
	}
	if d > 500*time.Millisecond {
		t.Errorf("no-op apply took %s, limit 500ms", d)
	}
}

// Spec 15: status, diff, drift and an unaccepted adopt start no tool
// process. Every tool cairn could start (claude, codex, agy and the tmux
// and nvim output checkers) is a logging fake on the lookup path and the
// probe runner counts; with native, executable and snippet items pending
// none of them may run. Not timed: always runs.
func TestPerfReadersStartNoProcess(t *testing.T) {
	r := nativeRig(t)
	runs := 0
	r.e.Runner = countRunner{&runs} // adopt_test.go
	fakes := []string{"claude", "codex", "agy", "tmux", "nvim"}
	for _, f := range fakes[1:] {
		testtool.WriteNative(t, r.fh.Bin, f)
	}
	enableTargets(t, r.e, "tmux", "snippet/user")
	for _, d := range []string{"tmux", "nvim"} {
		if err := os.MkdirAll(filepath.Join(r.e.XDG.Config, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	r.fakeSetup()
	r.put(".claude/CLAUDE.md", "# My notes\n")
	r.hub("version = 1\n"+
		"[mcp.srv]\ntools = [\"claude\", \"codex\", \"agy\"]\ncommand = \"srv\"\nargs = [\"stdio\"]\nenv = { T = { env = \"T\" } }\n"+
		"[mcp.web]\ntools = [\"claude\", \"codex\"]\nurl = \"https://mcp.example.com/mcp\"\n"+
		"[context.base]\ntools = [\"claude\", \"agy\"]\n"+
		"[snippet.tmux.keys]\nfile = \"snippets/keys.conf\"\n"+
		"[snippet.nvim.opts]\nfile = \"snippets/opts.lua\"\n"+
		"[hook.claude.n]\nevent = \"Notification\"\ncommand = [\"notify-send\", \"hi\"]\n",
		map[string]string{"context/base.md": "Base\n", "snippets/keys.conf": "bind r source-file ~/.tmux.conf\n", "snippets/opts.lua": "vim.o.number = true\n"})
	ctx := context.Background()
	for _, trusted := range []bool{false, true} {
		if trusted {
			t.Cleanup(confighub.TrustEverything())
		}
		h, ps := confighub.Load(r.loadedEnv())
		if len(ps) != 0 {
			t.Fatalf("problems: %s", problems(ps))
		}
		p, err := confighub.BuildPlan(ctx, h, confighub.Filter{}) // status and diff
		if err != nil {
			t.Fatal(err)
		}
		_ = p.Report(true)
		if len(p.Steps) == 0 {
			t.Fatal("empty plan")
		}
		if _, err := confighub.Drift(ctx, h); err != nil {
			t.Fatal(err)
		}
		found, _, err := confighub.Scan(ctx, h, confighub.Filter{}) // adopt, nothing accepted
		if err != nil || len(found) == 0 {
			t.Fatalf("scan: %v %d", err, len(found))
		}
	}
	if runs != 0 {
		t.Fatalf("Runner called %d times", runs)
	}
	for _, f := range fakes {
		if calls := testtool.NativeLog(t, r.fh.Bin, f); len(calls) != 0 {
			t.Fatalf("%s ran: %+v", f, calls)
		}
	}
	// Control: the fakes are reachable, apply does start them.
	if _, err := r.apply(confighub.Filter{}, &trustApprover{yes: true}); err != nil {
		t.Logf("apply: %v", err)
	}
	for _, f := range []string{"claude", "tmux", "nvim"} {
		if len(testtool.NativeLog(t, r.fh.Bin, f)) == 0 {
			t.Errorf("control: apply did not start %s; the check above proves nothing for it", f)
		}
	}
}
