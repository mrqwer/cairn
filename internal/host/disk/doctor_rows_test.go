package disk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/execx"
)

var rowNow = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func rowCfg() config.Disk {
	return config.Disk{Watch: config.DiskWatch{
		Warn: config.Percent{Value: 85}, Critical: config.Percent{Value: 95}}}
}

func rowEnv(t *testing.T) CheckEnv {
	t.Helper()
	home := t.TempDir()
	return CheckEnv{
		Home:     home,
		Mounts:   func() ([]Usage, error) { return nil, nil },
		Runner:   &execx.FakeRunner{},
		LookPath: lookOnly(),
		UnitState: func(bool, string) string {
			t.Errorf("unexpected unit state query")
			return "unknown"
		},
		Now: func() time.Time { return rowNow },
	}
}

func row(t *testing.T, cfg config.Disk, env CheckEnv, id string) doctor.Result {
	t.Helper()
	for _, c := range Checks(cfg, env) {
		if c.ID() == id {
			return c.Run(context.Background())
		}
	}
	t.Fatalf("no row %s", id)
	return doctor.Result{}
}

func hasRow(cfg config.Disk, env CheckEnv, id string) bool {
	for _, c := range Checks(cfg, env) {
		if c.ID() == id {
			return true
		}
	}
	return false
}

func usageAt(dir string, pct int) Usage { return Usage{Mount: Mount{Dir: dir}, Pct: pct} }

func TestDiskUsageCritExitCode(t *testing.T) {
	env := rowEnv(t)
	env.Mounts = func() ([]Usage, error) { return []Usage{usageAt("/home", 95), usageAt("/", 40)}, nil }
	r := row(t, rowCfg(), env, "host.disk.usage")
	if r.Status != doctor.Crit || !strings.Contains(r.Evidence, "/home 95% (crit 95%)") {
		t.Fatalf("%+v", r)
	}
	if r.Fix != "cairn host disk-clean" {
		t.Fatalf("fix %q", r.Fix)
	}
	if doctor.ExitCode([]doctor.Result{r}) != 2 {
		t.Fatal("exit code is not 2")
	}

	env.Mounts = func() ([]Usage, error) { return []Usage{usageAt("/home", 91)}, nil }
	r = row(t, rowCfg(), env, "host.disk.usage")
	if r.Status != doctor.Warn || !strings.Contains(r.Evidence, "/home 91% (warn 85%)") {
		t.Fatalf("%+v", r)
	}
	env.Mounts = func() ([]Usage, error) { return []Usage{usageAt("/home", 50)}, nil }
	if r = row(t, rowCfg(), env, "host.disk.usage"); r.Status != doctor.OK || r.Fix != "" {
		t.Fatalf("%+v", r)
	}
	env.Mounts = func() ([]Usage, error) { return nil, errors.New("boom") }
	if r = row(t, rowCfg(), env, "host.disk.usage"); r.Status != doctor.Unknown {
		t.Fatalf("%+v", r)
	}
}

func TestDiskUsageNamesTopGrowthAndLimits(t *testing.T) {
	env := rowEnv(t)
	env.Mounts = func() ([]Usage, error) { return []Usage{usageAt("/home", 91)}, nil }
	cfg := rowCfg()
	cfg.Watch.Roots = []string{"/h/projects"}
	env.State = WatchState{
		Samples: []Sample{
			{TS: rowNow.Add(-8 * 24 * time.Hour), Dirs: map[string]int64{"/h/projects": 5 << 30, "/h/projects/app": 1 << 30}},
			{TS: rowNow, Dirs: map[string]int64{"/h/projects": 20 << 30, "/h/projects/app": 13 << 30}},
		},
		Limited: []string{"/h/.cache"},
	}
	r := row(t, cfg, env, "host.disk.usage")
	if !strings.Contains(r.Evidence, "top growth: /h/projects/app +12.0 GiB") {
		t.Fatalf("no growth: %q", r.Evidence)
	}
	if !strings.Contains(r.Evidence, "growth: /h/.cache too large to sample") {
		t.Fatalf("no walk limit note: %q", r.Evidence)
	}
}

func cleanEv(ts time.Time, rule, result string, freed int64) events.Event {
	return events.Event{TS: ts, Kind: events.KindDiskClean,
		Data: map[string]any{"target": rule, "result": result, "bytes_freed": freed}}
}

func TestDiskCleanStaleWarn(t *testing.T) {
	env := rowEnv(t)
	r := row(t, rowCfg(), env, "host.disk.clean")
	if r.Status != doctor.OK || r.Evidence != "not run yet" {
		t.Fatalf("never ran, no timer: %+v", r)
	}
	env.TimerMTime = func() (time.Time, bool) { return rowNow.Add(-3 * 24 * time.Hour), true }
	if r = row(t, rowCfg(), env, "host.disk.clean"); r.Status != doctor.OK {
		t.Fatalf("young timer: %+v", r)
	}
	env.TimerMTime = func() (time.Time, bool) { return rowNow.Add(-13 * 24 * time.Hour), true }
	if r = row(t, rowCfg(), env, "host.disk.clean"); r.Status != doctor.OK {
		t.Fatalf("13d timer: %+v", r)
	}
	env.TimerMTime = func() (time.Time, bool) { return rowNow.Add(-15 * 24 * time.Hour), true }
	r = row(t, rowCfg(), env, "host.disk.clean")
	if r.Status != doctor.Warn || r.Fix != "systemctl --user start cairn-disk-clean.service" {
		t.Fatalf("old timer never ran: %+v", r)
	}
	env.TimerMTime = nil
	env.Events = []events.Event{cleanEv(rowNow.Add(-13*24*time.Hour), "cache.go-build", "ok", 1<<30)}
	if r = row(t, rowCfg(), env, "host.disk.clean"); r.Status != doctor.OK {
		t.Fatalf("13d run: %+v", r)
	}
	env.Events = []events.Event{cleanEv(rowNow.Add(-15*24*time.Hour), "cache.go-build", "ok", 1<<30)}
	r = row(t, rowCfg(), env, "host.disk.clean")
	if r.Status != doctor.Warn || !strings.Contains(r.Evidence, "15d") {
		t.Fatalf("stale: %+v", r)
	}
	env.Events = []events.Event{
		cleanEv(rowNow.Add(-2*24*time.Hour), "cache.go-build", "ok", 3<<30),
		cleanEv(rowNow.Add(-2*24*time.Hour), "trash", "skipped", 0),
	}
	r = row(t, rowCfg(), env, "host.disk.clean")
	if r.Status != doctor.OK || !strings.Contains(r.Evidence, "cache.go-build") || !strings.Contains(r.Evidence, "3.0 GiB") {
		t.Fatalf("fresh: %+v", r)
	}
	env.Events = []events.Event{
		cleanEv(rowNow.Add(-3*24*time.Hour), "cache.pip", "failed", 0),
		cleanEv(rowNow.Add(-2*24*time.Hour), "cache.go-build", "ok", 1),
	}
	r = row(t, rowCfg(), env, "host.disk.clean")
	if r.Status != doctor.Warn || !strings.Contains(r.Evidence, "cache.pip failed") {
		t.Fatalf("failed rule: %+v", r)
	}
	// A later success of the same rule clears the failure.
	env.Events = append(env.Events, cleanEv(rowNow.Add(-time.Hour), "cache.pip", "ok", 5))
	if r = row(t, rowCfg(), env, "host.disk.clean"); r.Status != doctor.OK {
		t.Fatalf("recovered: %+v", r)
	}
}

const dfOut = `{"Images":[],"Containers":[],"BuildCache":[],"Volumes":[` +
	`{"Name":"a","Links":"0","Size":"2.1GB"},` +
	`{"Name":"b","Links":"0","Size":"2.1GB"},` +
	`{"Name":"c","Links":"0","Size":"0B"},` +
	`{"Name":"used","Links":"2","Size":"9GB"}]}`

func TestVolumesReportOnly(t *testing.T) {
	env := rowEnv(t)
	cfg := rowCfg()
	if r := row(t, cfg, env, "host.disk.volumes"); r.Status != doctor.Skip {
		t.Fatalf("no docker: %+v", r)
	}
	fr := &execx.FakeRunner{Responses: map[string]execx.Response{
		"docker system df -v --format {{json .}}": {Out: []byte(dfOut)},
	}}
	env.Runner, env.LookPath = fr, lookOnly("docker")
	r := row(t, cfg, env, "host.disk.volumes")
	if r.Status != doctor.OK || r.Evidence != "3 unused volumes, 4.2G: a, b, c" {
		t.Fatalf("%+v", r)
	}
	if r.Fix != "docker volume rm <name> (your data: review first)" {
		t.Fatalf("fix %q", r.Fix)
	}
	if len(fr.Calls) != 1 {
		t.Fatalf("calls %v", fr.Calls)
	}
	for _, c := range fr.Calls {
		for _, a := range c {
			if a == "rm" || a == "prune" || a == "remove" {
				t.Fatalf("mutating call %v", c)
			}
		}
	}
	for name, resp := range map[string]execx.Response{
		"daemon down": {Err: errors.New("cannot connect")},
		"garbage":     {Out: []byte("not json")},
		"none":        {Out: []byte(`{"Volumes":[{"Name":"u","Links":"1","Size":"1GB"}]}`)},
	} {
		env.Runner = &execx.FakeRunner{Responses: map[string]execx.Response{"docker system df -v --format {{json .}}": resp}}
		if r := row(t, cfg, env, "host.disk.volumes"); r.Status != doctor.OK && r.Status != doctor.Skip {
			t.Fatalf("%s: %+v", name, r)
		}
	}
}

func TestVolumesPodman(t *testing.T) {
	env := rowEnv(t)
	fr := &execx.FakeRunner{Responses: map[string]execx.Response{
		"podman volume ls --filter dangling=true --format {{.Name}}": {Out: []byte("a\nb\n")},
	}}
	env.Runner, env.LookPath = fr, lookOnly("podman")
	r := row(t, rowCfg(), env, "host.disk.volumes")
	if r.Status != doctor.OK || r.Evidence != "2 unused volumes: a, b" || r.Fix != "podman volume rm <name> (your data: review first)" {
		t.Fatalf("%+v", r)
	}
	fr.Responses["podman volume ls --filter dangling=true --format {{.Name}}"] = execx.Response{Out: []byte("\n")}
	if r = row(t, rowCfg(), env, "host.disk.volumes"); r.Status != doctor.OK || r.Evidence != "no unused volumes" {
		t.Fatalf("none: %+v", r)
	}
}

func TestVolumeNamesCapped(t *testing.T) {
	env := rowEnv(t)
	var names []string
	for i := 0; i < 13; i++ {
		names = append(names, fmt.Sprintf("v%02d", i))
	}
	fr := &execx.FakeRunner{Responses: map[string]execx.Response{
		"podman volume ls --filter dangling=true --format {{.Name}}": {Out: []byte(strings.Join(names, "\n"))},
	}}
	env.Runner, env.LookPath = fr, lookOnly("podman")
	r := row(t, rowCfg(), env, "host.disk.volumes")
	want := "13 unused volumes: " + strings.Join(names[:10], ", ") + " ... and 3 more"
	if r.Evidence != want {
		t.Fatalf("%q", r.Evidence)
	}
}

type deadlineRunner struct{ got time.Duration }

func (d *deadlineRunner) Run(ctx context.Context, _ string, _ ...string) ([]byte, error) {
	if dl, ok := ctx.Deadline(); ok {
		d.got = time.Until(dl)
	}
	return []byte("enabled\n"), nil
}

func TestUnitStateProbeHasTimeout(t *testing.T) {
	dr := &deadlineRunner{}
	if got := UnitStateProbe(context.Background(), dr)(true, "x.timer"); got != "enabled" {
		t.Fatalf("%q", got)
	}
	if dr.got <= 0 || dr.got > 5*time.Second {
		t.Fatalf("deadline %v", dr.got)
	}
}

func TestPkgCacheRows(t *testing.T) {
	cfg := rowCfg()
	cfg.PackageCache = config.PackageCache{Manage: true, Keep: 2}
	state := "disabled"
	env := rowEnv(t)
	env.PkgManager = "pacman"
	env.LookPath = lookOnly("paccache")
	env.UnitState = func(user bool, unit string) string {
		if user || unit != "paccache.timer" {
			t.Errorf("queried user=%v %s", user, unit)
		}
		return state
	}
	r := row(t, cfg, env, "host.disk.pkgcache")
	if r.Status != doctor.Warn || r.Fix != "cairn host apply" {
		t.Fatalf("timer off: %+v", r)
	}
	state = "enabled"
	if r = row(t, cfg, env, "host.disk.pkgcache"); r.Status != doctor.OK {
		t.Fatalf("timer on: %+v", r)
	}
	env.LookPath = lookOnly()
	r = row(t, cfg, env, "host.disk.pkgcache")
	if r.Status != doctor.Warn || !strings.Contains(r.Fix, "install pacman-contrib") {
		t.Fatalf("no contrib: %+v", r)
	}
	env.PkgManager = "apt"
	r = row(t, cfg, env, "host.disk.pkgcache")
	if r.Status != doctor.Skip || !strings.Contains(r.Evidence, "apt-get autoclean") {
		t.Fatalf("apt: %+v", r)
	}
	env.PkgManager = "dnf"
	if r = row(t, cfg, env, "host.disk.pkgcache"); r.Status != doctor.Skip || !strings.Contains(r.Evidence, "dnf clean") {
		t.Fatalf("dnf: %+v", r)
	}
	cfg.PackageCache.Manage = false
	env.PkgManager = "pacman"
	if r = row(t, cfg, env, "host.disk.pkgcache"); r.Status != doctor.Skip {
		t.Fatalf("unmanaged: %+v", r)
	}
}

func TestTmpfilesTimerWarn(t *testing.T) {
	cfg := rowCfg()
	env := rowEnv(t)
	if hasRow(cfg, env, "host.disk.tmpfiles") {
		t.Fatal("row without tmp rules")
	}
	cfg.Tmp = []config.TmpDir{{Path: "~/tmp", Age: config.Duration{Duration: 24 * time.Hour}}}
	state := "disabled"
	env.UnitState = func(user bool, unit string) string {
		if !user || unit != "systemd-tmpfiles-clean.timer" {
			t.Errorf("queried user=%v %s", user, unit)
		}
		return state
	}
	r := row(t, cfg, env, "host.disk.tmpfiles")
	if r.Status != doctor.Warn || r.Fix != "systemctl --user enable --now systemd-tmpfiles-clean.timer" {
		t.Fatalf("%+v", r)
	}
	state = "enabled"
	if r = row(t, cfg, env, "host.disk.tmpfiles"); r.Status != doctor.OK {
		t.Fatalf("%+v", r)
	}
}

func fill(t *testing.T, dir string, n int) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "blob"), make([]byte, n), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestGenericCacheReportedNotTrimmed(t *testing.T) {
	old := genericCacheMin
	genericCacheMin = 1000
	t.Cleanup(func() { genericCacheMin = old })
	env := rowEnv(t)
	cache := filepath.Join(env.Home, ".cache")
	fill(t, filepath.Join(cache, "go-build"), 5000) // known, over its cap
	fill(t, filepath.Join(cache, "bigapp"), 4000)   // generic, large
	fill(t, filepath.Join(cache, "small"), 10)
	cfg := rowCfg()
	cfg.Caches = []config.Cache{{Name: "go-build", Path: "~/.cache/go-build", Max: config.Size{Bytes: 2000}}}
	r := row(t, cfg, env, "host.disk.cache")
	if r.Status != doctor.Warn || !strings.Contains(r.Evidence, "go-build") || !strings.Contains(r.Evidence, "bigapp") {
		t.Fatalf("%+v", r)
	}
	if strings.Contains(r.Evidence, "small") {
		t.Fatalf("small listed: %q", r.Evidence)
	}
	if r.Fix == "" {
		t.Fatal("no fix")
	}
	for _, p := range []string{"go-build", "bigapp", "small"} {
		if _, err := os.Stat(filepath.Join(cache, p, "blob")); err != nil {
			t.Fatalf("%s trimmed: %v", p, err)
		}
	}
	// Under cap and nothing generic large: OK.
	cfg.Caches[0].Max = config.Size{Bytes: 1 << 20}
	genericCacheMin = 1 << 20
	if r = row(t, cfg, env, "host.disk.cache"); r.Status != doctor.OK {
		t.Fatalf("%+v", r)
	}
}

func TestGenericCacheOnlyReportDoesNotWarn(t *testing.T) {
	old := genericCacheMin
	genericCacheMin = 1000
	t.Cleanup(func() { genericCacheMin = old })
	env := rowEnv(t)
	fill(t, filepath.Join(env.Home, ".cache", "bigapp"), 4000)
	r := row(t, rowCfg(), env, "host.disk.cache")
	if r.Status != doctor.OK || !strings.Contains(r.Evidence, "bigapp") {
		t.Fatalf("report-only listing must not warn: %+v", r)
	}
}
