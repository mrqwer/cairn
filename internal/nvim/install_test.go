package nvim

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	runtime "github.com/mrqwer/cairn/v3/nvim"
)

func embedded(t *testing.T) []string {
	t.Helper()
	var out []string
	err := fs.WalkDir(runtime.Files, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, p)
		}
		return err
	})
	if err != nil || len(out) == 0 {
		t.Fatalf("embedded files: %v %v", out, err)
	}
	return out
}

func TestInstallWritesEmbeddedFiles(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "nvim")
	if s := State(dir); s != StateMissing {
		t.Fatalf("state before %q", s)
	}
	cs, err := Install(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := embedded(t)
	if len(cs) != len(files) {
		t.Fatalf("changes %+v for %v", cs, files)
	}
	for i, f := range files {
		want, _ := runtime.Files.ReadFile(f)
		got, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil || string(got) != string(want) || cs[i].Rel != f || cs[i].Kind != KindCreate {
			t.Fatalf("%s: %v %+v", f, err, cs[i])
		}
		if fi, _ := os.Stat(filepath.Join(dir, f)); fi.Mode().Perm() != 0o644 {
			t.Fatalf("%s mode %v", f, fi.Mode())
		}
	}
	if s := State(dir); s != StateCurrent {
		t.Fatalf("state after %q", s)
	}
	cs, err = Install(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		if c.Kind != KindSame {
			t.Fatalf("second install: %+v", cs)
		}
	}
}

func TestStateOutdatedAndPlan(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nvim")
	if _, err := Install(dir); err != nil {
		t.Fatal(err)
	}
	f := embedded(t)[0]
	if err := os.WriteFile(filepath.Join(dir, f), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if s := State(dir); s != StateOutdated {
		t.Fatalf("state %q", s)
	}
	cs, err := Plan(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cs[0].Rel != f || cs[0].Kind != KindUpdate {
		t.Fatalf("plan %+v", cs)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, f)); string(b) != "old" {
		t.Fatal("plan wrote")
	}
}

func TestUninstallKeepsForeignFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nvim")
	if _, err := Install(dir); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(dir, "lua", "cairn", "mine.lua")
	if err := os.WriteFile(foreign, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	removed, kept, err := Uninstall(dir, true)
	if err != nil || len(removed) != len(embedded(t)) || !slices.Equal(kept, []string{"lua/cairn/mine.lua"}) {
		t.Fatalf("dry: %v %v %v", removed, kept, err)
	}
	if State(dir) != StateCurrent {
		t.Fatal("dry run removed files")
	}
	removed, kept, err = Uninstall(dir, false)
	if err != nil || len(removed) != len(embedded(t)) || !slices.Equal(kept, []string{"lua/cairn/mine.lua"}) {
		t.Fatalf("uninstall: %v %v %v", removed, kept, err)
	}
	for _, f := range embedded(t) {
		if _, err := os.Stat(filepath.Join(dir, f)); !os.IsNotExist(err) {
			t.Fatalf("%s still there", f)
		}
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Fatal("foreign file removed")
	}
	if err := os.Remove(foreign); err != nil {
		t.Fatal(err)
	}
	if _, kept, err := Uninstall(dir, false); err != nil || len(kept) != 0 {
		t.Fatalf("second uninstall: %v %v", kept, err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("empty dir left: %v", err)
	}
}

func TestUninstallMissingIsNoop(t *testing.T) {
	removed, kept, err := Uninstall(filepath.Join(t.TempDir(), "nvim"), false)
	if err != nil || len(removed) != 0 || len(kept) != 0 {
		t.Fatalf("%v %v %v", removed, kept, err)
	}
}

func TestUninstallReportsPartialProgress(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nvim")
	if _, err := Install(dir); err != nil {
		t.Fatal(err)
	}
	// The last embedded file is a symlink: removing it is refused.
	files := embedded(t)
	last := filepath.Join(dir, files[len(files)-1])
	target := filepath.Join(t.TempDir(), "mine.lua")
	if err := os.WriteFile(target, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(last); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, last); err != nil {
		t.Fatal(err)
	}
	removed, _, err := Uninstall(dir, false)
	if err == nil || !strings.Contains(err.Error(), last) {
		t.Fatalf("error without the path: %v", err)
	}
	if !slices.Equal(removed, files[:len(files)-1]) {
		t.Fatalf("removed %v, want %v", removed, files[:len(files)-1])
	}
	for _, f := range removed {
		if _, err := os.Lstat(filepath.Join(dir, f)); !os.IsNotExist(err) {
			t.Fatalf("%s reported removed but present", f)
		}
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "mine" {
		t.Fatal("symlink target touched")
	}
}
