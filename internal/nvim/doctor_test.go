package nvim

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

var t0 = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

type env struct {
	c      Check
	dirs   xdg.Dirs
	found  map[string]string
	ver    string
	verErr error
}

func newEnv(t *testing.T) *env {
	t.Helper()
	base := t.TempDir()
	e := &env{dirs: xdg.Dirs{Home: base, State: filepath.Join(base, "state/cairn"), Data: filepath.Join(base, "data/cairn")},
		found: map[string]string{"nvim": "/usr/bin/nvim", "cairn": "/usr/local/bin/cairn"}, ver: "NVIM v0.13.0\nBuild type: Release\n"}
	e.c = Check{
		Dirs: e.dirs,
		LookPath: func(name string) (string, error) {
			if p, ok := e.found[name]; ok {
				return p, nil
			}
			return "", exec.ErrNotFound
		},
		Version: func(context.Context, string) (string, error) { return e.ver, e.verErr },
		Now:     func() time.Time { return t0 },
	}
	return e
}

func (e *env) install(t *testing.T) {
	t.Helper()
	if _, err := Install(Dir(e.dirs)); err != nil {
		t.Fatal(err)
	}
}

func (e *env) marker(t *testing.T, plugin, cairn string, at time.Time) {
	t.Helper()
	p := MarkerPath(e.dirs)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"nvim":"0.13.0","plugin":"` + plugin + `","cairn":"` + cairn + `"}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
}

func (e *env) run() doctor.Result { return doctor.Run(context.Background(), []doctor.Check{e.c})[0] }

func expect(t *testing.T, r doctor.Result, st doctor.Status, evidence, fix string) {
	t.Helper()
	if r.ID != "nvim" || r.Title != "Neovim" || r.Status != st || !strings.Contains(r.Evidence, evidence) || !strings.Contains(r.Fix, fix) {
		t.Fatalf("got %+v\nwant status %v, evidence ~%q, fix ~%q", r, st, evidence, fix)
	}
}

func TestDoctorNvimMissingSkips(t *testing.T) {
	e := newEnv(t)
	delete(e.found, "nvim")
	expect(t, e.run(), doctor.Skip, "nvim not installed", "")
}

func TestDoctorPluginNotInstalledSkips(t *testing.T) {
	e := newEnv(t)
	expect(t, e.run(), doctor.Skip, "nvim 0.13.0 · plugin not installed (optional)", "cairn system nvim install")
}

func TestDoctorOutdatedWarns(t *testing.T) {
	e := newEnv(t)
	e.install(t)
	e.marker(t, Dir(e.dirs), "/usr/local/bin/cairn", t0.Add(-time.Hour))
	if err := os.WriteFile(filepath.Join(Dir(e.dirs), "lua/cairn/cli.lua"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	expect(t, e.run(), doctor.Warn, "older than this cairn", "cairn system nvim install")
}

func TestDoctorOldNeovimWarns(t *testing.T) {
	e := newEnv(t)
	e.install(t)
	e.marker(t, Dir(e.dirs), "/usr/local/bin/cairn", t0)
	e.ver = "NVIM v0.9.5\n"
	expect(t, e.run(), doctor.Warn, "nvim 0.9.5 is older than 0.10", "upgrade Neovim")
	e.verErr = errors.New("boom")
	expect(t, e.run(), doctor.Warn, "cannot read the version", "")
}

func TestDoctorNeverLoadedWarns(t *testing.T) {
	e := newEnv(t)
	e.install(t)
	expect(t, e.run(), doctor.Warn, "never loaded", `{ dir = "`+Dir(e.dirs)+`", config = function() require("cairn").setup() end }`)
	// A marker whose plugin dir is gone counts as never loaded.
	e.marker(t, filepath.Join(e.dirs.Home, "gone"), "/usr/local/bin/cairn", t0)
	expect(t, e.run(), doctor.Warn, "never loaded", "")
}

func TestDoctorNeovimCannotFindCairn(t *testing.T) {
	e := newEnv(t)
	e.install(t)
	e.marker(t, Dir(e.dirs), "", t0)
	expect(t, e.run(), doctor.Warn, "Neovim cannot find cairn", `setup({ cmd = "/usr/local/bin/cairn" })`)
}

func TestDoctorCairnNotOnPath(t *testing.T) {
	e := newEnv(t)
	e.install(t)
	e.marker(t, Dir(e.dirs), "/opt/cairn", t0)
	delete(e.found, "cairn")
	expect(t, e.run(), doctor.Warn, "cairn is not on PATH", "PATH")
}

func TestDoctorOK(t *testing.T) {
	e := newEnv(t)
	e.install(t)
	e.marker(t, Dir(e.dirs), "/usr/local/bin/cairn", t0.Add(-2*time.Hour))
	expect(t, e.run(), doctor.OK, "nvim 0.13.0 · plugin "+Dir(e.dirs)+" (loaded 2 h ago) · cairn /usr/local/bin/cairn", "")
	// A clone used directly (not installed) is fine too.
	clone := filepath.Join(e.dirs.Home, "clone")
	if _, err := Install(clone); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Uninstall(Dir(e.dirs), false); err != nil {
		t.Fatal(err)
	}
	e.marker(t, clone, "/usr/local/bin/cairn", t0)
	expect(t, e.run(), doctor.OK, "plugin "+clone, "")
}

func TestParseVersion(t *testing.T) {
	for in, want := range map[string]string{"NVIM v0.13.0\nBuild": "0.13.0", "NVIM v0.10.0-dev-123+g1\n": "0.10.0-dev-123+g1", "vim": ""} {
		if got := parseVersion(in); got != want {
			t.Errorf("%q: %q want %q", in, got, want)
		}
	}
	for v, old := range map[string]bool{"0.9.5": true, "0.10.0": false, "0.10.0-dev": false, "1.0.0": false, "0.13.0": false, "x": false} {
		if got := olderThan010(v); got != old {
			t.Errorf("%s: %v", v, got)
		}
	}
}
