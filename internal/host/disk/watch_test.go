package disk

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
)

func writeMounts(t *testing.T, body string) fsx.Root {
	t.Helper()
	r := fsx.Root{Dir: t.TempDir()}
	if err := r.MkdirAll("/proc/self", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := r.WriteAtomic("/proc/self/mounts", []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestWatchFiltersPseudoAndDuplicateDevices(t *testing.T) {
	r := writeMounts(t, `tmpfs /run tmpfs rw,nosuid 0 0
overlay /var/lib/docker/overlay2/x/merged overlay rw 0 0
/dev/loop1 /snap/core/1 squashfs ro 0 0
/dev/sr0 /run/media/u/DISC iso9660 ro 0 0
/dev/sda2 / ext4 rw,relatime 0 0
/dev/sda2 /home ext4 rw,relatime 0 0
/dev/sda2 /mnt/bind ext4 rw 0 0
/dev/sdb1 /mnt/ro ext4 ro,relatime 0 0
/dev/sdb2 /data btrfs rw,subvol=/ 0 0
/dev/sdc1 /usb vfat rw 0 0
proc /proc proc rw 0 0
`)
	ms, err := Mounts(r)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range ms {
		got = append(got, m.Dev+" "+m.Dir)
	}
	want := []string{"/dev/sda2 /", "/dev/sdb2 /data", "/dev/sdc1 /usb"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mounts = %v, want %v", got, want)
	}
}

func TestMountsDecodesOctalSpaces(t *testing.T) {
	r := writeMounts(t, "/dev/sdb1 /run/media/u/My\\040Disk ext4 rw 0 0\n/dev/sdc1 /mnt/a\\134b vfat rw 0 0\n")
	ms, err := Mounts(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 2 || ms[0].Dir != "/run/media/u/My Disk" || ms[1].Dir != `/mnt/a\b` {
		t.Fatalf("mounts = %+v", ms)
	}
}

func fakeStatfs(t *testing.T, used map[string]uint64) {
	t.Helper()
	old := statfs
	t.Cleanup(func() { statfs = old })
	statfs = func(path string, st *unix.Statfs_t) error {
		st.Bsize = 1
		st.Blocks = 1000
		st.Bavail = 1000 - used[path]
		return nil
	}
}

func TestWatchLevels(t *testing.T) {
	fakeStatfs(t, map[string]uint64{"/a": 840, "/b": 850, "/c": 950, "/d": 849, "/e": 941})
	us, err := Usages([]Mount{{Dir: "/a"}, {Dir: "/b"}, {Dir: "/c"}, {Dir: "/d"}, {Dir: "/e"}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DiskWatch{Warn: config.Percent{Value: 85}, Critical: config.Percent{Value: 95}}
	// Pct rounds up like df: 84.9% is 85%, 94.1% is 95%.
	want := []string{"ok", "warn", "crit", "warn", "crit"}
	st := &WatchState{}
	changes, _ := Watch(context.Background(), cfg, us, st, Walker{}, "/h", time.Now())
	for i, u := range us {
		if got := st.Levels[u.Dir]; got != want[i] {
			t.Errorf("%s (%d%%) = %s, want %s", u.Dir, u.Pct, got, want[i])
		}
	}
	if len(changes) != 4 { // ok -> ok is no change
		t.Fatalf("changes = %+v", changes)
	}
}

// notifyRec records every call and accepts it.
type notifyRec struct{ calls [][]string }

func (n *notifyRec) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	n.calls = append(n.calls, append([]string{name}, args...))
	return nil, nil
}

func (n *notifyRec) count() int {
	c := 0
	for _, call := range n.calls {
		if call[0] == "notify-send" {
			c++
		}
	}
	return c
}

func watchStep(t *testing.T, st *WatchState, pct uint64, now time.Time, r execx.Runner) {
	t.Helper()
	fakeStatfs(t, map[string]uint64{"/": pct * 10})
	us, err := Usages([]Mount{{Dir: "/"}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DiskWatch{Warn: config.Percent{Value: 85}, Critical: config.Percent{Value: 95}}
	ch, top := Watch(context.Background(), cfg, us, st, Walker{}, t.TempDir(), now)
	if err := Notify(context.Background(), r, ch, top); err != nil {
		t.Fatal(err)
	}
}

func TestWatchNotifiesOnStateChangeOnly(t *testing.T) {
	rec := &notifyRec{}
	st := &WatchState{}
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	steps := []struct {
		pct   uint64
		total int
	}{{50, 0}, {86, 1}, {88, 1}, {96, 2}, {40, 2}, {97, 3}}
	for i, s := range steps {
		watchStep(t, st, s.pct, now.Add(time.Duration(i)*time.Hour), rec)
		if got := rec.count(); got != s.total {
			t.Fatalf("step %d (%d%%): %d notifications, want %d", i, s.pct, got, s.total)
		}
	}
	if st.Levels["/"] != "crit" {
		t.Fatalf("levels = %v", st.Levels)
	}
	first := rec.calls[0]
	if first[len(first)-2] != "cairn: disk / at 86%" {
		t.Fatalf("title = %q", first[len(first)-2])
	}
}

func mkfile(t *testing.T, p string, n int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, n), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestGrowthAgainstWeekOldSample(t *testing.T) {
	home := t.TempDir()
	mkfile(t, filepath.Join(home, "projects/a/f"), 1000)
	mkfile(t, filepath.Join(home, "other/f"), 500)
	cfg := config.DiskWatch{Warn: config.Percent{Value: 85}, Critical: config.Percent{Value: 95}, Roots: []string{"~"}}
	fakeStatfs(t, map[string]uint64{"/": 100})
	us, _ := Usages([]Mount{{Dir: "/"}})
	st := &WatchState{}
	day0 := time.Date(2026, 3, 1, 3, 0, 0, 0, time.UTC)

	if _, top := Watch(context.Background(), cfg, us, st, Walker{}, home, day0); len(top) != 0 {
		t.Fatalf("first run has no baseline, got %+v", top)
	}
	if len(st.Samples) != 1 {
		t.Fatalf("samples = %d", len(st.Samples))
	}
	// Day 3: a sample exists today? no, but nothing at least 7 days old yet.
	mkfile(t, filepath.Join(home, "projects/a/g"), 4000)
	if _, top := Watch(context.Background(), cfg, us, st, Walker{}, home, day0.Add(3*24*time.Hour)); len(top) != 0 {
		t.Fatalf("baseline is younger than 7 days, got %+v", top)
	}
	// Same day again: no second sample, no walk needed.
	n := len(st.Samples)
	Watch(context.Background(), cfg, us, st, Walker{}, home, day0.Add(3*24*time.Hour+time.Hour))
	if len(st.Samples) != n {
		t.Fatalf("second sample on one day: %d", len(st.Samples))
	}
	_, top := Watch(context.Background(), cfg, us, st, Walker{}, home, day0.Add(8*24*time.Hour))
	if len(top) == 0 || top[0].Dir != filepath.Join(home, "projects/a") || top[0].Delta != 4000 {
		t.Fatalf("top = %+v", top)
	}
	for _, g := range top {
		if g.Dir == "/" || g.Dir == home {
			t.Fatalf("unexpected %+v", g)
		}
	}
}

func recordWalks(t *testing.T) *[]string {
	t.Helper()
	var walked []string
	old := dirSizes
	t.Cleanup(func() { dirSizes = old })
	dirSizes = func(w Walker, root string, depth int) (map[string]int64, error) {
		walked = append(walked, root)
		return old(w, root, depth)
	}
	return &walked
}

func TestWatchNeverWalksRoot(t *testing.T) {
	home := t.TempDir()
	walked := recordWalks(t)
	cfg := config.DiskWatch{Warn: config.Percent{Value: 85}, Critical: config.Percent{Value: 95}, Roots: []string{"/", "//", "/.", home}}
	fakeStatfs(t, map[string]uint64{"/": 100})
	us, _ := Usages([]Mount{{Dir: "/"}})
	Watch(context.Background(), cfg, us, &WatchState{}, Walker{}, home, time.Now())
	if len(*walked) != 1 || (*walked)[0] != home {
		t.Fatalf("walked %v, want only %s", *walked, home)
	}
}

func TestGrowthListsLeafMostOnly(t *testing.T) {
	home := t.TempDir()
	mkfile(t, filepath.Join(home, "p/a/f"), 10)
	mkfile(t, filepath.Join(home, "p/b/f"), 10)
	mkfile(t, filepath.Join(home, "q/f"), 10)
	cfg := config.DiskWatch{Warn: config.Percent{Value: 85}, Critical: config.Percent{Value: 95}, Roots: []string{home}}
	fakeStatfs(t, map[string]uint64{"/": 100})
	us, _ := Usages([]Mount{{Dir: "/"}})
	st := &WatchState{}
	d0 := time.Date(2026, 3, 1, 3, 0, 0, 0, time.UTC)
	Watch(context.Background(), cfg, us, st, Walker{}, home, d0)
	mkfile(t, filepath.Join(home, "p/a/g"), 500)
	mkfile(t, filepath.Join(home, "p/b/g"), 300)
	mkfile(t, filepath.Join(home, "q/g"), 100)
	_, top := Watch(context.Background(), cfg, us, st, Walker{}, home, d0.Add(8*24*time.Hour))
	want := []Growth{{filepath.Join(home, "p/a"), 500}, {filepath.Join(home, "p/b"), 300}, {filepath.Join(home, "q"), 100}}
	if !reflect.DeepEqual(top, want) {
		t.Fatalf("top = %+v, want %+v", top, want)
	}
}

func TestNewRootInBaselineIsNotGrowth(t *testing.T) {
	home := t.TempDir()
	mkfile(t, filepath.Join(home, "one/x/f"), 10)
	mkfile(t, filepath.Join(home, "two/y/f"), 9000)
	one, two := filepath.Join(home, "one"), filepath.Join(home, "two")
	fakeStatfs(t, map[string]uint64{"/": 100})
	us, _ := Usages([]Mount{{Dir: "/"}})
	st := &WatchState{}
	d0 := time.Date(2026, 3, 1, 3, 0, 0, 0, time.UTC)
	cfg := config.DiskWatch{Warn: config.Percent{Value: 85}, Critical: config.Percent{Value: 95}, Roots: []string{one}}
	Watch(context.Background(), cfg, us, st, Walker{}, home, d0)
	cfg.Roots = []string{one, two}
	_, top := Watch(context.Background(), cfg, us, st, Walker{}, home, d0.Add(8*24*time.Hour))
	for _, g := range top {
		if strings.HasPrefix(g.Dir, two) {
			t.Fatalf("new root counted as growth: %+v", top)
		}
	}
	// The next week it has a baseline of its own.
	mkfile(t, filepath.Join(two, "y/g"), 77)
	_, top = Watch(context.Background(), cfg, us, st, Walker{}, home, d0.Add(16*24*time.Hour))
	if len(top) == 0 || top[0].Dir != filepath.Join(two, "y") || top[0].Delta != 77 {
		t.Fatalf("top = %+v", top)
	}
}

func TestWalkLimitIsRecordedNotSilent(t *testing.T) {
	home := t.TempDir()
	for i := 0; i < 5; i++ {
		mkfile(t, filepath.Join(home, "big", string(rune('a'+i))), 1)
	}
	mkfile(t, filepath.Join(home, "small/f"), 1)
	big, small := filepath.Join(home, "big"), filepath.Join(home, "small")
	cfg := config.DiskWatch{Warn: config.Percent{Value: 85}, Critical: config.Percent{Value: 95}, Roots: []string{big, small}}
	fakeStatfs(t, map[string]uint64{"/": 100})
	us, _ := Usages([]Mount{{Dir: "/"}})
	st := &WatchState{}
	Watch(context.Background(), cfg, us, st, Walker{MaxEntries: 3}, home, time.Now())
	if !reflect.DeepEqual(st.Limited, []string{big}) {
		t.Fatalf("limited = %v", st.Limited)
	}
	if msgs := GrowthNotes(st); len(msgs) != 1 || msgs[0] != "growth: "+big+" too large to sample" {
		t.Fatalf("notes = %v", msgs)
	}
	if len(st.Samples) != 1 || st.Samples[0].Dirs[small] == 0 {
		t.Fatalf("sample = %+v", st.Samples)
	}
}

func TestWatchRootsDefaultToProjectsAndKnownDirs(t *testing.T) {
	got := WatchRoots(nil, "/h", []string{"/h/p1", "/h/p2"})
	want := []string{"/h/p1", "/h/p2", "/h/.cache", "/h/Downloads", "/h/.local/share"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("roots = %v", got)
	}
	for _, r := range got {
		if r == "/h" || r == "~" {
			t.Fatal("bare home")
		}
	}
	if got := WatchRoots([]string{"~/x"}, "/h", []string{"/h/p"}); !reflect.DeepEqual(got, []string{"~/x"}) {
		t.Fatalf("explicit roots = %v", got)
	}
}

func TestStatfsErrorKeepsLevel(t *testing.T) {
	cfg := config.DiskWatch{Warn: config.Percent{Value: 85}, Critical: config.Percent{Value: 95}}
	st := &WatchState{Levels: map[string]string{"/": "warn"}}
	rec := &notifyRec{}
	old := statfs
	t.Cleanup(func() { statfs = old })
	statfs = func(string, *unix.Statfs_t) error { return unix.EIO }
	us, err := Usages([]Mount{{Dir: "/"}})
	if err == nil {
		t.Fatal("want the statfs error")
	}
	ch, top := Watch(context.Background(), cfg, us, st, Walker{}, t.TempDir(), time.Now())
	if st.Levels["/"] != "warn" {
		t.Fatalf("levels = %v", st.Levels)
	}
	// It recovers at the same level: no second notification.
	watchStepRaw(t, st, 90, rec)
	if rec.count() != 0 || len(ch) != 0 || len(top) != 0 {
		t.Fatalf("renotified: %v %v", rec.calls, ch)
	}
}

func watchStepRaw(t *testing.T, st *WatchState, pct uint64, r execx.Runner) {
	t.Helper()
	watchStep(t, st, pct, time.Now(), r)
}

func TestSampleRetention35Days(t *testing.T) {
	home := t.TempDir()
	mkfile(t, filepath.Join(home, "x"), 10)
	cfg := config.DiskWatch{Warn: config.Percent{Value: 85}, Critical: config.Percent{Value: 95}, Roots: []string{"~"}}
	fakeStatfs(t, map[string]uint64{"/": 100})
	us, _ := Usages([]Mount{{Dir: "/"}})
	now := time.Date(2026, 5, 1, 3, 0, 0, 0, time.UTC)
	st := &WatchState{Samples: []Sample{
		{TS: now.Add(-36 * 24 * time.Hour), Dirs: map[string]int64{"a": 1}},
		{TS: now.Add(-34 * 24 * time.Hour), Dirs: map[string]int64{"a": 1}},
	}}
	Watch(context.Background(), cfg, us, st, Walker{}, home, now)
	if len(st.Samples) != 2 || !st.Samples[0].TS.Equal(now.Add(-34*24*time.Hour)) {
		t.Fatalf("samples = %+v", st.Samples)
	}
}

func TestWatchStateRoundTrip(t *testing.T) {
	r := fsx.Root{Dir: t.TempDir()}
	got, err := LoadWatchState(r, "/s/host/disk-watch.json")
	if err != nil || len(got.Levels) != 0 {
		t.Fatalf("missing file: %v %+v", err, got)
	}
	st := &WatchState{Levels: map[string]string{"/": "warn"}}
	if err := st.Save(r, "/s/host/disk-watch.json"); err != nil {
		t.Fatal(err)
	}
	got, err = LoadWatchState(r, "/s/host/disk-watch.json")
	if err != nil || got.Levels["/"] != "warn" {
		t.Fatalf("%v %+v", err, got)
	}
}
