package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/detect"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/host/disk"
)

func treeSum(t *testing.T, root string) string {
	t.Helper()
	h := sha256.New()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(h, "%s %v %d %d\n", p, fi.Mode(), fi.Size(), fi.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func setupDiskClean(t *testing.T) (string, *execx.FakeRunner) {
	t.Helper()
	dir := hostTestEnv(t)
	cfg := `[host.disk.containers]
manage = true
prune_unused_images = true
[host.disk.trash]
empty = true
[[host.disk.cache]]
name = "x"
path = "~/cache"
max = "1K"
`
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(dir, "config/cairn"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "config/cairn/cairn.toml"), []byte(cfg), 0o644))
	must(os.MkdirAll(filepath.Join(dir, "cache"), 0o755))
	old := time.Now().Add(-48 * time.Hour)
	for i := 0; i < 4; i++ {
		p := filepath.Join(dir, "cache", fmt.Sprint(i))
		must(os.WriteFile(p, make([]byte, 400), 0o644))
		must(os.Chtimes(p, old, old))
	}
	fr := &execx.FakeRunner{Responses: map[string]execx.Response{
		"docker info": {},
		"docker builder prune --force --filter until=336h":     {},
		"docker image prune --force":                           {},
		"docker image prune --all --force --filter until=720h": {},
	}}
	fakeContainerTools(t, fr, "docker")
	return dir, fr
}

func TestDiskCleanDryRunChangesNothing(t *testing.T) {
	dir, fr := setupDiskClean(t)
	before := treeSum(t, dir)
	out, err := runHost(t, "", "host", "disk-clean")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if after := treeSum(t, dir); after != before {
		t.Fatal("dry run changed the tree")
	}
	if !reflect.DeepEqual(fr.Calls, [][]string{{"docker", "info"}}) {
		t.Fatalf("calls = %v", fr.Calls)
	}
	for _, want := range []string{"cache.x", "docker builder prune --force --filter until=336h", "800 bytes", "--run"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	fr.Calls = nil
	out, err = runHost(t, "", "host", "disk-clean", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var js struct {
		Steps      []map[string]any `json:"steps"`
		TotalBytes int64            `json:"total_bytes"`
	}
	if err := json.Unmarshal([]byte(out), &js); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if js.TotalBytes != 800 || len(js.Steps) != 4 {
		t.Fatalf("json = %+v", js)
	}
	if treeSum(t, dir) != before || len(fr.Calls) != 1 {
		t.Fatalf("json dry run acted: %v", fr.Calls)
	}
}

func TestDiskCleanRun(t *testing.T) {
	dir, fr := setupDiskClean(t)
	out, err := runHost(t, "", "host", "disk-clean", "--run")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(fr.Calls) != 4 {
		t.Fatalf("calls = %v", fr.Calls)
	}
	left, _ := os.ReadDir(filepath.Join(dir, "cache"))
	if len(left) != 2 {
		t.Fatalf("cache left %d files", len(left))
	}
	b, err := os.ReadFile(filepath.Join(dir, "state/cairn/host/events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), `"kind":"disk.clean"`); n != 4 {
		t.Fatalf("%d events:\n%s", n, b)
	}
}

func TestDiskCleanProtectsProjectRoots(t *testing.T) {
	dir, _ := setupDiskClean(t)
	proj := "id = \"c\"\nname = \"c\"\nroot = \"~/cache\"\n\n[[windows]]\nkey = \"main\"\nname = \"main\"\n\n[[windows.panes]]\n"
	if err := os.MkdirAll(filepath.Join(dir, "config/cairn/projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config/cairn/projects/c.toml"), []byte(proj), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runHost(t, "", "host", "disk-clean", "--run")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if left, _ := os.ReadDir(filepath.Join(dir, "cache")); len(left) != 4 {
		t.Fatalf("project root trimmed: %d left\n%s", len(left), out)
	}
	if !strings.Contains(out, "skipped cache.x") {
		t.Fatalf("output:\n%s", out)
	}
}

// fakeContainerTools makes disk-clean see only fake container tools: a
// temp dir alone on PATH holding the named fake binaries, lookups through
// exec.LookPath guarded to that dir, and commands through fr. The real
// docker or podman can never be reached.
func fakeContainerTools(t *testing.T, fr *execx.FakeRunner, names ...string) {
	t.Helper()
	bin := t.TempDir()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\nexit 99\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	oldR, oldL := diskRunner, diskLookPath
	t.Cleanup(func() { diskRunner, diskLookPath = oldR, oldL })
	diskRunner = fr
	diskLookPath = func(n string) (string, error) {
		p, err := exec.LookPath(n)
		if err == nil && !strings.HasPrefix(p, bin+"/") {
			t.Fatalf("%s resolves to %s, outside the test bin dir", n, p)
		}
		return p, err
	}
}

type watchRec struct{ calls [][]string }

func (w *watchRec) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	w.calls = append(w.calls, append([]string{name}, args...))
	return nil, nil
}

func setupDiskWatch(t *testing.T, pct int) (string, *watchRec) {
	t.Helper()
	dir := hostTestEnv(t)
	oldM, oldU, oldR := diskMounts, diskUsages, diskRunner
	t.Cleanup(func() { diskMounts, diskUsages, diskRunner = oldM, oldU, oldR })
	diskMounts = func() ([]disk.Mount, error) { return []disk.Mount{{Dev: "/dev/x", Dir: "/", FSType: "ext4"}}, nil }
	diskUsages = func(ms []disk.Mount) ([]disk.Usage, error) {
		return []disk.Usage{{Mount: ms[0], Pct: pct}}, nil
	}
	rec := &watchRec{}
	diskRunner = rec
	return dir, rec
}

func TestDiskWatchDryRunSavesNothing(t *testing.T) {
	dir, rec := setupDiskWatch(t, 90)
	before := treeSum(t, dir)
	out, err := runHost(t, "", "host", "disk-watch")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "warn") || !strings.Contains(out, "90%") {
		t.Fatalf("table:\n%s", out)
	}
	if treeSum(t, dir) != before || len(rec.calls) != 0 {
		t.Fatalf("dry run acted: %v", rec.calls)
	}
}

func TestDiskWatchRunNotifiesOnceAndLogs(t *testing.T) {
	dir, rec := setupDiskWatch(t, 90)
	for i := 0; i < 2; i++ {
		if out, err := runHost(t, "", "host", "disk-watch", "--run"); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
	}
	if len(rec.calls) != 1 || rec.calls[0][0] != "notify-send" || !strings.Contains(strings.Join(rec.calls[0], " "), "cairn: disk / at 90%") {
		t.Fatalf("calls = %v", rec.calls)
	}
	b, err := os.ReadFile(filepath.Join(dir, "state/cairn/host/events.jsonl"))
	if err != nil || strings.Count(string(b), `"kind":"disk.watch"`) != 1 {
		t.Fatalf("%v events:\n%s", err, b)
	}
	if _, err := os.Stat(filepath.Join(dir, "state/cairn/host/disk-watch.json")); err != nil {
		t.Fatal(err)
	}
}

func TestHostDoctorIncludesDiskRows(t *testing.T) {
	dir := hostTestEnv(t)
	oldRoot, oldDet, oldM, oldU := sysRoot, detectSystem, diskMounts, diskUsages
	t.Cleanup(func() { sysRoot, detectSystem, diskMounts, diskUsages = oldRoot, oldDet, oldM, oldU })
	sysRoot = fsx.Root{Dir: t.TempDir()}
	detectSystem = func(context.Context) (detect.System, error) { return detect.System{PkgManager: "pacman"}, nil }
	diskMounts = func() ([]disk.Mount, error) { return []disk.Mount{{Dev: "/dev/x", Dir: "/home", FSType: "ext4"}}, nil }
	diskUsages = func(ms []disk.Mount) ([]disk.Usage, error) { return []disk.Usage{{Mount: ms[0], Pct: 96}}, nil }
	fr := &execx.FakeRunner{Responses: map[string]execx.Response{
		"docker system df -v --format {{json .}}": {Out: []byte(`{"Volumes":[{"Name":"v1","Links":"0","Size":"1GB"}]}`)},
		"systemctl is-enabled paccache.timer":     {Out: []byte("disabled\n"), Err: errors.New("exit 1")},
	}}
	fakeContainerTools(t, fr, "docker", "paccache")

	checks, err := hostChecks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]doctor.Result{}
	for _, c := range checks {
		if strings.HasPrefix(c.ID(), "host.disk.") {
			got[c.ID()] = c.Run(context.Background())
		}
	}
	for _, id := range []string{"host.disk.usage", "host.disk.clean", "host.disk.volumes", "host.disk.pkgcache", "host.disk.cache"} {
		if _, ok := got[id]; !ok {
			t.Fatalf("no row %s in %v", id, got)
		}
	}
	if got["host.disk.usage"].Status != doctor.Crit || !strings.Contains(got["host.disk.usage"].Evidence, "/home 96%") {
		t.Fatalf("usage: %+v", got["host.disk.usage"])
	}
	if r := got["host.disk.volumes"]; r.Status != doctor.OK || !strings.Contains(r.Evidence, "1 unused volumes, 1.0G: v1") {
		t.Fatalf("volumes: %+v", r)
	}
	if r := got["host.disk.pkgcache"]; r.Status != doctor.Warn || r.Fix != "cairn host apply" {
		t.Fatalf("pkgcache: %+v", r)
	}
	if r := got["host.disk.clean"]; r.Status != doctor.OK || r.Evidence != "not run yet" {
		t.Fatalf("clean: %+v", r)
	}
	for _, c := range fr.Calls {
		if c[0] != "docker" && c[0] != "systemctl" {
			t.Fatalf("unexpected call %v", c)
		}
	}
	_ = dir
}
