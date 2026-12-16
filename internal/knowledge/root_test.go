package knowledge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/xdg"
)

func testDirs(t *testing.T) xdg.Dirs {
	t.Helper()
	b := t.TempDir()
	d := xdg.Dirs{
		Home:   filepath.Join(b, "home"),
		Config: filepath.Join(b, "config/cairn"),
		State:  filepath.Join(b, "state/cairn"),
		Data:   filepath.Join(b, "data/cairn"),
		Cache:  filepath.Join(b, "cache/cairn"),
	}
	for _, p := range []string{d.Home, d.Config, d.State, d.Data, d.Cache} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", d.Home)
	for _, v := range []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(v, filepath.Join(b, "xdg-"+v))
	}
	return d
}

func isDir(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() }

func TestResolveRootDefaultAndLegacy(t *testing.T) {
	t.Run("unset", func(t *testing.T) {
		d := testDirs(t)
		r, err := ResolveRoot(d, "", isDir)
		if err != nil || r.Path != filepath.Join(d.Data, "knowledge") || r.Legacy || r.Notice != "" {
			t.Fatalf("%+v %v", r, err)
		}
	})
	t.Run("records only", func(t *testing.T) {
		d := testDirs(t)
		old := filepath.Join(d.State, "records")
		_ = os.MkdirAll(old, 0o755)
		r, err := ResolveRoot(d, "", isDir)
		if err != nil || !r.Legacy || r.Path != old {
			t.Fatalf("%+v %v", r, err)
		}
		mv := "mv " + old + " " + filepath.Join(d.Data, "knowledge")
		cfgLine := `knowledge.root = "` + filepath.Join(d.Data, "knowledge") + `"`
		if !strings.Contains(r.Notice, mv) || !strings.Contains(r.Notice, cfgLine) {
			t.Fatalf("notice %q", r.Notice)
		}
	})
	t.Run("both", func(t *testing.T) {
		d := testDirs(t)
		_ = os.MkdirAll(filepath.Join(d.State, "records"), 0o755)
		_ = os.MkdirAll(filepath.Join(d.Data, "knowledge"), 0o755)
		r, err := ResolveRoot(d, "", isDir)
		if err != nil || r.Legacy || r.Path != filepath.Join(d.Data, "knowledge") {
			t.Fatalf("%+v %v", r, err)
		}
	})
	t.Run("configured wins over records", func(t *testing.T) {
		d := testDirs(t)
		_ = os.MkdirAll(filepath.Join(d.State, "records"), 0o755)
		r, err := ResolveRoot(d, "~/kb", isDir)
		if err != nil || r.Legacy || r.Path != filepath.Join(d.Home, "kb") {
			t.Fatalf("%+v %v", r, err)
		}
	})
	t.Run("symlink root", func(t *testing.T) {
		d := testDirs(t)
		target := filepath.Join(t.TempDir(), "vault")
		_ = os.MkdirAll(target, 0o755)
		link := filepath.Join(d.Home, "kb")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		want, _ := filepath.EvalSymlinks(target)
		r, err := ResolveRoot(d, link, isDir)
		if err != nil || r.Path != link || r.Resolved != want {
			t.Fatalf("%+v %v", r, err)
		}
	})
	t.Run("missing root resolves to its path", func(t *testing.T) {
		d := testDirs(t)
		r, _ := ResolveRoot(d, "", isDir)
		if r.Resolved != r.Path {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("broad refused", func(t *testing.T) {
		d := testDirs(t)
		if _, err := ResolveRoot(d, d.Home, isDir); err == nil {
			t.Fatal("home accepted")
		}
	})
}

func TestCheckRootRules(t *testing.T) {
	d := testDirs(t)
	for _, bad := range []string{d.Home, filepath.Dir(d.Home), filepath.Dir(d.State), d.State, filepath.Join(d.Home, ".ssh"),
		filepath.Join(d.Home, ".ssh/x"), filepath.Join(d.Home, ".aws"), filepath.Join(d.Home, ".kube/a"), filepath.Join(d.Home, ".gnupg"), d.Config} {
		if CheckRoot(d, bad) == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	for _, ok := range []string{filepath.Join(d.Home, "kb"), filepath.Join(d.Data, "knowledge"), filepath.Join(d.State, "records"), filepath.Join(d.Home, ".sshx")} {
		if err := CheckRoot(d, ok); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
}

func TestHistoryRootsIncludesOldAndNew(t *testing.T) {
	d := testDirs(t)
	got := HistoryRoots(d, "")
	if len(got) != 2 || got[0] != filepath.Join(d.Data, "knowledge") || got[1] != filepath.Join(d.State, "records") {
		t.Fatalf("%v", got)
	}
	got = HistoryRoots(d, "~/kb")
	if len(got) != 3 || got[2] != filepath.Join(d.Home, "kb") {
		t.Fatalf("%v", got)
	}
	if got = HistoryRoots(d, d.Home); len(got) != 2 {
		t.Fatalf("broad root allowed: %v", got)
	}
}

func TestRootKeyAndProjectOfDir(t *testing.T) {
	k := RootKey("/a/b")
	if len(k) != 16 || k != RootKey("/a/b") || k == RootKey("/a/c") {
		t.Fatalf("key %q", k)
	}
	ps := []Project{
		{ID: "api", Root: "/w/api", Worktrees: []string{"/wt/api/fix"}},
		{ID: "nested", Root: "/w/api/tools"},
		{ID: "web", Root: "/w/web"},
	}
	ps[2].Dirs = []string{"/w/front", "/w/api/web-part"}
	ps[0].Dirs = []string{"/w/web"} // api sorts first; web's own root wins the tie
	for dir, want := range map[string]string{"/w/web/q": "web", "/w/front/src": "web", "/w/api/web-part/x": "web", "/w/api/x/y": "api", "/w/api/tools/z": "nested", "/wt/api/fix/src": "api", "/w/web": "web", "/w/webx": ""} {
		p, ok := ProjectOfDir(ps, dir)
		if (want == "") == ok || p.ID != want {
			t.Errorf("%s: %v %v", dir, p, ok)
		}
	}
}
