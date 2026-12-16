package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/host/disk"
)

// verifyEnv is a runEnv whose fake restic answers ls from $FAKE_LS and
// restores each --include from the snapshot tree $FAKE_SNAP into --target,
// recording the target and its mode in <bin>/targets. The fake rsync copies
// its --files-from list to <bin>/list and prints $FAKE_RSYNC_OUT.
func verifyEnv(t *testing.T) *runEnv {
	t.Helper()
	e := newRunEnv(t)
	restic := `#!/bin/sh
echo "restic $*" >> "` + e.bin + `/calls"
case "$1" in
ls) cat "$FAKE_LS" ;;
restore)
  shift
  while [ $# -gt 0 ]; do
    case "$1" in
    --target) tgt=$2; echo "$tgt $(stat -c %a "$tgt" 2>/dev/null || stat -f %Lp "$tgt")" >> "` + e.bin + `/targets"; shift 2 ;;
    --include) mkdir -p "$tgt$(dirname "$2")"; cp "$FAKE_SNAP$2" "$tgt$2"; shift 2 ;;
    *) shift ;;
    esac
  done
  if [ -n "$FAKE_RO" ]; then find "$tgt" -mindepth 1 -type f -exec chmod 444 {} +; find "$tgt" -mindepth 1 -type d -exec chmod 555 {} +; fi ;;
stats) echo '{"total_size":4096,"total_file_count":3}' ;;
esac
exit ${FAKE_EXIT:-0}
`
	rsync := `#!/bin/sh
echo "rsync $*" >> "` + e.bin + `/calls"
for a in "$@"; do case "$a" in --files-from=*) cp "${a#--files-from=}" "` + e.bin + `/list" ;; esac; done
if [ -n "$FAKE_RSYNC_OUT" ]; then printf '%s\n' "$FAKE_RSYNC_OUT"; fi
exit 0
`
	for n, s := range map[string]string{"restic": restic, "rsync": rsync} {
		if err := os.WriteFile(filepath.Join(e.bin, n), []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(e.r.Root.Dir, "bk"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.r.KeyringLocked = func(context.Context) (bool, error) { return false, nil }
	e.r.Config = e.b
	e.r.Hostname = "h1"
	return e
}

var snapTime = time.Date(2026, 12, 10, 11, 0, 0, 0, time.UTC)

// live writes a live file under home with mtime at.
func (e *runEnv) live(t *testing.T, rel, content string, at time.Time) string {
	t.Helper()
	p := filepath.Join(e.home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, at, at); err != nil {
		t.Fatal(err)
	}
	return p
}

// snapshot writes the fake snapshot tree and its ls --json listing.
func (e *runEnv) snapshot(t *testing.T, files map[string]string, sizes map[string]int64) {
	t.Helper()
	snap := t.TempDir()
	lines := []string{fmt.Sprintf(`{"time":%q,"tree":"t","paths":[%q],"id":"abc","struct_type":"snapshot","message_type":"snapshot"}`, snapTime.Format(time.RFC3339Nano), e.home)}
	lines = append(lines, fmt.Sprintf(`{"name":"p","type":"dir","path":%q,"struct_type":"node","message_type":"node"}`, filepath.Join(e.home, "p")))
	for p, c := range files {
		dst := snap + p
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
		size := int64(len(c))
		if s, ok := sizes[p]; ok {
			size = s
		}
		lines = append(lines, fmt.Sprintf(`{"name":%q,"type":"file","path":%q,"size":%d,"mtime":"2026-12-01T00:00:00Z","struct_type":"node","message_type":"node"}`, filepath.Base(p), p, size))
	}
	ls := filepath.Join(t.TempDir(), "ls.json")
	if err := os.WriteFile(ls, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_LS", ls)
	t.Setenv("FAKE_SNAP", snap)
}

func (e *runEnv) verifyEvents(t *testing.T) []events.Event {
	t.Helper()
	var out []events.Event
	for _, ev := range e.events(t) {
		if ev.Kind == events.KindBackupVerify {
			out = append(out, ev)
		}
	}
	return out
}

func noRestoreDirsLeft(t *testing.T, e *runEnv) {
	t.Helper()
	ents, _ := os.ReadDir(e.d.Cache)
	for _, en := range ents {
		if strings.HasPrefix(en.Name(), "restore-") {
			t.Fatalf("restore dir %s left behind", en.Name())
		}
	}
	b, err := os.ReadFile(filepath.Join(e.bin, "targets"))
	if err != nil {
		t.Fatalf("restic restore not run: %v", err)
	}
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		dir, mode, _ := strings.Cut(l, " ")
		if mode != "700" || !strings.HasPrefix(dir, e.d.Cache+"/restore-") {
			t.Fatalf("restore target %q mode %s, want 0700 under %s", dir, mode, e.d.Cache)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("restore dir %s not removed: %v", dir, err)
		}
	}
}

func TestVerifyDueIntervals(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	st := &VerifyState{
		LastCheck:  map[string]time.Time{"a": now.Add(-8 * day), "b": now.Add(-3 * day)},
		LastSample: map[string]time.Time{"a": now.Add(-31 * day), "b": now.Add(-29 * day)},
	}
	for _, c := range []struct {
		name          string
		snapshot      bool
		check, sample bool
	}{
		{"a", true, true, true},
		{"b", true, false, false},
		{"new", true, true, true},
		{"a", false, false, true},
		{"b", false, false, false},
	} {
		check, sample := st.Due(c.name, c.snapshot, now)
		if check != c.check || sample != c.sample {
			t.Errorf("%s snapshot=%v: check %v sample %v, want %v %v", c.name, c.snapshot, check, sample, c.check, c.sample)
		}
	}
	if c, s := (&VerifyState{}).Due("x", true, now); !c || !s {
		t.Fatal("empty state is due")
	}
}

func TestVerifyDueSkipsAndCheckRecordsSize(t *testing.T) {
	e := verifyEnv(t)
	tg := e.target(t, config.BackupTarget{Name: "snap", URL: "path:/bk/snap"})
	now := e.r.Now()
	st := &VerifyState{LastCheck: map[string]time.Time{"snap": now.Add(-time.Hour)}, LastSample: map[string]time.Time{"snap": now.Add(-time.Hour)}}
	res, err := e.r.Verify(context.Background(), tg, st, true, rand.New(rand.NewPCG(1, 2)))
	if err != nil || res.Status != StatusSkipped || len(calls(t, e.bin)) != 0 || len(e.verifyEvents(t)) != 0 {
		t.Fatalf("not due: %+v %v %v", res, err, calls(t, e.bin))
	}
	st.LastCheck["snap"] = now.Add(-8 * 24 * time.Hour)
	res, err = e.r.Verify(context.Background(), tg, st, true, rand.New(rand.NewPCG(1, 2)))
	if err != nil || res.Status != StatusOK {
		t.Fatalf("check: %+v %v", res, err)
	}
	c := calls(t, e.bin)
	want := []string{"restic check --read-data-subset=5%", "restic forget --tag cairn --keep-hourly 24 --keep-daily 7 --keep-weekly 4 --keep-monthly 12 --prune", "restic stats --mode raw-data --json"}
	var got []string
	for _, l := range c {
		if strings.HasPrefix(l, "restic") {
			got = append(got, l)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("calls %q", got)
	}
	if st.RepoSize["snap"] != 4096 || !st.LastCheck["snap"].Equal(now) || !st.LastSample["snap"].Equal(now.Add(-time.Hour)) {
		t.Fatalf("state %+v", st)
	}
	evs := e.verifyEvents(t)
	if len(evs) != 1 || evs[0].Data["target"] != "snap" || evs[0].Data["step"] != "check" || evs[0].Data["result"] != StatusOK {
		t.Fatalf("events %+v", evs)
	}
}

func TestSampleRestoreComparesBytes(t *testing.T) {
	e := verifyEnv(t)
	tg := e.target(t, config.BackupTarget{Name: "snap", URL: "path:/bk/snap"})
	old := snapTime.Add(-time.Hour)
	a := e.live(t, "p/a.txt", "alpha", old)
	b := e.live(t, "p/sub/b.txt", "bravo", old)
	e.snapshot(t, map[string]string{a: "alpha", b: "bravo"}, nil)
	st := &VerifyState{LastCheck: map[string]time.Time{"snap": e.r.Now()}}

	res, err := e.r.Verify(context.Background(), tg, st, true, rand.New(rand.NewPCG(1, 2)))
	if err != nil || res.Status != StatusOK {
		t.Fatalf("identical: %+v %v", res, err)
	}
	if !st.LastSample["snap"].Equal(e.r.Now()) {
		t.Fatalf("last sample not recorded: %+v", st)
	}
	noRestoreDirsLeft(t, e)

	e.snapshot(t, map[string]string{a: "alpha", b: "brAvo"}, nil)
	st.LastSample = nil
	res, err = e.r.Verify(context.Background(), tg, st, true, rand.New(rand.NewPCG(1, 2)))
	if err != nil || res.Status != StatusFailed || !strings.Contains(res.Reason, b) || strings.Contains(res.Reason, a) {
		t.Fatalf("flipped byte: %+v %v", res, err)
	}
	if _, ok := st.LastSample["snap"]; ok {
		t.Fatal("failed sample recorded as success")
	}
	noRestoreDirsLeft(t, e)
	evs := e.verifyEvents(t)
	if len(evs) != 2 || evs[1].Data["step"] != "sample" || evs[1].Data["result"] != StatusFailed {
		t.Fatalf("events %+v", evs)
	}
}

func TestSampleSkipsFilesChangedAfterSnapshot(t *testing.T) {
	e := verifyEnv(t)
	tg := e.target(t, config.BackupTarget{Name: "snap", URL: "path:/bk/snap"})
	same := e.live(t, "p/same.txt", "same", snapTime.Add(-time.Hour))
	changed := e.live(t, "p/changed.txt", "new content", snapTime.Add(time.Minute))
	big := e.live(t, "p/big.bin", "big", snapTime.Add(-time.Hour))
	gone := filepath.Join(e.home, "p/gone.txt")
	e.snapshot(t, map[string]string{same: "same", changed: "old content", big: "big", gone: "gone"},
		map[string]int64{big: 64<<20 + 1})
	st := &VerifyState{LastCheck: map[string]time.Time{"snap": e.r.Now()}}
	res, err := e.r.Verify(context.Background(), tg, st, true, rand.New(rand.NewPCG(1, 2)))
	if err != nil || res.Status != StatusOK {
		t.Fatalf("%+v %v", res, err)
	}
	var restore string
	for _, l := range calls(t, e.bin) {
		if strings.HasPrefix(l, "restic restore") {
			restore = l
		}
	}
	if !strings.Contains(restore, "--include "+same) {
		t.Fatalf("unchanged file not sampled: %q", restore)
	}
	for _, p := range []string{changed, big, gone} {
		if strings.Contains(restore, p) {
			t.Fatalf("sampled %s: %q", p, restore)
		}
	}
}

func TestSampleTakesAtMostTwenty(t *testing.T) {
	e := verifyEnv(t)
	tg := e.target(t, config.BackupTarget{Name: "snap", URL: "path:/bk/snap"})
	files := map[string]string{}
	for i := range 30 {
		p := e.live(t, fmt.Sprintf("p/f%02d", i), "x", snapTime.Add(-time.Hour))
		files[p] = "x"
	}
	e.snapshot(t, files, nil)
	st := &VerifyState{LastCheck: map[string]time.Time{"snap": e.r.Now()}}
	if res, err := e.r.Verify(context.Background(), tg, st, true, rand.New(rand.NewPCG(1, 2))); err != nil || res.Status != StatusOK {
		t.Fatalf("%+v %v", res, err)
	}
	for _, l := range calls(t, e.bin) {
		if strings.HasPrefix(l, "restic restore") && strings.Count(l, "--include") != 20 {
			t.Fatalf("restore %q", l)
		}
	}
}

func TestMirrorCompareNoItemizedLines(t *testing.T) {
	e := verifyEnv(t)
	tg := e.target(t, config.BackupTarget{Name: "m", Kind: "mirror", URL: "path:/bk/m"})
	last := snapTime
	if err := e.r.Record("m", Result{Status: StatusOK}); err != nil {
		t.Fatal(err)
	}
	// The run above was recorded at the runner's fixed time (12:00).
	e.r.Now = func() time.Time { return last.Add(2 * time.Hour) }
	e.live(t, "p/a.txt", "alpha", last)
	e.live(t, "p/later.txt", "later", last.Add(90*time.Minute))
	e.live(t, "p/node_modules/x.js", "x", last.Add(-time.Hour))
	e.live(t, "p/id_ed25519", "secret", last.Add(-time.Hour))
	st := &VerifyState{}

	res, err := e.r.Verify(context.Background(), tg, st, true, rand.New(rand.NewPCG(1, 2)))
	if err != nil || res.Status != StatusOK {
		t.Fatalf("clean: %+v %v", res, err)
	}
	list, err := os.ReadFile(filepath.Join(e.bin, "list"))
	if err != nil || strings.TrimSpace(string(list)) != "p/a.txt" {
		t.Fatalf("list %q %v", list, err)
	}
	var cmp string
	for _, l := range calls(t, e.bin) {
		if strings.HasPrefix(l, "rsync") {
			cmp = l
		}
	}
	if !strings.HasPrefix(cmp, "rsync -a --dry-run --checksum --itemize-changes --files-from=") || !strings.HasSuffix(cmp, " -- "+e.home+"/ /bk/m/") {
		t.Fatalf("compare %q", cmp)
	}
	if !st.LastSample["m"].Equal(e.r.Now()) || len(st.LastCheck) != 0 {
		t.Fatalf("state %+v", st)
	}

	t.Setenv("FAKE_RSYNC_OUT", ".d..t...... p/")
	st = &VerifyState{}
	if res, err := e.r.Verify(context.Background(), tg, st, true, rand.New(rand.NewPCG(1, 2))); err != nil || res.Status != StatusOK {
		t.Fatalf("directory time only: %+v %v", res, err)
	}

	t.Setenv("FAKE_RSYNC_OUT", ".d..t...... p/\n>fc.t...... p/a.txt")
	st = &VerifyState{}
	res, err = e.r.Verify(context.Background(), tg, st, true, rand.New(rand.NewPCG(1, 2)))
	if err != nil || res.Status != StatusFailed || !strings.Contains(res.Reason, "p/a.txt") {
		t.Fatalf("mismatch: %+v %v", res, err)
	}
	if _, ok := st.LastSample["m"]; ok {
		t.Fatal("failed compare recorded as success")
	}
}

func TestMirrorSampleNeedsASuccessfulRun(t *testing.T) {
	e := verifyEnv(t)
	tg := e.target(t, config.BackupTarget{Name: "m", Kind: "mirror", URL: "path:/bk/m"})
	e.live(t, "p/a.txt", "alpha", snapTime)
	res, err := e.r.Verify(context.Background(), tg, &VerifyState{}, true, rand.New(rand.NewPCG(1, 2)))
	if err != nil || res.Status != StatusSkipped {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestVerifyGatesSkip(t *testing.T) {
	e := verifyEnv(t)
	tg := e.target(t, config.BackupTarget{Name: "usb", URL: "path:/run/media/u/usb"})
	res, err := e.r.Verify(context.Background(), tg, &VerifyState{}, false, rand.New(rand.NewPCG(1, 2)))
	if err != nil || res.Status != StatusSkipped || !strings.Contains(res.Reason, "unreachable") {
		t.Fatalf("%+v %v", res, err)
	}
	if c := calls(t, e.bin); len(c) != 0 {
		t.Fatalf("ran %q", c)
	}
	evs := e.verifyEvents(t)
	if len(evs) != 2 || evs[0].Data["result"] != StatusSkipped {
		t.Fatalf("events %+v", evs)
	}
}

func TestVerifyStateRoundTrip(t *testing.T) {
	_, d := testEnv(t)
	root := fsx.Root{Dir: "/"}
	p := VerifyStatePath(d.State)
	if p != filepath.Join(d.State, "host", "backup-verify.json") {
		t.Fatal(p)
	}
	st, err := LoadVerifyState(root, p)
	if err != nil || len(st.LastCheck) != 0 {
		t.Fatalf("missing: %+v %v", st, err)
	}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	st.LastCheck = map[string]time.Time{"a": now}
	st.RepoSize = map[string]int64{"a": 7}
	st.Large = []LargeFile{{Path: "/x", Size: 9}}
	if err := st.Save(root, p); err != nil {
		t.Fatal(err)
	}
	got, err := LoadVerifyState(root, p)
	if err != nil || !got.LastCheck["a"].Equal(now) || got.RepoSize["a"] != 7 || got.Large[0] != (LargeFile{"/x", 9}) {
		t.Fatalf("%+v %v", got, err)
	}
	b, _ := os.ReadFile(p)
	var raw map[string]any
	if json.Unmarshal(b, &raw) != nil {
		t.Fatalf("%s", b)
	}
}

func TestLargeFilesTop20(t *testing.T) {
	root := t.TempDir()
	for i := 1; i <= 25; i++ {
		dir := filepath.Join(root, fmt.Sprintf("d%d", i%3))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%02d", i)), make([]byte, i*1024), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// 21 files are at or above 5 KiB; the root is listed twice.
	got := LargeFiles(disk.Walker{}, []string{root, root, filepath.Join(root, "missing")}, 5*1024, 20)
	if len(got) != 20 {
		t.Fatalf("%d files: %+v", len(got), got)
	}
	for i, f := range got {
		if want := int64(25-i) * 1024; f.Size != want || filepath.Base(f.Path) != fmt.Sprintf("f%02d", 25-i) {
			t.Fatalf("#%d = %+v, want size %d", i, f, want)
		}
	}
	if got := LargeFiles(disk.Walker{}, []string{root}, 1<<30, 20); len(got) != 0 {
		t.Fatalf("over threshold: %+v", got)
	}
}

func TestSampleRestoreRemovesReadOnlyDirs(t *testing.T) {
	e := verifyEnv(t)
	tg := e.target(t, config.BackupTarget{Name: "snap", URL: "path:/bk/snap"})
	a := e.live(t, "p/sub/a.txt", "alpha", snapTime.Add(-time.Hour))
	e.snapshot(t, map[string]string{a: "alpha"}, nil)
	t.Setenv("FAKE_RO", "1")
	st := &VerifyState{LastCheck: map[string]time.Time{"snap": e.r.Now()}}
	res, err := e.r.Verify(context.Background(), tg, st, true, rand.New(rand.NewPCG(1, 2)))
	if err != nil || res.Status != StatusOK {
		t.Fatalf("%+v %v", res, err)
	}
	noRestoreDirsLeft(t, e)
}

func TestSampleRestoreRemovalFailureFails(t *testing.T) {
	e := verifyEnv(t)
	tg := e.target(t, config.BackupTarget{Name: "snap", URL: "path:/bk/snap"})
	a := e.live(t, "p/a.txt", "alpha", snapTime.Add(-time.Hour))
	e.snapshot(t, map[string]string{a: "alpha"}, nil)
	old := removeTree
	t.Cleanup(func() { removeTree = old })
	removeTree = func(string) error { return errors.New("device busy") }
	st := &VerifyState{LastCheck: map[string]time.Time{"snap": e.r.Now()}}
	res, err := e.r.Verify(context.Background(), tg, st, true, rand.New(rand.NewPCG(1, 2)))
	if err != nil || res.Status != StatusFailed || !strings.Contains(res.Reason, e.d.Cache+"/restore-") || !strings.Contains(res.Reason, "device busy") {
		t.Fatalf("%+v %v", res, err)
	}
	if _, ok := st.LastSample["snap"]; ok {
		t.Fatal("recorded as success")
	}
	removeTree = old
	ents, _ := os.ReadDir(e.d.Cache)
	for _, en := range ents {
		_ = removeTree(filepath.Join(e.d.Cache, en.Name()))
	}
}

func TestSampleSweepsStaleRestoreDirs(t *testing.T) {
	e := verifyEnv(t)
	tg := e.target(t, config.BackupTarget{Name: "snap", URL: "path:/bk/snap"})
	a := e.live(t, "p/a.txt", "alpha", snapTime.Add(-time.Hour))
	e.snapshot(t, map[string]string{a: "alpha"}, nil)
	mk := func(name string, age time.Duration) string {
		p := filepath.Join(e.d.Cache, name)
		if err := os.MkdirAll(filepath.Join(p, "ro"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(p, "ro"), 0o555); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
		return p
	}
	stale, fresh, other := mk("restore-111", 48*time.Hour), mk("restore-222", time.Hour), mk("keep-me", 48*time.Hour)
	st := &VerifyState{LastCheck: map[string]time.Time{"snap": e.r.Now()}}
	if res, err := e.r.Verify(context.Background(), tg, st, true, rand.New(rand.NewPCG(1, 2))); err != nil || res.Status != StatusOK {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := os.Lstat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale restore dir kept: %v", err)
	}
	for _, p := range []string{fresh, other} {
		if _, err := os.Lstat(p); err != nil {
			t.Fatalf("%s removed: %v", p, err)
		}
		_ = os.Chmod(filepath.Join(p, "ro"), 0o700)
	}
}

func TestSampleUsesHostAndSnapshotID(t *testing.T) {
	e := verifyEnv(t)
	tg := e.target(t, config.BackupTarget{Name: "snap", URL: "path:/bk/snap"})
	a := e.live(t, "p/a.txt", "alpha", snapTime.Add(-time.Hour))
	e.snapshot(t, map[string]string{a: "alpha"}, nil)
	st := &VerifyState{LastCheck: map[string]time.Time{"snap": e.r.Now()}}
	if res, err := e.r.Verify(context.Background(), tg, st, true, rand.New(rand.NewPCG(1, 2))); err != nil || res.Status != StatusOK {
		t.Fatalf("%+v %v", res, err)
	}
	var ls, restore string
	for _, l := range calls(t, e.bin) {
		switch {
		case strings.HasPrefix(l, "restic ls"):
			ls = l
		case strings.HasPrefix(l, "restic restore"):
			restore = l
		}
	}
	if ls != "restic ls --json --host h1 --tag cairn -- latest" || !strings.HasSuffix(restore, " -- abc") {
		t.Fatalf("ls %q restore %q", ls, restore)
	}
	// A listing without a snapshot id is not restored from "latest".
	b, _ := os.ReadFile(os.Getenv("FAKE_LS"))
	if err := os.WriteFile(os.Getenv("FAKE_LS"), []byte(strings.Replace(string(b), `"id":"abc",`, "", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	st.LastSample = nil
	if res, _ := e.r.Verify(context.Background(), tg, st, true, rand.New(rand.NewPCG(1, 2))); res.Status != StatusFailed {
		t.Fatalf("no id: %+v", res)
	}
}
