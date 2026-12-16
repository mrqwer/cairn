package disk_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/detect"
	"github.com/mrqwer/cairn/v3/internal/host/disk"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/plan"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

const (
	self    = "/usr/local/bin/cairn"
	unitDir = "/home/u/.config/systemd/user"
	hdr     = "# Managed by cairn host (disk). Do not edit; run \"cairn host ...\"\n"
)

var dirs = xdg.Dirs{Home: "/home/u", Config: "/home/u/.config/cairn", State: "/home/u/.local/state/cairn"}

func defaults(t *testing.T) config.Disk {
	t.Helper()
	cfg, err := config.Defaults()
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Host.Disk
}

func byPath(acts []plan.Action) map[string]plan.Action {
	m := map[string]plan.Action{}
	for _, a := range acts {
		if a.Kind == plan.WriteFile {
			m[a.Path] = a
		}
	}
	return m
}

func enables(acts []plan.Action) []string {
	var out []string
	for _, a := range acts {
		if a.Kind == plan.EnableUnit {
			out = append(out, a.Unit)
		}
	}
	return out
}

func TestDiskRootActionsExactContent(t *testing.T) {
	d := defaults(t)
	d.PackageCache.Keep = 3
	acts := disk.RootActions(d, detect.System{PkgManager: "pacman"}, true)
	want := map[string]string{
		"/etc/systemd/journald.conf.d/50-cairn.conf":           hdr + "[Journal]\nSystemMaxUse=1G\nSystemKeepFree=5G\n",
		"/etc/systemd/coredump.conf.d/50-cairn.conf":           hdr + "[Coredump]\nMaxUse=2G\n",
		"/etc/systemd/system/paccache.service.d/50-cairn.conf": hdr + "[Service]\nExecStart=\nExecStart=/usr/bin/paccache -rk3\nExecStart=/usr/bin/paccache -ruk0\n",
	}
	files := byPath(acts)
	if len(files) != len(want) {
		t.Fatalf("got %d files, want %d: %v", len(files), len(want), acts)
	}
	for p, body := range want {
		a, ok := files[p]
		if !ok {
			t.Fatalf("missing %s", p)
		}
		if string(a.Content) != body {
			t.Errorf("%s:\n%q\nwant\n%q", p, a.Content, body)
		}
		if !a.NeedsRoot || a.Class != inventory.DropIn || a.Policy != disk.Policy || a.Mode != 0o644 {
			t.Errorf("%s: action %+v", p, a)
		}
		if err := plan.CheckRootAction(a, nil, plan.ModeApply); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	last := acts[len(acts)-1]
	if last.Kind != plan.EnableUnit || last.Unit != "paccache.timer" || last.UserUnit || !last.NeedsRoot || last.Class != inventory.UnitEnable {
		t.Errorf("last action = %+v, want root enable of paccache.timer", last)
	}
	if err := plan.CheckRootAction(last, nil, plan.ModeApply); err != nil {
		t.Error(err)
	}
	for _, a := range acts {
		if a.Kind == plan.RunCommand {
			t.Errorf("unexpected command %v", a.Cmd)
		}
	}
	if n := disk.Notes(d, detect.System{PkgManager: "pacman"}, true); len(n) != 0 {
		t.Errorf("notes = %v, want none", n)
	}
}

func TestPaccacheOnlyWhenInstalledAndPacman(t *testing.T) {
	d := defaults(t)
	hasPaccache := func(acts []plan.Action) bool {
		for _, a := range acts {
			if strings.Contains(a.Path, "paccache") || strings.Contains(a.Unit, "paccache") {
				return true
			}
		}
		return false
	}
	apt := detect.System{PkgManager: "apt"}
	if hasPaccache(disk.RootActions(d, apt, true)) {
		t.Error("apt: paccache actions planned")
	}
	if n := disk.Notes(d, apt, true); !slices.ContainsFunc(n, func(s string) bool { return strings.Contains(s, "apt-get autoclean") }) {
		t.Errorf("apt notes = %v", n)
	}
	if n := disk.Notes(d, detect.System{PkgManager: "dnf"}, false); !slices.ContainsFunc(n, func(s string) bool { return strings.Contains(s, "dnf clean packages") }) {
		t.Errorf("dnf notes = %v", n)
	}
	pac := detect.System{PkgManager: "pacman"}
	if hasPaccache(disk.RootActions(d, pac, false)) {
		t.Error("pacman without paccache: actions planned")
	}
	if n := disk.Notes(d, pac, false); !slices.Contains(n, "install pacman-contrib for package-cache cleanup") {
		t.Errorf("pacman notes = %v", n)
	}
	d.PackageCache.Manage = false
	if hasPaccache(disk.RootActions(d, pac, true)) {
		t.Error("manage=false: paccache actions planned")
	}
}

func TestDiskUserUnits(t *testing.T) {
	acts := userActs(t, defaults(t), self, unitDir, dirs)
	files := byPath(acts)
	for _, u := range []string{"cairn-disk-clean.service", "cairn-disk-clean.timer", "cairn-disk-watch.service", "cairn-disk-watch.timer"} {
		a, ok := files[unitDir+"/"+u]
		if !ok {
			t.Fatalf("missing %s", u)
		}
		if a.NeedsRoot || a.Class != inventory.DropIn || a.Policy != disk.Policy {
			t.Errorf("%s: %+v", u, a)
		}
		if err := plan.CheckUserAction(a); err != nil {
			t.Error(err)
		}
	}
	clean := string(files[unitDir+"/cairn-disk-clean.service"].Content)
	watch := string(files[unitDir+"/cairn-disk-watch.service"].Content)
	if !strings.Contains(clean, "ExecStart="+self+" host disk-clean --run\n") || !strings.Contains(clean, "Type=oneshot\n") {
		t.Errorf("clean service:\n%s", clean)
	}
	for _, l := range []string{"Nice=19\n", "IOSchedulingClass=idle\n", "CPUSchedulingPolicy=idle\n"} {
		if !strings.Contains(clean, l) {
			t.Errorf("clean service lacks %q", l)
		}
		if strings.Contains(watch, l) {
			t.Errorf("watch service has %q", l)
		}
	}
	if !strings.Contains(watch, "ExecStart="+self+" host disk-watch --run\n") {
		t.Errorf("watch service:\n%s", watch)
	}
	ct := string(files[unitDir+"/cairn-disk-clean.timer"].Content)
	if !strings.Contains(ct, "OnCalendar=weekly\nPersistent=true\n") || !strings.Contains(ct, "[Install]\nWantedBy=timers.target\n") {
		t.Errorf("clean timer:\n%s", ct)
	}
	wt := string(files[unitDir+"/cairn-disk-watch.timer"].Content)
	if !strings.Contains(wt, "OnCalendar=*:0/15\nPersistent=false\n") || !strings.Contains(wt, "WantedBy=timers.target") {
		t.Errorf("watch timer:\n%s", wt)
	}
	if got := enables(acts); !slices.Equal(got, []string{"cairn-disk-clean.timer", "cairn-disk-watch.timer"}) {
		t.Errorf("enables = %v", got)
	}
	for _, a := range acts {
		if a.Kind == plan.EnableUnit {
			if err := plan.CheckUserAction(a); err != nil || a.Class != inventory.UnitEnable {
				t.Errorf("enable %+v: %v", a, err)
			}
		}
	}
}

func TestUserTmpfilesOnlyWhenDeclared(t *testing.T) {
	const p = "/home/u/.config/user-tmpfiles.d/cairn.conf"
	d := defaults(t)
	if _, ok := byPath(userActs(t, d, self, unitDir, dirs))[p]; ok {
		t.Fatal("tmpfiles written with no [[host.disk.tmp]]")
	}
	week, _ := config.ParseDuration("7d")
	hour, _ := config.ParseDuration("1h 30min")
	d.Tmp = []config.TmpDir{{Path: "~/tmp", Age: week}, {Path: "/home/u/scratch", Age: hour}}
	a, ok := byPath(userActs(t, d, self, unitDir, dirs))[p]
	if !ok {
		t.Fatal("tmpfiles not written")
	}
	want := hdr + "e /home/u/tmp - - - 168h\ne /home/u/scratch - - - 1h30min\n"
	if string(a.Content) != want {
		t.Errorf("tmpfiles:\n%q\nwant\n%q", a.Content, want)
	}
	if a.NeedsRoot || a.Class != inventory.DropIn {
		t.Errorf("tmpfiles action %+v", a)
	}
}

func userActs(t *testing.T, d config.Disk, self, unitDir string, dirs xdg.Dirs) []plan.Action {
	t.Helper()
	acts, err := disk.UserActions(d, self, unitDir, dirs, nil)
	if err != nil {
		t.Fatal(err)
	}
	return acts
}

func TestUserActionsRejectsUnsupportedWatchInterval(t *testing.T) {
	d := defaults(t)
	d.Watch.Interval.Duration = 7 * time.Minute
	if _, err := disk.UserActions(d, self, unitDir, dirs, nil); err == nil {
		t.Fatal("7min watch interval accepted")
	}
}

func TestUserActionsRefusesTmpInProjectRoot(t *testing.T) {
	d := defaults(t)
	week, _ := config.ParseDuration("7d")
	d.Tmp = []config.TmpDir{{Path: "~/code/app/tmp", Age: week}}
	if _, err := disk.UserActions(d, self, unitDir, dirs, []string{"/home/u/code"}); err == nil || !strings.Contains(err.Error(), "host.disk.tmp") {
		t.Fatalf("tmp rule inside a project root accepted: %v", err)
	}
	d.Tmp = []config.TmpDir{{Path: "~/.local/state/cairn", Age: week}}
	if _, err := disk.UserActions(d, self, unitDir, dirs, nil); err == nil {
		t.Fatal("tmp rule inside the state directory accepted")
	}
}
