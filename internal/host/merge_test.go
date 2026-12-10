package host_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/mrqwer/cairn/internal/config"
	"github.com/mrqwer/cairn/internal/detect"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/host"
	"github.com/mrqwer/cairn/internal/host/disk"
	"github.com/mrqwer/cairn/internal/host/gpu"
	"github.com/mrqwer/cairn/internal/host/sleep"
	"github.com/mrqwer/cairn/internal/plan"
)

const mergeSelf = "/usr/local/bin/cairn"

func TestDesiredActionsSleepUnchanged(t *testing.T) {
	cfg, err := config.Defaults()
	if err != nil {
		t.Fatal(err)
	}
	sys := detect.System{PkgManager: "pacman", GPU: "nvidia", Desktop: "gnome", MemSleepDeep: true, UPowerDropIns: true}
	vendor := []byte("options nvidia NVreg_PreserveVideoMemoryAllocations=1\n")
	units := []string{"nvidia-suspend.service"}

	// The sleep/GPU/hook order as it was before the disk policy existed.
	var before, cmds []plan.Action
	for _, a := range sleep.Actions(cfg.Host.Sleep, sys, mergeSelf, "") {
		switch {
		case !a.NeedsRoot:
		case a.Kind == plan.RunCommand:
			cmds = append(cmds, a)
		default:
			before = append(before, a)
		}
	}
	before = append(before, gpu.NvidiaActions(cfg.Host.GPU.Nvidia, sys, vendor)...)
	before = append(before, gpu.VendorUnitActions(cfg.Host.GPU.Nvidia, sys, units)...)
	before = append(before, host.PacmanHook(mergeSelf))

	diskActs := disk.RootActions(cfg.Host.Disk, sys, false)
	if len(diskActs) == 0 {
		t.Fatal("no disk root actions")
	}
	want := append(append(append([]plan.Action{}, before...), diskActs...), cmds...)
	got := host.DesiredActions(cfg, sys, mergeSelf, vendor, units, false)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DesiredActions order changed:\n got %v\nwant %v", got, want)
	}
	if last := got[len(got)-1]; last.Kind != plan.RunCommand || last.Cmd[0] != "systemctl" || last.Cmd[1] != "daemon-reload" {
		t.Errorf("last root action = %+v, want daemon-reload", last)
	}
}

func TestBuilderProbesPaccacheAndNotes(t *testing.T) {
	cfg, err := config.Defaults()
	if err != nil {
		t.Fatal(err)
	}
	sys := detect.System{PkgManager: "pacman"}
	root := fsx.Root{Dir: t.TempDir()}
	b := host.Builder{Root: root}
	has := func() bool {
		acts, err := b.Build(plan.ModeApply, cfg.Host, sys, mergeSelf)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(acts, func(a plan.Action) bool { return a.Unit == "paccache.timer" })
	}
	if has() {
		t.Fatal("paccache planned without pacman-contrib")
	}
	if n := b.Notes(plan.ModeApply, cfg.Host, sys); !slices.Contains(n, disk.JournaldNote) ||
		!slices.Contains(n, "install pacman-contrib for package-cache cleanup") {
		t.Fatalf("notes = %v", n)
	}
	if err := root.MkdirAll("/usr/lib/systemd/system", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteAtomic(disk.PaccacheTimerPath, []byte("[Timer]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !has() {
		t.Fatal("paccache not planned with pacman-contrib installed")
	}
	if n := b.Notes(plan.ModeApply, cfg.Host, sys); slices.Contains(n, "install pacman-contrib for package-cache cleanup") {
		t.Fatalf("notes = %v", n)
	}
}
