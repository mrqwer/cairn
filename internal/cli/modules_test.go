package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/doctor"
)

// realModules runs a test with module detection on (TestMain turns every
// module on for the other tests) and a stubbed host section.
func realModules(t *testing.T) string {
	t.Helper()
	dir, _ := wsTestEnv(t)
	stubWorkspaceEnv(t, &roRunner{version: "3.4"})
	old, oldHost := moduleSet, hostChecks
	t.Cleanup(func() { moduleSet, hostChecks = old, oldHost })
	moduleSet = detectModules
	hostChecks = func(context.Context) ([]doctor.Check, error) {
		return []doctor.Check{stubCheck{doctor.Result{ID: "host.x", Title: "HostCheck", Status: doctor.Warn}}}, nil
	}
	return dir
}

func doctorIDs(t *testing.T, args ...string) []string {
	t.Helper()
	out, _ := runDoctor(t, append([]string{"doctor", "--json"}, args...)...)
	var rs []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(out), &rs); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var ids []string
	for _, r := range rs {
		ids = append(ids, r.ID)
	}
	return ids
}

// TestDoctorFreshHomeRunsCoreOnly: no module is on in a fresh home, so
// doctor runs only the core sections (spec v3 §13 #1: 0 module lines).
func TestDoctorFreshHomeRunsCoreOnly(t *testing.T) {
	realModules(t)
	ids := strings.Join(doctorIDs(t), " ")
	for _, bad := range []string{"host.", "confighub.", "knowledge.", "nvim", IDRegistry, "workspace.service", "module."} {
		if strings.Contains(ids, bad) {
			t.Errorf("fresh doctor runs %q: %s", bad, ids)
		}
	}
	if !strings.Contains(ids, "workspace.tmux") {
		t.Errorf("core checks missing: %s", ids)
	}
	// An explicit area still runs.
	if ids := doctorIDs(t, "host"); len(ids) != 1 || ids[0] != "host.x" {
		t.Errorf("doctor host: %v", ids)
	}
	out, _ := runDoctor(t, "doctor", "--all")
	if strings.Contains(out, "module") || strings.Contains(out, "HostCheck") {
		t.Errorf("fresh --all:\n%s", out)
	}
}

// TestDoctorDetectedModuleRuns: a module's own state turns it on; --all
// then names it.
func TestDoctorDetectedModuleRuns(t *testing.T) {
	dir := realModules(t)
	if err := os.MkdirAll(filepath.Join(dir, "state/cairn/host"), 0o700); err != nil {
		t.Fatal(err)
	}
	ids := strings.Join(doctorIDs(t), " ")
	if !strings.Contains(ids, "host.x") || !strings.Contains(ids, "module.host") {
		t.Fatalf("host not detected: %s", ids)
	}
	out, _ := runDoctor(t, "doctor", "--all")
	if !strings.Contains(out, "module host  on (detected)") {
		t.Fatalf("--all:\n%s", out)
	}
	// [modules] wins over detection.
	if err := os.MkdirAll(filepath.Join(dir, "config/cairn"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config/cairn/cairn.toml"), []byte("[modules]\nhost = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ids := strings.Join(doctorIDs(t), " "); strings.Contains(ids, "host") {
		t.Fatalf("host set off still runs: %s", ids)
	}
}

// TestHelpNamesNoModuleThatIsOff: a fresh home's help names no optional
// module (spec v3 §13 #3); a module that is on lists its commands again.
func TestHelpNamesNoModuleThatIsOff(t *testing.T) {
	dir := realModules(t)
	bad := regexp.MustCompile(`(?i)\b(host|devlog|nvim|neovim|servers|knowledge|wip)\b`)
	for _, args := range [][]string{{"--help"}, {"system", "--help"}, {"doctor", "--help"}} {
		out, err := runDoctor(t, args...)
		if err != nil {
			t.Fatal(err)
		}
		if m := bad.FindAllString(out, -1); len(m) > 0 {
			t.Errorf("%q names %q:\n%s", args, m, out)
		}
	}
	out, _ := runDoctor(t, "--help")
	entries := 0
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "  ") && !strings.HasPrefix(strings.TrimSpace(l), "-") && !strings.HasPrefix(l, "  cairn") {
			entries++
		}
	}
	if entries == 0 || entries > 12 {
		t.Errorf("main help has %d entries:\n%s", entries, out)
	}
	if err := os.MkdirAll(filepath.Join(dir, "state/cairn/host"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, _ = runDoctor(t, "system", "--help")
	if !strings.Contains(out, "\n  host ") || !strings.Contains(out, "\n  wip ") || strings.Contains(out, "\n  note ") {
		t.Errorf("host on:\n%s", out)
	}
	// Hidden from help, a module's command still runs.
	if _, err := runDoctor(t, "system", "nvim", "--help"); err != nil {
		t.Errorf("system nvim: %v", err)
	}
}
