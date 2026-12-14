package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/execx"
	"github.com/mrqwer/cairn/internal/xdg"
)

// TestWebServiceInstallStatusUninstall: the unit goes to the user unit
// dir with its own inventory (the tmux units' is untouched), enabled and
// restarted through the fake systemctl, on ui.web.port or 7878; uninstall
// removes exactly it and stops it. Nothing reaches the real systemd.
func TestWebServiceInstallStatusUninstall(t *testing.T) {
	dir, r := svcEnv(t)
	for k, v := range map[string]execx.Response{
		"systemctl --user is-enabled cairn-web.service": {Out: []byte("disabled\n"), Err: errors.New("exit status 1")},
		"systemctl --user is-active cairn-web.service":  {Out: []byte("inactive\n"), Err: errors.New("exit status 3")},
		"systemctl --user enable cairn-web.service":     {},
		"systemctl --user reenable cairn-web.service":   {},
		"systemctl --user restart cairn-web.service":    {},
		"systemctl --user disable cairn-web.service":    {},
		"systemctl --user stop cairn-web.service":       {},
	} {
		r.Responses[k] = v
	}
	unit := filepath.Join(dir, "config/systemd/user/cairn-web.service")
	out, err := runHost(t, "", "web", "service", "install", "--yes")
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	b, err := os.ReadFile(unit)
	if err != nil || !strings.Contains(string(b), "web --no-open --keep-token --port 7878\n") || !strings.Contains(string(b), "Restart=on-failure") {
		t.Fatalf("unit: %v\n%s", err, b)
	}
	if !strings.Contains(out, "127.0.0.1:7878") {
		t.Errorf("install output:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "state/cairn/web/managed.json")); err != nil {
		t.Errorf("own inventory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "state/cairn/workspace/managed.json")); err == nil {
		t.Error("the tmux units' inventory was written")
	}
	if !called(r, "systemctl --user restart cairn-web.service") {
		t.Errorf("not started: %v", r.Calls)
	}
	if out, err = runHost(t, "", "web", "service", "status"); err != nil || !strings.Contains(out, "cairn-web.service") || !strings.Contains(out, "present") {
		t.Fatalf("status: %v\n%s", err, out)
	}
	writeFile(t, filepath.Join(dir, "config/cairn/cairn.toml"), "[ui.web]\nport = 9001\n")
	if out, err = runHost(t, "", "web", "service", "install", "--yes"); err != nil {
		t.Fatalf("reinstall: %v\n%s", err, out)
	}
	if b, _ = os.ReadFile(unit); !strings.Contains(string(b), "--port 9001") {
		t.Fatalf("port from ui.web.port:\n%s", b)
	}
	if out, err = runHost(t, "", "web", "service", "uninstall", "--yes"); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	if _, err := os.Stat(unit); !errors.Is(err, os.ErrNotExist) || !called(r, "systemctl --user stop cairn-web.service") {
		t.Fatalf("after uninstall: %v %v", err, r.Calls)
	}
	for _, c := range r.Calls {
		if strings.Contains(strings.Join(c, " "), "cairn-tmux") {
			t.Errorf("touched the tmux units: %v", c)
		}
	}
}

func called(r *execx.FakeRunner, line string) bool {
	for _, c := range r.Calls {
		if strings.Join(c, " ") == line {
			return true
		}
	}
	return false
}

// TestKeptToken: made once (0600, 43 characters), then read back.
func TestKeptToken(t *testing.T) {
	dir := hostTestEnv(t)
	dirs := xdgDirsFor(t)
	a, err := keptToken(dirs)
	if err != nil || len(a) < 32 {
		t.Fatalf("%q %v", a, err)
	}
	st, err := os.Stat(filepath.Join(dir, "state/cairn/web/token"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("token file: %v %v", st, err)
	}
	if b, err := keptToken(dirs); err != nil || b != a {
		t.Fatalf("second read %q %v", b, err)
	}
}

func xdgDirsFor(t *testing.T) xdg.Dirs {
	t.Helper()
	d, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	return d
}
