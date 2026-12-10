package disk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/internal/config"
	"github.com/mrqwer/cairn/internal/events"
	"github.com/mrqwer/cairn/internal/execx"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/host/sleep"
)

// Watch levels, in rising order.
const (
	LevelOK   = "ok"
	LevelWarn = "warn"
	LevelCrit = "crit"
)

const (
	sampleKeep    = 35 * 24 * time.Hour
	growthBaseAge = 7 * 24 * time.Hour
	topGrowth     = 3
	walkDepth     = 2
)

// statfs is a seam for tests.
var statfs = unix.Statfs

// Mount is one watched mount.
type Mount struct{ Dev, Dir, FSType string }

var realFS = map[string]bool{
	"ext2": true, "ext3": true, "ext4": true, "xfs": true, "btrfs": true, "f2fs": true,
	"bcachefs": true, "vfat": true, "exfat": true, "ntfs3": true, "zfs": true,
}

// Mounts parses /proc/self/mounts under root. It keeps real block-backed
// filesystems, drops read-only mounts and keeps the first mount per device,
// so bind mounts and pseudo filesystems never cause extra checks.
func Mounts(root fsx.Root) ([]Mount, error) {
	b, err := root.ReadFile("/proc/self/mounts")
	if err != nil {
		return nil, err
	}
	var out []Mount
	seen := map[string]bool{}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 4 || !realFS[f[2]] {
			continue
		}
		readOnly := false
		for _, o := range strings.Split(f[3], ",") {
			if o == "ro" {
				readOnly = true
			}
		}
		m := Mount{Dev: unescapeMount(f[0]), Dir: unescapeMount(f[1]), FSType: f[2]}
		if readOnly || seen[m.Dev] {
			continue
		}
		seen[m.Dev] = true
		out = append(out, m)
	}
	return out, nil
}

// unescapeMount decodes the octal escapes (\040 for a space) of a mounts field.
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+4 <= len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				sb.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		sb.WriteByte(s[i])
	}
	return sb.String()
}

// Usage is a mount with its space use.
type Usage struct {
	Mount
	Used, Total uint64
	Pct         int
}

// Usages reads the space use of each mount. Reserved blocks count as used,
// like df. A mount that cannot be read is skipped and reported in the error.
func Usages(ms []Mount) ([]Usage, error) {
	var out []Usage
	var errs []error
	for _, m := range ms {
		var st unix.Statfs_t
		if err := statfs(m.Dir, &st); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", m.Dir, err))
			continue
		}
		if st.Blocks == 0 {
			continue
		}
		bs := uint64(st.Bsize) //nolint:gosec // block size is positive
		used := (st.Blocks - st.Bavail) * bs
		out = append(out, Usage{Mount: m, Used: used, Total: st.Blocks * bs,
			Pct: int((st.Blocks - st.Bavail) * 100 / st.Blocks)})
	}
	return out, errors.Join(errs...)
}

// Sample is the size of watched directories on one day.
type Sample struct {
	TS   time.Time        `json:"ts"`
	Dirs map[string]int64 `json:"dirs"`
}

// WatchState is what disk-watch remembers between runs.
type WatchState struct {
	Levels  map[string]string `json:"levels"`
	Samples []Sample          `json:"samples"`
}

// WatchStatePath is the state file under the user state directory.
func WatchStatePath(state string) string { return filepath.Join(state, "host", "disk-watch.json") }

// LoadWatchState reads the state; a missing file is an empty state.
func LoadWatchState(root fsx.Root, path string) (*WatchState, error) {
	st := &WatchState{}
	b, err := root.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, st); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return st, nil
}

// Save writes the state atomically.
func (s *WatchState) Save(root fsx.Root, path string) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := root.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return root.WriteAtomic(path, append(b, '\n'), 0o644)
}

// Level is a change of a mount's level.
type Level struct {
	Dir, From, To string
	Pct           int
}

// Growth is how much a directory grew since the baseline sample.
type Growth struct {
	Dir   string
	Delta int64
}

func rank(l string) int {
	switch l {
	case LevelWarn:
		return 1
	case LevelCrit:
		return 2
	}
	return 0
}

func levelOf(pct int, cfg config.DiskWatch) string {
	switch {
	case pct >= cfg.Critical.Value:
		return LevelCrit
	case pct >= cfg.Warn.Value:
		return LevelWarn
	}
	return LevelOK
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.In(a.Location()).Date()
	return ay == by && am == bm && ad == bd
}

// Watch updates st with the current levels and returns the level changes.
// The walker runs only on the declared roots (never on /), and only when a
// level rose or the daily sample is due. top lists the largest growth since
// the newest sample that is at least a week old (empty without one).
func Watch(ctx context.Context, cfg config.DiskWatch, mounts []Usage, st *WatchState, w Walker, home string, now time.Time) (changes []Level, top []Growth) {
	var kept []Sample
	for _, s := range st.Samples {
		if now.Sub(s.TS) <= sampleKeep {
			kept = append(kept, s)
		}
	}
	st.Samples = kept
	if st.Levels == nil {
		st.Levels = map[string]string{}
	}
	present := map[string]bool{}
	rose := false
	for _, u := range mounts {
		present[u.Dir] = true
		from := st.Levels[u.Dir]
		if from == "" {
			from = LevelOK
		}
		to := levelOf(u.Pct, cfg)
		st.Levels[u.Dir] = to
		if from == to {
			continue
		}
		changes = append(changes, Level{Dir: u.Dir, From: from, To: to, Pct: u.Pct})
		if rank(to) > rank(from) {
			rose = true
		}
	}
	for dir := range st.Levels {
		if !present[dir] {
			delete(st.Levels, dir)
		}
	}

	due := len(st.Samples) == 0 || !sameDay(now, st.Samples[len(st.Samples)-1].TS)
	if !rose && !due {
		return changes, nil
	}
	if ctx.Err() != nil {
		return changes, nil
	}
	sizes := walkRoots(cfg.Roots, home, w)
	if sizes == nil {
		return changes, nil
	}
	top = growth(sizes, cfg.Roots, home, baseline(st.Samples, now))
	if due {
		st.Samples = append(st.Samples, Sample{TS: now, Dirs: sizes})
	}
	return changes, top
}

// walkRoots sizes the declared roots two levels deep. A root that cannot be
// read completely is left out, so a partial walk never looks like a shrink.
func walkRoots(roots []string, home string, w Walker) map[string]int64 {
	var sizes map[string]int64
	for _, r := range roots {
		r = filepath.Clean(expandHome(r, home))
		if r == "/" || r == "." || !filepath.IsAbs(r) {
			continue
		}
		got, err := w.DirSizes(r, walkDepth)
		if err != nil {
			continue
		}
		if sizes == nil {
			sizes = map[string]int64{}
		}
		for k, v := range got {
			sizes[k] = v
		}
	}
	return sizes
}

func baseline(samples []Sample, now time.Time) *Sample {
	for i := len(samples) - 1; i >= 0; i-- {
		if now.Sub(samples[i].TS) >= growthBaseAge {
			return &samples[i]
		}
	}
	return nil
}

func growth(now map[string]int64, roots []string, home string, base *Sample) []Growth {
	if base == nil {
		return nil
	}
	isRoot := map[string]bool{}
	for _, r := range roots {
		isRoot[filepath.Clean(expandHome(r, home))] = true
	}
	var out []Growth
	for dir, size := range now {
		old := base.Dirs[dir] // a directory new since the baseline counts in full
		if isRoot[dir] || size <= old {
			continue
		}
		out = append(out, Growth{Dir: dir, Delta: size - old})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Delta != out[j].Delta {
			return out[i].Delta > out[j].Delta
		}
		return out[i].Dir < out[j].Dir
	})
	return out
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 4; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTP"[exp])
}

// Notify sends one notification for each rise to warn or crit. A fall or an
// unchanged level sends nothing.
func Notify(ctx context.Context, r execx.Runner, changes []Level, top []Growth) error {
	body := "No growth data yet (needs a week of samples)."
	if len(top) > 0 {
		parts := make([]string, 0, topGrowth)
		for i, g := range top {
			if i == topGrowth {
				break
			}
			parts = append(parts, fmt.Sprintf("%s +%s", g.Dir, humanBytes(g.Delta)))
		}
		body = "Growing fastest this week: " + strings.Join(parts, ", ")
	}
	var errs []error
	for _, c := range changes {
		if c.To == LevelOK || rank(c.To) <= rank(c.From) {
			continue
		}
		errs = append(errs, sleep.Send(ctx, r, sleep.Notification{
			Title: fmt.Sprintf("cairn: disk %s at %d%%", c.Dir, c.Pct), Body: body}))
	}
	return errors.Join(errs...)
}

// RecordChanges appends a disk.watch event per level change.
func RecordChanges(log events.Log, changes []Level) error {
	var errs []error
	boot, _ := events.CurrentBoot(log.Root)
	for _, c := range changes {
		errs = append(errs, log.Append(events.Event{TS: time.Now().UTC(), Boot: boot, Source: "disk-watch", Kind: events.KindDiskWatch,
			Data: map[string]any{"dir": c.Dir, "from": c.From, "to": c.To, "pct": c.Pct}}))
	}
	return errors.Join(errs...)
}
