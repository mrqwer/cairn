package host_test

import (
	"path/filepath"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/detect"
	"github.com/mrqwer/cairn/v3/internal/host"
	"github.com/mrqwer/cairn/v3/internal/plan"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

func TestUserActionsMergeWIP(t *testing.T) {
	cfg, err := config.Defaults()
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	dirs := xdg.Dirs{Home: base, Config: filepath.Join(base, "config", "cairn"), State: filepath.Join(base, "state", "cairn")}
	unitDir := filepath.Join(base, "config", "systemd", "user")
	find := func(acts []plan.Action) (svc, timer, enable, reload int) {
		svc, timer, enable, reload = -1, -1, -1, -1
		for i, a := range acts {
			switch {
			case a.Path == filepath.Join(unitDir, "cairn-wip.service"):
				svc = i
			case a.Path == filepath.Join(unitDir, "cairn-wip.timer"):
				timer = i
			case a.Kind == plan.EnableUnit && a.Unit == "cairn-wip.timer":
				enable = i
			case a.Kind == plan.RunCommand && len(a.Cmd) == 3 && a.Cmd[2] == "daemon-reload":
				reload = i
			}
		}
		return
	}
	acts, err := host.UserActions(cfg, detect.System{}, mergeSelf, unitDir, dirs, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s, tm, e, _ := find(acts); s != -1 || tm != -1 || e != -1 {
		t.Fatalf("WIP units without roots: %d %d %d", s, tm, e)
	}
	cfg.Host.WIP.Roots = []string{"~/code"}
	acts, err = host.UserActions(cfg, detect.System{}, mergeSelf, unitDir, dirs, nil)
	if err != nil {
		t.Fatal(err)
	}
	s, tm, e, reload := find(acts)
	if s < 0 || tm < 0 || e < 0 || (reload >= 0 && (s > reload || tm > reload || e < reload)) {
		t.Fatalf("service %d timer %d enable %d reload %d", s, tm, e, reload)
	}
	// Empty roots: the workspace project roots the caller passes.
	cfg.Host.WIP.Roots = nil
	acts, err = host.UserActions(cfg, detect.System{}, mergeSelf, unitDir, dirs, []string{filepath.Join(base, "projects")})
	if err != nil {
		t.Fatal(err)
	}
	if s, tm, e, _ := find(acts); s < 0 || tm < 0 || e < 0 {
		t.Fatalf("WIP units missing with project roots: %d %d %d", s, tm, e)
	}
}
