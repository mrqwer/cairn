package viewtest

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Tmux is a fake tmux client: Snap, or Err. It counts its snapshots.
type Tmux struct {
	Snap  tmux.Snapshot
	Err   error
	snaps atomic.Int64
}

func (f *Tmux) Snapshot(context.Context) (tmux.Snapshot, error) {
	f.snaps.Add(1)
	return f.Snap, f.Err
}

// Snapshots is how often Snapshot was called.
func (f *Tmux) Snapshots() int { return int(f.snaps.Load()) }

// PaneIdle reports every pane idle.
func (f *Tmux) PaneIdle(int) (bool, error) { return true, nil }

// FailRunner is an execx.Runner that fails the test when any process
// would start.
type FailRunner struct{ T testing.TB }

func (r FailRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	r.T.Errorf("a process was started: %s %s", name, strings.Join(args, " "))
	return nil, errors.New("no process may start here")
}

// Home is a temp home: HOME and every XDG dir point into it (t.Setenv),
// TMUX and the tool homes are unset, and Env reads it with a fake tmux
// (Tmux), no tool on PATH and runners (ccusage, git) that fail the test.
type Home struct {
	T    testing.TB
	Dir  string
	Env  view.Env
	Tmux *Tmux
}

// Unset are the variables a test must not inherit.
var Unset = []string{"TMUX", "TMUX_PANE", "CAIRN_TMUX_SOCKET", "CAIRN_ORIGIN", "CLAUDE_CONFIG_DIR", "CODEX_HOME"}

// NewHome makes a Home for t (which then cannot run in parallel).
func NewHome(t *testing.T) *Home {
	t.Helper()
	d := t.TempDir()
	t.Setenv("HOME", d)
	for k, v := range map[string]string{"XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "XDG_DATA_HOME": "data",
		"XDG_CACHE_HOME": "cache", "XDG_RUNTIME_DIR": "run"} {
		p := filepath.Join(d, v)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(k, p)
	}
	for _, k := range Unset {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	h := &Home{T: t, Dir: d, Tmux: &Tmux{}}
	notFound := func(string) (string, error) { return "", exec.ErrNotFound }
	h.Env = view.Env{
		Dirs:          dirs,
		Root:          fsx.Root{Dir: "/"},
		Getenv:        os.Getenv,
		NewTmux:       func(string) (view.Tmux, error) { return h.Tmux, nil },
		UsageRunner:   FailRunner{T: t},
		UsageLookPath: notFound,
		HubLookPath:   notFound,
		GitRunner:     FailRunner{T: t},
		Now:           func() time.Time { return time.Date(2026, 12, 9, 12, 4, 31, 0, time.UTC) },
		Doctor: func(context.Context, string) ([]doctor.Result, error) {
			t.Error("doctor probes ran")
			return nil, errors.New("no probe may run here")
		},
		HostPlan: func(context.Context) (view.HostPlanJSON, error) { return view.HostPlanJSON{}, nil },
		Settings: func() ([]view.SettingJSON, error) {
			cfg, prov, err := config.Load(fsx.Root{Dir: "/"}, dirs, os.Getenv)
			if err != nil {
				return nil, err
			}
			return view.Settings(cfg, prov), nil
		},
	}
	return h
}

// Source is the real Source over the home.
func (h *Home) Source() view.Source { return view.NewSource(h.Env) }

// WriteFile writes content at path (absolute, or relative to the home).
func (h *Home) WriteFile(path, content string) {
	h.T.Helper()
	if !filepath.IsAbs(path) {
		path = filepath.Join(h.Dir, path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		h.T.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		h.T.Fatal(err)
	}
}

// AddProject writes p's project file.
func (h *Home) AddProject(p workspace.Project) {
	h.T.Helper()
	b, err := workspace.Marshal(p)
	if err != nil {
		h.T.Fatal(err)
	}
	h.WriteFile(filepath.Join(h.Env.Dirs.Config, "projects", p.ID+".toml"), string(b))
}

// PutConv writes conversation record c.
func (h *Home) PutConv(c conv.Conversation) {
	h.T.Helper()
	if err := view.AgentStore(h.Env.Dirs, h.Env.Root).Put(c); err != nil {
		h.T.Fatal(err)
	}
}

// PutTask writes task tk.
func (h *Home) PutTask(tk task.Task) {
	h.T.Helper()
	b, err := tk.Encode()
	if err != nil {
		h.T.Fatal(err)
	}
	h.WriteFile(task.Path(h.Env.Dirs, tk.ID), string(b))
}

// AddNote writes a note at rel below the default knowledge root.
func (h *Home) AddNote(rel, content string) {
	h.T.Helper()
	h.WriteFile(filepath.Join(h.Env.Dirs.Data, "knowledge", rel), content)
}
