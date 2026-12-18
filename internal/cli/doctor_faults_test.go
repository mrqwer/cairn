package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"github.com/mrqwer/cairn/v3/internal/xdg"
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

func baselineHome(t *testing.T) xdg.Dirs {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_RUNTIME_DIR", filepath.Join(home, "run"))
	dirs, err := stateDirs()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirs.State, 0o700); err != nil {
		t.Fatal(err)
	}
	return dirs
}

// TestDamagedBaselineRecovers: a stamp that reads but does not parse keeps
// what its bytes still say, else resolves from the home's evidence (v2
// while cairn's config or projects exist); the damaged bytes are kept
// under names of their own, and doctor says so.
func TestDamagedBaselineRecovers(t *testing.T) {
	cases := []struct {
		name, stamp string
		evidence    string // a file under state or config ("" none)
		want        string
	}{
		{"truncated v2 salvaged", `{"from":"v2"`, "", "v2"},
		{"truncated fresh salvaged", `{"from":"fresh","soc`, "history.jsonl", "fresh"},
		{"garbage, history", "{x", "history.jsonl", "v2"},
		{"garbage, cairn.toml", "{x", "config:cairn.toml", "v2"},
		{"garbage, unit", "{x", "unit", "v2"},
		{"garbage, nothing", "{x", "", "fresh"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dirs := baselineHome(t)
			p := filepath.Join(dirs.State, "modules-baseline.json")
			switch {
			case c.evidence == "unit":
				writeTestFile(t, filepath.Join(workspace.UserUnitDir(dirs), "cairn-up.service"), "[Unit]\n")
			case strings.HasPrefix(c.evidence, "config:"):
				writeTestFile(t, filepath.Join(dirs.Config, strings.TrimPrefix(c.evidence, "config:")), "")
			case c.evidence != "":
				writeTestFile(t, filepath.Join(dirs.State, c.evidence), "")
			}
			writeTestFile(t, p, c.stamp)
			if got := baseline(dirs); got != c.want {
				t.Fatalf("baseline = %q, want %q", got, c.want)
			}
			writeBaseline()
			if st, _, kind := loadStamp(p); kind != stampOK || st.From != c.want {
				t.Fatalf("rewritten stamp %+v kind %d", st, kind)
			}
			kept := damagedStamps(dirs)
			if len(kept) != 1 {
				t.Fatalf("kept %v", kept)
			}
			if b, _ := os.ReadFile(kept[0]); string(b) != c.stamp {
				t.Fatalf("kept bytes %q", b)
			}
			r := runOnly(t, baselineChecks(dirs))
			if r.Status != doctor.Warn || !strings.Contains(r.Evidence, kept[0]) || !strings.Contains(r.Fix, "cairn settings tmux.socket") {
				t.Fatalf("doctor: %+v", r)
			}
			// A second damage keeps both copies.
			writeTestFile(t, p, "{y")
			writeBaseline()
			if n := len(damagedStamps(dirs)); n != 2 {
				t.Fatalf("copies after a second damage: %d", n)
			}
		})
	}
}

// TestUnreadableBaselineIsLeftAlone: a stamp that cannot be read (a
// directory, mode 000) is never renamed or rewritten; the home resolves
// from its evidence, and the cairn directories row names the file.
func TestUnreadableBaselineIsLeftAlone(t *testing.T) {
	for _, kind := range []string{"dir", "chmod000"} {
		t.Run(kind, func(t *testing.T) {
			if kind == "chmod000" && os.Geteuid() == 0 {
				t.Skip("root reads anything")
			}
			dirs := baselineHome(t)
			writeTestFile(t, filepath.Join(dirs.Config, "projects", "demo.toml"), "")
			p := filepath.Join(dirs.State, "modules-baseline.json")
			if kind == "dir" {
				if err := os.Mkdir(p, 0o700); err != nil {
					t.Fatal(err)
				}
			} else {
				writeTestFile(t, p, `{"from":"v2"}`)
				if err := os.Chmod(p, 0); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(p, 0o600) })
			}
			if got := baseline(dirs); got != "v2" {
				t.Fatalf("baseline = %q", got)
			}
			writeBaseline()
			if len(damagedStamps(dirs)) != 0 {
				t.Fatal("an unreadable stamp was moved")
			}
			fi, err := os.Lstat(p)
			if err != nil || (kind == "dir") != fi.IsDir() {
				t.Fatalf("stamp changed: %v %v", fi, err)
			}
			r := runOnly(t, storageChecks(dirs))
			if r.Status != doctor.Crit || !strings.Contains(r.Evidence, p) {
				t.Fatalf("doctor: %+v", r)
			}
		})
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

func writeTestFile(t *testing.T, p, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestReadOnlyCairnTomlWarns: cairn only reads cairn.toml on every
// command, so read-only is a warning (cairn settings cannot change it);
// unreadable stays critical.
func TestReadOnlyCairnTomlWarns(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	d := faultDirs(t)
	oldFree := freeSpace
	freeSpace = func(string) (uint64, error) { return 10 << 30, nil }
	t.Cleanup(func() { freeSpace = oldFree })
	p := filepath.Join(d.Config, "cairn.toml")
	writeTestFile(t, p, "")
	if err := os.Chmod(p, 0o400); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(p, 0o600) })
	r := runOnly(t, storageChecks(d))
	if r.Status != doctor.Warn || !strings.Contains(r.Evidence, "read-only") || !strings.Contains(r.Fix, "chmod u+w "+p) {
		t.Fatalf("read-only cairn.toml: %+v", r)
	}
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	if r := runOnly(t, storageChecks(d)); r.Status != doctor.Crit {
		t.Fatalf("unreadable cairn.toml: %+v", r)
	}
}

// TestHistoryRowOnlyWhileDamageRemains: unreadable lines, or their kept
// file, show the History row; damaged events alone do not.
func TestHistoryRowOnlyWhileDamageRemains(t *testing.T) {
	d := faultDirs(t)
	s := history.Store{Root: wsRoot, Path: filepath.Join(d.State, "history.jsonl")}
	if _, err := s.Append("edit", "one", nil); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(s.Path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("GARBAGE{\n")
	_ = f.Close()
	if r := runOnly(t, historyChecks(d)); !strings.Contains(r.Evidence, "1 unreadable line") {
		t.Fatalf("torn: %+v", r)
	}
	if _, err := s.Append("edit", "two", nil); err != nil {
		t.Fatal(err)
	}
	if r := runOnly(t, historyChecks(d)); !strings.Contains(r.Fix, "delete "+s.DamagedPath()) {
		t.Fatalf("kept: %+v", r)
	}
	if err := os.Remove(s.DamagedPath()); err != nil {
		t.Fatal(err)
	}
	if cs := historyChecks(d); len(cs) != 0 {
		t.Fatalf("damaged events alone show %d checks", len(cs))
	}
}

// TestDamagedFreshStampSocket: a damaged stamp whose bytes still say fresh,
// on a home with no other sign of use, keeps cairn's own server (the copy
// just kept is not use); an inferred fresh one, or one beside an earlier
// damaged copy, keeps the default server.
func TestDamagedFreshStampSocket(t *testing.T) {
	cases := []struct {
		name, stamp string
		earlier     bool
		want        string
	}{
		{"salvaged fresh, unused", `{"from":"fresh","soc`, false, cairnSocket},
		{"salvaged fresh, earlier copy", `{"from":"fresh","soc`, true, "default"},
		{"inferred fresh", "{x", false, "default"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dirs := baselineHome(t)
			oldSys := sysRoot
			t.Cleanup(func() { sysRoot = oldSys })
			sysRoot = fsx.Root{Dir: t.TempDir()} // no system host state
			if c.earlier {
				writeTestFile(t, filepath.Join(dirs.State, damagedStampPrefix+"20260101T000000Z"), "{y")
			}
			p := filepath.Join(dirs.State, "modules-baseline.json")
			writeTestFile(t, p, c.stamp)
			writeBaseline()
			if st := readStamp(dirs); st.From != BaselineFresh || st.Socket != c.want {
				t.Fatalf("stamp %+v, want socket %q", st, c.want)
			}
		})
	}
}

// TestDoctorNotesRemovedSettings: a cairn.toml that still sets the
// sections of the modules removed in v4 loads, every command works, and
// cairn doctor prints one note naming the ignored keys; the files those
// modules left are named and left as they were.
func TestDoctorNotesRemovedSettings(t *testing.T) {
	dir := hostTestEnv(t)
	writeTestFile(t, filepath.Join(dir, "config/cairn/cairn.toml"), "[agents]\nmax_running = 2\n\n[modules]\nhost = true\nknowledge = true\n\n"+
		"[host.sleep]\nlid = \"suspend\"\n\n[knowledge]\nroot = \"~/notes\"\n\n[confighub]\ntools = [\"claude\"]\n\n[tasks]\ngate_banned = [\"x\"]\n")
	kept := filepath.Join(dir, "data/cairn/knowledge/a.md")
	writeTestFile(t, kept, "# A\n")
	if got := mustRun(t, "", "settings", "agents.max_running"); got != "2\n" {
		t.Fatalf("settings: %q", got)
	}
	out, _ := runDoctor(t, "doctor", "workspace")
	want := "removed in v4, ignored: confighub.tools, host.sleep.lid, knowledge.root, modules.host, modules.knowledge, tasks.gate_banned"
	if strings.Count(out, "removed in v4") != 1 || !strings.Contains(out, want) || !strings.Contains(out, filepath.Join(dir, "data/cairn/knowledge")) {
		t.Fatalf("doctor:\n%s", out)
	}
	if b, err := os.ReadFile(kept); err != nil || string(b) != "# A\n" {
		t.Fatalf("knowledge data touched: %q %v", b, err)
	}
	// Without removed keys there is no note.
	writeTestFile(t, filepath.Join(dir, "config/cairn/cairn.toml"), "[agents]\nmax_running = 2\n")
	if out, _ := runDoctor(t, "doctor", "workspace", "--all"); strings.Contains(out, "removed in v4") {
		t.Fatalf("note without removed keys:\n%s", out)
	}
}

// What cairn host apply (v3) left behind is named with the exact commands
// that remove it, whatever cairn.toml says.
func TestHostLeftoverChecks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	root := t.TempDir()
	old := hostLeftoverRoot
	t.Cleanup(func() { hostLeftoverRoot = old })
	hostLeftoverRoot = root
	if cs := hostLeftoverChecks("linux"); len(cs) != 0 {
		t.Fatalf("nothing left, but %d checks", len(cs))
	}
	units := filepath.Join(home, "config/systemd/user")
	for _, u := range []string{"cairn-wip.timer", "cairn-wip.service", "cairn-disk-clean.timer", "cairn-host-notify.service", "cairn-host-boot-check.service", "cairn-web.service"} {
		writeTestFile(t, filepath.Join(units, u), "[Unit]\n")
	}
	writeTestFile(t, filepath.Join(root, "var/lib/cairn/host/state.json"), "{}")
	writeTestFile(t, filepath.Join(root, "etc/systemd/system/systemd-hibernate.service.d/50-cairn.conf"), "[Service]\n")
	r := runOnly(t, hostLeftoverChecks("linux"))
	if r.Status != doctor.Warn {
		t.Fatalf("status %v", r.Status)
	}
	for _, want := range []string{
		"systemctl --user disable --now cairn-disk-clean.timer cairn-host-boot-check.service cairn-host-notify.service cairn-wip.service cairn-wip.timer",
		"rm " + filepath.Join(units, "cairn-disk-clean.timer"),
		"systemctl --user daemon-reload",
		"sudo rm -r /var/lib/cairn/host",
		"sudo rm /etc/systemd/system/systemd-hibernate.service.d/50-cairn.conf",
		"sudo systemctl daemon-reload",
	} {
		if !strings.Contains(r.Fix, want) {
			t.Errorf("fix lacks %q:\n%s", want, r.Fix)
		}
	}
	if strings.Contains(r.Fix, "cairn-web") || strings.Contains(r.Fix, "suspend-then-hibernate") {
		t.Errorf("fix names what is not a leftover:\n%s", r.Fix)
	}
	if cs := hostLeftoverChecks("darwin"); len(cs) != 0 {
		t.Fatal("a check off Linux")
	}
}
