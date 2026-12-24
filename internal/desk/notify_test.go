package desk

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestToastCommands(t *testing.T) {
	inject := `"; rm -rf ~ #'$(x)`
	for _, goos := range []string{"linux", "darwin", "windows"} {
		name, args := toastCommand(goos, inject, inject)
		joined := strings.Join(args, " ")
		if goos != "linux" && strings.Contains(joined, inject) {
			t.Errorf("%s: text must go through env, not the script: %s", goos, joined)
		}
		if name == "" {
			t.Errorf("%s: no command", goos)
		}
	}
	if _, args := toastCommand("linux", "t", "b"); strings.Join(args, " ") != "-a cairn-desk -- t b" {
		t.Errorf("notify-send args = %q", args)
	}
}

func TestToastRunsFakeNotifySend(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		t.Skip("fake notify-send is a shell script")
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	script := "#!/bin/sh\nprintf '%s|' \"$@\" > " + out + "\n"
	if err := os.WriteFile(filepath.Join(dir, "notify-send"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	if err := toast("linux", "New handoff", "#12 from qa"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(out)
	if string(b) != "-a|cairn-desk|--|New handoff|#12 from qa|" {
		t.Errorf("argv = %q", b)
	}
	t.Setenv("PATH", t.TempDir())
	if err := toast("linux", "x", "y"); err == nil {
		t.Error("missing notifier: want error")
	}
}

func TestBrowserCommand(t *testing.T) {
	for goos, want := range map[string]string{"linux": "xdg-open", "darwin": "open", "windows": "rundll32"} {
		if name, args := browserCommand(goos, "http://127.0.0.1:1/?c=x"); name != want || args[len(args)-1] != "http://127.0.0.1:1/?c=x" {
			t.Errorf("%s: %s %v", goos, name, args)
		}
	}
}
