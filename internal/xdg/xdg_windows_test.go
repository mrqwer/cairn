//go:build windows

package xdg

import (
	"path/filepath"
	"testing"
)

func TestWindowsDefaults(t *testing.T) {
	local, roaming := t.TempDir(), t.TempDir()
	d, err := Resolve(func(k string) string {
		return map[string]string{"USERPROFILE": `C:\Users\u`, "APPDATA": roaming, "LOCALAPPDATA": local}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	want := Dirs{
		Home:    `C:\Users\u`,
		Config:  filepath.Join(roaming, "cairn"),
		State:   filepath.Join(local, "cairn", "state"),
		Data:    filepath.Join(local, "cairn", "data"),
		Cache:   filepath.Join(local, "cairn", "cache"),
		Runtime: filepath.Join(local, "cairn", "runtime"),
	}
	if d != want {
		t.Fatalf("got %+v\nwant %+v", d, want)
	}
}

func TestWindowsXDGOverridesAndHome(t *testing.T) {
	h, x := t.TempDir(), t.TempDir()
	d, err := Resolve(func(k string) string {
		return map[string]string{"HOME": h, "USERPROFILE": `C:\Users\u`, "XDG_CONFIG_HOME": x, "XDG_RUNTIME_DIR": x}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	if d.Home != h || d.Config != filepath.Join(x, "cairn") || d.Runtime != filepath.Join(x, "cairn") ||
		d.State != filepath.Join(h, "AppData", "Local", "cairn", "state") {
		t.Fatalf("got %+v", d)
	}
	if _, err := Resolve(func(string) string { return "" }); err == nil {
		t.Fatal("no home: want an error")
	}
}
