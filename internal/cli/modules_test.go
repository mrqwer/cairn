package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/modules"
)

// realModules runs a test with module detection on (TestMain turns every
// module on for the other tests) and a stubbed host section.
func realModules(t *testing.T) string {
	t.Helper()
	dir, _ := wsTestEnv(t)
	stubWorkspaceEnv(t, &roRunner{version: "3.4"})
	old, oldHost, oldStamp := moduleSet, hostChecks, stampBaseline
	t.Cleanup(func() { moduleSet, hostChecks, stampBaseline = old, oldHost, oldStamp })
	moduleSet, stampBaseline = detectModules, writeBaseline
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
	if !strings.Contains(out, "\n  host ") || !strings.Contains(out, "\n  wip ") || !strings.Contains(out, "\n  note ") {
		t.Errorf("host on:\n%s", out)
	}
	// Hidden from help, a module's command still runs.
	if _, err := runDoctor(t, "system", "nvim", "--help"); err != nil {
		t.Errorf("system nvim: %v", err)
	}
}

func stamp(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "state/cairn", modules.BaselineFile))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// TestFreshHomeStaysFresh: the first command stamps a fresh home before it
// writes, so the history and project it creates never turn modules on.
func TestFreshHomeStaysFresh(t *testing.T) {
	dir := realModules(t)
	addProject(t, "api", dir)
	if got := stamp(t, dir); !strings.HasPrefix(got, `{"from":"fresh"`) {
		t.Fatalf("stamp %s", got)
	}
	out, _ := runDoctor(t, "doctor", "--all")
	if strings.Contains(out, "module") || strings.Contains(out, "HostCheck") {
		t.Fatalf("fresh home after project add:\n%s", out)
	}
}

// ownerHome is a home shaped like a v2 user's: history, a project file and
// the DevLog registry, written by a binary that knew no stamp.
func ownerHome(t *testing.T) string {
	t.Helper()
	dir := realModules(t)
	stampBaseline = func() {}
	addProject(t, "api", dir)
	reg := filepath.Join(dir, "DevLog/99_System/system/project_registry.json")
	if err := os.MkdirAll(filepath.Dir(reg), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(reg, []byte(`{"projects":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	stampBaseline = writeBaseline
	return dir
}

// TestUpgradedHomeKeepsItsSurface: an owner-shaped v2 home gets the doctor
// check set, system help and palette modules of before (spec v3 §13 #4),
// with zero steps and no cairn.toml.
func TestUpgradedHomeKeepsItsSurface(t *testing.T) {
	dir := ownerHome(t)
	checks := func() string {
		var kept []string
		for _, id := range doctorIDs(t) {
			if !strings.HasPrefix(id, "module.") {
				kept = append(kept, id)
			}
		}
		return strings.Join(kept, " ")
	}
	kept := checks()
	if got := stamp(t, dir); got != `{"from":"v2"}` {
		t.Fatalf("stamp %s", got)
	}
	moduleSet = modules.All
	if before := checks(); kept != before {
		t.Fatalf("check set\n got %v\nwant %v", kept, before)
	}
	wantHelp, _ := runDoctor(t, "system", "--help")
	moduleSet = detectModules
	if help, _ := runDoctor(t, "system", "--help"); help != wantHelp {
		t.Fatalf("system help\n got %s\nwant %s", help, wantHelp)
	}
	s := detectModules()
	for _, n := range []string{modules.Host, modules.Hub, modules.Knowledge, modules.Notes, modules.Nvim} {
		if !s.On(n) {
			t.Errorf("palette/doctor module %s off: %+v", n, s)
		}
	}
	if st := s[modules.Host]; st.How != "kept from v2" {
		t.Errorf("host %+v", st)
	}
	out, _ := runDoctor(t, "doctor", "--all")
	if !strings.Contains(out, "module host  on (kept from v2)") {
		t.Errorf("--all:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "config/cairn/cairn.toml")); err == nil {
		t.Error("cairn.toml written")
	}
}

// TestBaselineStampRace: concurrent first runs leave exactly one whole stamp.
func TestBaselineStampRace(t *testing.T) {
	dir, _ := wsTestEnv(t)
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() { defer wg.Done(); writeBaseline() }()
	}
	wg.Wait()
	if got := stamp(t, dir); !strings.HasPrefix(got, `{"from":"fresh"`) {
		t.Fatalf("stamp %q", got)
	}
	ents, _ := os.ReadDir(filepath.Join(dir, "state/cairn"))
	if len(ents) != 1 {
		t.Fatalf("leftovers %v", ents)
	}
}

// TestHostIsLinuxOnly: off linux the host commands refuse and doctor host
// says why (spec v3 §9.1).
func TestHostIsLinuxOnly(t *testing.T) {
	realModules(t)
	old := goos
	t.Cleanup(func() { goos = old })
	goos = "darwin"
	for _, args := range [][]string{{"host", "plan"}, {"wip", "ls"}} {
		if _, err := runDoctor(t, args...); err == nil || !strings.Contains(err.Error(), "linux-only") {
			t.Errorf("%v: %v", args, err)
		}
	}
	out, err := runDoctor(t, "doctor", "host", "--all")
	if err != nil || !strings.Contains(out, "linux-only") || strings.Contains(out, "HostCheck") {
		t.Fatalf("doctor host: %v\n%s", err, out)
	}
}

// TestMainHelpFits80Columns: the main help reads on an 80-column terminal.
func TestMainHelpFits80Columns(t *testing.T) {
	realModules(t)
	out, _ := runDoctor(t, "--help")
	for _, l := range strings.Split(out, "\n") {
		if len(l) > 80 {
			t.Errorf("%d columns: %q", len(l), l)
		}
	}
}
