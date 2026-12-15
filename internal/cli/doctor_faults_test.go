package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/doctor"
	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/xdg"
)

func faultDirs(t *testing.T) xdg.Dirs {
	t.Helper()
	home := t.TempDir()
	d := xdg.Dirs{Home: home, Config: filepath.Join(home, "config/cairn"), State: filepath.Join(home, "state/cairn"), Runtime: filepath.Join(home, "run/cairn")}
	for _, p := range []string{d.Config, d.State, d.Runtime} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func runOnly(t *testing.T, cs []doctor.Check) doctor.Result {
	t.Helper()
	if len(cs) != 1 {
		t.Fatalf("%d checks, want 1", len(cs))
	}
	return doctor.Run(t.Context(), cs)[0]
}

func TestStorageChecks(t *testing.T) {
	d := faultDirs(t)
	free := uint64(10 << 30)
	oldFree := freeSpace
	freeSpace = func(string) (uint64, error) { return free, nil }
	t.Cleanup(func() { freeSpace = oldFree })

	if cs := storageChecks(d); len(cs) != 0 {
		t.Fatalf("a healthy home shows %d storage checks", len(cs))
	}

	free = 4 << 10 // full disk
	r := runOnly(t, storageChecks(d))
	if r.Status != doctor.Crit || !strings.Contains(r.Evidence, "full") || !strings.Contains(r.Fix, "df -h") {
		t.Fatalf("full disk: %+v", r)
	}
	free = 32 << 20
	if r := runOnly(t, storageChecks(d)); r.Status != doctor.Warn {
		t.Fatalf("nearly full: %+v", r)
	}
	free = 10 << 30

	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	if err := os.Chmod(d.State, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(d.State, 0o700) })
	r = runOnly(t, storageChecks(d))
	if r.Status != doctor.Crit || !strings.Contains(r.Evidence, d.State+" is not writable") || !strings.Contains(r.Fix, "chmod u+rwx "+d.State) {
		t.Fatalf("read-only state dir: %+v", r)
	}
}

func TestRecordsChecks(t *testing.T) {
	d := faultDirs(t)
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	s := view.AgentStore(d, wsRoot)
	if err := s.Put(conv.Conversation{ID: "a", CreatedAt: now, LastActivityAt: now}); err != nil {
		t.Fatal(err)
	}
	if cs := recordsChecks(d, now); len(cs) != 0 {
		t.Fatalf("healthy records show %d checks", len(cs))
	}
	p := filepath.Join(d.State, "agents", "conversations.jsonl")
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("GARBAGE{{\n")
	_ = f.Close()
	if err := s.Put(conv.Conversation{ID: "b", CreatedAt: now, LastActivityAt: now.Add(48 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	r := runOnly(t, recordsChecks(d, now))
	if r.Status != doctor.Warn || !strings.Contains(r.Evidence, "1 unreadable record line") || !strings.Contains(r.Evidence, "1 conversation(s) have times in the future") ||
		!strings.Contains(r.Fix, "cairn agent import") || !strings.Contains(r.Fix, "clock") {
		t.Fatalf("records: %+v", r)
	}
}

// TestConfigChecks: a broken cairn.toml is a doctor line even with the
// host module off.
func TestConfigChecks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	if cs := configChecks(); len(cs) != 0 {
		t.Fatalf("no config shows %d checks", len(cs))
	}
	if err := os.MkdirAll(filepath.Join(home, "config/cairn"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config/cairn/cairn.toml"), []byte("[ui]\nx = [\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := runOnly(t, configChecks())
	if r.Status != doctor.Crit || !strings.Contains(r.Evidence, "cairn.toml: line 2") || r.Fix == "" {
		t.Fatalf("broken config: %+v", r)
	}
}

// TestDamagedBaselineNeverTurnsModulesOn: a damaged modules-baseline.json
// on a home whose files imply v2 reads as fresh, is moved aside and
// rewritten, and doctor says so.
func TestDamagedBaselineNeverTurnsModulesOn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "run"))
	dirs, err := stateDirs()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dirs.State, "modules-baseline.json")
	// history.jsonl alone implies an upgraded (v2) home.
	for f, body := range map[string]string{p: "{x", filepath.Join(dirs.State, "history.jsonl"): ""} {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := baseline(dirs); got != "fresh" {
		t.Fatalf("a damaged stamp reads %q", got)
	}
	if cs := baselineChecks(dirs); len(cs) != 0 {
		t.Fatal("doctor row before anything was moved")
	}
	writeBaseline()
	if b, _ := os.ReadFile(p + ".damaged"); string(b) != "{x" {
		t.Fatalf("damaged stamp not kept: %q", b)
	}
	if v, ok := readBaseline(p); !ok || v != "fresh" {
		t.Fatalf("rewritten stamp %q %v", v, ok)
	}
	r := runOnly(t, baselineChecks(dirs))
	if r.Status != doctor.Warn || !strings.Contains(r.Evidence, p+".damaged") || !strings.Contains(r.Fix, "cairn settings modules.") {
		t.Fatalf("doctor: %+v", r)
	}
	// The stamp moved aside but not yet rewritten (a crash between): fresh.
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if got := baseline(dirs); got != "fresh" {
		t.Fatalf("after a crash %q", got)
	}
}

// TestConfigChecksBadValue: a value of the wrong type is fixed with
// cairn settings.
func TestConfigChecksBadValue(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	if err := os.MkdirAll(filepath.Join(home, "config/cairn"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "config/cairn/cairn.toml"), []byte("[ui.web]\nport = \"many\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := runOnly(t, configChecks())
	if r.Status != doctor.Crit || !strings.Contains(r.Fix, "cairn settings ui.web.port --unset") {
		t.Fatalf("bad value: %+v", r)
	}
}
