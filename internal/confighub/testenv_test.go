package confighub_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// fakeHome is a temporary HOME with the tool directories every descriptor
// points at. Its Env reads variables from a private map, never from the
// process environment, and the cleanup fails the test when a resolved path
// leaves the temporary directory.
type fakeHome struct {
	Root, Home, Bin string

	mu   sync.Mutex
	vars map[string]string
	abs  []string
}

// newFakeHome sets HOME and every XDG variable to paths below t.TempDir,
// clears CLAUDE_CONFIG_DIR and CODEX_HOME, and returns an Env over them.
func newFakeHome(t *testing.T) (confighub.Env, *fakeHome) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fh := &fakeHome{Root: root, Home: filepath.Join(root, "home"), Bin: filepath.Join(root, "bin"), vars: map[string]string{}}
	for k, v := range map[string]string{
		"HOME": fh.Home, "XDG_CONFIG_HOME": filepath.Join(root, "cfg"),
		"XDG_STATE_HOME": filepath.Join(root, "state"), "XDG_DATA_HOME": filepath.Join(root, "data"),
		"XDG_CACHE_HOME": filepath.Join(root, "cache"), "XDG_RUNTIME_DIR": filepath.Join(root, "run"),
	} {
		t.Setenv(k, v)
		fh.vars[k] = v
	}
	for _, k := range []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
	for _, d := range []string{".claude", ".codex", ".gemini/config", ".gemini/antigravity-cli"} {
		if err := os.MkdirAll(filepath.Join(fh.Home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(fh.Bin, 0o755); err != nil {
		t.Fatal(err)
	}
	dirs, err := xdg.Resolve(fh.getenv)
	if err != nil {
		t.Fatal(err)
	}
	e := confighub.Env{
		XDG:    dirs,
		Getenv: fh.getenv,
		LookPath: func(name string) (string, error) {
			p := filepath.Join(fh.Bin, filepath.Base(name))
			if st, err := os.Stat(p); err == nil && st.Mode()&0o111 != 0 && !st.IsDir() {
				return p, nil
			}
			return "", exec.ErrNotFound
		},
		Now: time.Now,
	}.WithMemo()
	t.Cleanup(func() {
		for _, v := range fh.violations() {
			t.Errorf("resolved path escapes the fake home: %s", v)
		}
	})
	return e, fh
}

func (fh *fakeHome) getenv(k string) string {
	fh.mu.Lock()
	defer fh.mu.Unlock()
	return fh.vars[k]
}

// setenv sets a variable in the fake environment only.
func (fh *fakeHome) setenv(k, v string) {
	fh.mu.Lock()
	defer fh.mu.Unlock()
	fh.vars[k] = v
}

// mustInside fails when any path is not inside the temporary directory.
func (fh *fakeHome) mustInside(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if !fh.inside(p) {
			t.Errorf("%s is outside %s", p, fh.Root)
		}
	}
}

func (fh *fakeHome) inside(p string) bool {
	r, err := filepath.Rel(fh.Root, filepath.Clean(p))
	return err == nil && r != ".." && !strings.HasPrefix(r, "../")
}

// record remembers a produced path for the cleanup check.
func (fh *fakeHome) record(abs string) {
	fh.mu.Lock()
	defer fh.mu.Unlock()
	fh.abs = append(fh.abs, abs)
}

func (fh *fakeHome) violations() []string {
	fh.mu.Lock()
	defer fh.mu.Unlock()
	var out []string
	for _, p := range fh.abs {
		if !fh.inside(p) {
			out = append(out, p)
		}
	}
	return out
}

// resolve is confighub.Resolve plus recording of the produced path.
func (fh *fakeHome) resolve(e confighub.Env, d confighub.Descriptor, tg confighub.Target, it confighub.Item, project string) (confighub.Resolved, error) {
	r, err := confighub.Resolve(e, d, tg, it, project)
	if err == nil {
		fh.record(r.Abs)
	}
	return r, err
}

func (fh *fakeHome) path(rel string) string { return filepath.Join(fh.Home, rel) }
