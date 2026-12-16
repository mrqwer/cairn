package wip

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/plan"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

func wipCfg() config.WIP {
	return config.WIP{Enable: true, Interval: config.Duration{Duration: 5 * time.Minute},
		MaxFileSize: config.Size{Bytes: 20 << 20}, Expire: config.Duration{Duration: 14 * 24 * time.Hour},
		SizeCap: config.Size{Bytes: 500 << 20}, MaxRepos: 50}
}

func TestWipUnits(t *testing.T) {
	acts := Actions(wipCfg(), "/usr/bin/cairn", "/home/u/.config/systemd/user", true)
	header := "# Managed by cairn host (wip). Do not edit; run \"cairn host ...\"\n"
	want := []plan.Action{
		{Kind: plan.WriteFile, Path: "/home/u/.config/systemd/user/cairn-wip.service", Mode: 0o644, Class: inventory.DropIn, Policy: "wip",
			Content: []byte(header + "[Unit]\nDescription=cairn: WIP snapshots of uncommitted work\n\n[Service]\nType=oneshot\n" +
				"ExecStart=/usr/bin/cairn host wip-snapshot --run\nNice=19\nIOSchedulingClass=idle\nCPUSchedulingPolicy=idle\nTimeoutStartSec=10min\n")},
		{Kind: plan.WriteFile, Path: "/home/u/.config/systemd/user/cairn-wip.timer", Mode: 0o644, Class: inventory.DropIn, Policy: "wip",
			Content: []byte(header + "[Unit]\nDescription=cairn: WIP snapshots every 5min\n\n[Timer]\nOnCalendar=*:0/5\nPersistent=false\nAccuracySec=30s\n" +
				"\n[Install]\nWantedBy=timers.target\n")},
		{Kind: plan.EnableUnit, Unit: "cairn-wip.timer", UserUnit: true, Class: inventory.UnitEnable, Policy: "wip"},
	}
	if !reflect.DeepEqual(acts, want) {
		for i := range acts {
			t.Logf("%d: %+v\n%s", i, acts[i], acts[i].Content)
		}
		t.Fatal("actions differ")
	}
	off := wipCfg()
	off.Enable = false
	if a := Actions(off, "/usr/bin/cairn", "/u", true); len(a) != 0 {
		t.Fatalf("disabled: %v", a)
	}
	if a := Actions(wipCfg(), "/usr/bin/cairn", "/u", false); len(a) != 0 {
		t.Fatalf("no roots: %v", a)
	}
}

func TestRootsDefaultToProjects(t *testing.T) {
	c := wipCfg()
	if got := Roots(c, "/home/u", []string{"/home/u/p1", "/home/u/p1", ""}); !reflect.DeepEqual(got, []string{"/home/u/p1"}) {
		t.Fatalf("got %v", got)
	}
	c.Roots = []string{"~/code", "/srv/x/"}
	if got := Roots(c, "/home/u", []string{"/home/u/p1"}); !reflect.DeepEqual(got, []string{filepath.Join("/home/u", "code"), "/srv/x"}) {
		t.Fatalf("got %v", got)
	}
	if got := Roots(config.WIP{}, "/home/u", nil); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
}

func TestProjectRootsIncludeDirs(t *testing.T) {
	dir := t.TempDir()
	dirs := xdg.Dirs{Config: filepath.Join(dir, "cfg"), Home: "/home/u"}
	if err := os.MkdirAll(filepath.Join(dirs.Config, "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	pt := "id = \"api\"\nroot = \"/w/api\"\ndirs = [\"../front\", \"~/docs\"]\n\n[[windows]]\nkey = \"main\"\n"
	if err := os.WriteFile(filepath.Join(dirs.Config, "projects", "api.toml"), []byte(pt), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, want := ProjectRoots(dirs), []string{"/w/api", "/w/front", "/home/u/docs"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("roots %q, want %q", got, want)
	}
}
