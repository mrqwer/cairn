package events

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/internal/fsx"
)

// The change bus (spec v3 §5): $RUNTIME/cairn/bus/seq is the number of the
// last change (replaced atomically) and bus/changes.jsonl the last
// RingSize changes. Every mutating cairn command bumps it once at exit;
// the web, the TUI and anything else that shows cairn's state watch seq
// and refetch what the new changes' kinds touch.

// Change kinds.
const (
	ChangeProject  = "project"
	ChangeWindow   = "window"
	ChangeConv     = "conv"
	ChangeAccount  = "account"
	ChangeSettings = "settings"
	ChangeUsage    = "usage"
	ChangeServer   = "server"
	ChangeTmux     = "tmux"
	ChangeHistory  = "history"
)

// ChangeKinds are every change kind, in the spec's order.
var ChangeKinds = []string{ChangeProject, ChangeWindow, ChangeConv, ChangeAccount, ChangeSettings,
	ChangeUsage, ChangeServer, ChangeTmux, ChangeHistory}

// RingSize is how many changes the ring keeps.
const RingSize = 1000

// pollEvery is the watch period where inotify is not available.
const pollEvery = 250 * time.Millisecond

// Change is one ring entry. IDs name what changed (empty: unspecified).
type Change struct {
	Seq  uint64    `json:"seq"`
	TS   time.Time `json:"ts"`
	Kind string    `json:"kind"`
	IDs  []string  `json:"ids,omitempty"`
}

const (
	seqFile  = "seq"
	ringFile = "changes.jsonl"
	lockFile = "lock"
)

// BusDir is the bus directory below runtime (xdg.Dirs.Runtime).
func BusDir(runtime string) string { return filepath.Join(runtime, "bus") }

// Bump records one change of kind and returns its seq.
func Bump(runtime, kind string, ids ...string) (uint64, error) {
	return bump(runtime, []Change{{Kind: kind, IDs: ids}})
}

// bump appends cs (one seq each) under the bus lock: the ring first, then
// seq, so a reader that sees a seq finds its change.
func bump(runtime string, cs []Change) (uint64, error) {
	for _, c := range cs {
		if !slices.Contains(ChangeKinds, c.Kind) {
			return 0, fmt.Errorf("bus: unknown change kind %q (one of %s)", c.Kind, strings.Join(ChangeKinds, ", "))
		}
	}
	dir, err := busDir(runtime)
	if err != nil {
		return 0, err
	}
	lf, err := os.OpenFile(filepath.Join(dir, lockFile), os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return 0, err
	}
	defer lf.Close() //nolint:errcheck // the lock only
	if err := unix.Flock(int(lf.Fd()), unix.LOCK_EX); err != nil {
		return 0, fmt.Errorf("bus: lock: %w", err)
	}
	lines, err := ringLines(dir)
	if err != nil {
		return 0, err
	}
	seq, err := readSeq(dir)
	if err != nil {
		return 0, err
	}
	if n := len(lines); n > 0 {
		var last Change
		if json.Unmarshal(lines[n-1], &last) == nil && last.Seq > seq {
			seq = last.Seq
		}
	}
	now := time.Now().UTC()
	for _, c := range cs {
		seq++
		c.Seq, c.TS = seq, now
		b, err := json.Marshal(c)
		if err != nil {
			return 0, err
		}
		lines = append(lines, b)
	}
	if len(lines) > RingSize {
		lines = lines[len(lines)-RingSize:]
	}
	root := fsx.Root{Dir: "/"}
	if err := root.WriteAtomic(filepath.Join(dir, ringFile), append(bytes.Join(lines, []byte("\n")), '\n'), 0o600); err != nil {
		return 0, err
	}
	if err := root.WriteAtomic(filepath.Join(dir, seqFile), []byte(strconv.FormatUint(seq, 10)+"\n"), 0o600); err != nil {
		return 0, err
	}
	return seq, nil
}

// busDir creates the bus directory (0700) and checks it is a real
// directory of this user, so nothing is written through a planted link or
// into another user's directory.
func busDir(runtime string) (string, error) {
	if !filepath.IsAbs(runtime) {
		return "", fmt.Errorf("bus: runtime dir %q is not absolute", runtime)
	}
	dir := BusDir(runtime)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		return "", fmt.Errorf("bus: %s is not a directory", dir)
	}
	if sys, ok := st.Sys().(*unix.Stat_t); ok && int(sys.Uid) != os.Geteuid() {
		return "", fmt.Errorf("bus: %s belongs to another user", dir)
	}
	return dir, nil
}

// ringLines is the ring's non-empty lines (a missing ring is empty).
func ringLines(dir string) ([][]byte, error) {
	b, err := os.ReadFile(filepath.Join(dir, ringFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out [][]byte
	for l := range bytes.SplitSeq(b, []byte("\n")) {
		if len(bytes.TrimSpace(l)) > 0 {
			out = append(out, l)
		}
	}
	return out, nil
}

// readSeq is the seq file's number (0 when missing or unreadable).
func readSeq(dir string) (uint64, error) {
	b, err := os.ReadFile(filepath.Join(dir, seqFile))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n, _ := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	return n, nil
}

// Seq is the number of the last change (0: none yet).
func Seq(runtime string) (uint64, error) { return readSeq(BusDir(runtime)) }

// Since returns the changes after seq after, oldest first. complete is
// false when some of them already left the ring (or the ring is gone):
// the reader then refetches everything.
func Since(runtime string, after uint64) (cs []Change, complete bool, err error) {
	dir := BusDir(runtime)
	lines, err := ringLines(dir)
	if err != nil {
		return nil, false, err
	}
	first := uint64(0)
	for _, l := range lines {
		var c Change
		if json.Unmarshal(l, &c) != nil {
			continue
		}
		if first == 0 {
			first = c.Seq
		}
		if c.Seq > after {
			cs = append(cs, c)
		}
	}
	if first == 0 {
		cur, err := readSeq(dir)
		return nil, cur <= after, err
	}
	return cs, first <= after+1, nil
}

// maxNoteIDs bounds the ids noted per kind; past it the change names none.
const maxNoteIDs = 64

// pending is what this process changed and has not announced yet.
var pending struct {
	sync.Mutex
	kinds []string
	ids   map[string][]string
	all   map[string]bool
}

// Note remembers that this process changed ids of kind; Flush announces
// it. Stores call it on every write, so a command bumps the bus once at
// exit however many records it wrote.
func Note(kind string, ids ...string) {
	pending.Lock()
	defer pending.Unlock()
	if pending.ids == nil {
		pending.ids, pending.all = map[string][]string{}, map[string]bool{}
	}
	if !slices.Contains(pending.kinds, kind) {
		pending.kinds = append(pending.kinds, kind)
	}
	if pending.all[kind] {
		return
	}
	for _, id := range ids {
		if slices.Contains(pending.ids[kind], id) {
			continue
		}
		if len(pending.ids[kind]) == maxNoteIDs {
			pending.all[kind], pending.ids[kind] = true, nil
			return
		}
		pending.ids[kind] = append(pending.ids[kind], id)
	}
}

// Flush bumps the bus with what Note collected (one change per kind) and
// forgets it; 0 when nothing was noted.
func Flush(runtime string) (uint64, error) {
	pending.Lock()
	var cs []Change
	for _, k := range pending.kinds {
		cs = append(cs, Change{Kind: k, IDs: pending.ids[k]})
	}
	pending.kinds, pending.ids, pending.all = nil, nil, nil
	pending.Unlock()
	if len(cs) == 0 {
		return 0, nil
	}
	return bump(runtime, cs)
}

// Watch sends the bus's seq each time it moves past from (once at the
// start too when it already has), until ctx ends; the channel then
// closes. A slow reader gets the latest seq only. It uses inotify on
// Linux and a 250 ms poll of seq elsewhere (or when inotify fails).
func Watch(ctx context.Context, runtime string, from uint64) (<-chan uint64, error) {
	return watch(ctx, runtime, from, false)
}

func watch(ctx context.Context, runtime string, from uint64, poll bool) (<-chan uint64, error) {
	dir, err := busDir(runtime)
	if err != nil {
		return nil, err
	}
	out := make(chan uint64, 1)
	var wake <-chan struct{}
	if !poll {
		wake = notify(ctx, dir)
	}
	go func() {
		defer close(out)
		last := from
		check := func() {
			s, err := readSeq(dir)
			if err != nil || s == last {
				return
			}
			last = s
			select {
			case <-out: // replaced by the newer seq
			default:
			}
			out <- s
		}
		var tick <-chan time.Time
		if wake == nil {
			t := time.NewTicker(pollEvery)
			defer t.Stop()
			tick = t.C
		}
		check()
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-wake:
				if !ok { // inotify failed: poll from now on
					wake = nil
					t := time.NewTicker(pollEvery)
					defer t.Stop()
					tick = t.C
				}
			case <-tick:
			}
			check()
		}
	}()
	return out, nil
}
