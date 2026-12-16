package conv

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"golang.org/x/sys/unix"
)

const (
	dataFile  = "conversations.jsonl"
	storeLock = ".store.lock"
	// compactBase holds the record file size after the last compaction.
	compactBase = ".compact-base"
)

// ErrNotFound is returned by Update for an unknown id.
var ErrNotFound = errors.New("conversation not found")

// Store is an append-only JSONL file of conversation records; a reader takes
// the last line per id. Dir is an absolute path resolved under Root.
type Store struct {
	Dir  string
	Root fsx.Root
}

func (s Store) path(name string) string { return s.Root.Path(s.Dir + "/" + name) }

func (s Store) ensureDir() error { return s.Root.MkdirAll(s.Dir, 0o700) }

// ErrNoChange, returned by an Update fn, means nothing is to be written;
// Update then returns the current record and no error.
var ErrNoChange = errors.New("no change")

var errNoWrite = errors.New("no write")

// ErrBusy is returned by TryUpdate when the store lock stayed taken.
var ErrBusy = errors.New("conversation store is busy")

// withLock runs fn holding the exclusive store lock (blocking).
func (s Store) withLock(fn func() error) error { return s.withLockWait(-1, fn) }

// withLockWait runs fn holding the exclusive store lock, waiting at most
// wait for it (blocking when wait < 0); a lock still taken is ErrBusy.
func (s Store) withLockWait(wait time.Duration, fn func() error) error {
	release, err := s.flock(storeLock, wait)
	if err != nil {
		return err
	}
	defer release()
	return fn()
}

// flock takes the exclusive flock on the file name in Dir, waiting at
// most wait for it (blocking when wait < 0); a lock still taken is
// ErrBusy.
func (s Store) flock(name string, wait time.Duration) (func(), error) {
	if err := s.ensureDir(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(s.path(name), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		if wait < 0 {
			err = unix.Flock(int(f.Fd()), unix.LOCK_EX)
		} else {
			err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
			if errors.Is(err, unix.EWOULDBLOCK) {
				if time.Now().After(deadline) {
					_ = f.Close()
					return nil, ErrBusy
				}
				time.Sleep(5 * time.Millisecond)
				continue
			}
		}
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	var once sync.Once
	return func() { once.Do(func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }) }, nil
}

// load is the visible view: the last record per id with its curated
// overlay applied; removed conversations are left out.
func (s Store) load() ([]Conversation, error) {
	recs, err := s.loadRaw()
	if err != nil {
		return nil, err
	}
	overlays, err := s.overlays()
	if err != nil {
		return nil, err
	}
	out := recs[:0]
	for _, c := range recs {
		if cu, ok := overlays[safeName(c.ID)+".json"]; ok {
			if cu.Removed {
				continue
			}
			cu.apply(&c)
		}
		out = append(out, c)
	}
	return out, nil
}

// loadRaw folds the file to the last record per id, in order of last write.
// Unparseable lines (including a truncated trailing one) are skipped.
func (s Store) loadRaw() ([]Conversation, error) {
	recs, _, err := s.scan()
	return recs, err
}

// scan is loadRaw plus the unparseable lines (a truncated tail left by a
// crash, a damaged record), which compaction keeps in DamagedFile.
func (s Store) scan() ([]Conversation, [][]byte, error) {
	data, err := os.ReadFile(s.path(dataFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	last := map[string]int{}
	var recs []Conversation
	var damaged [][]byte
	for _, line := range bytes.Split(data, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var c Conversation
		if json.Unmarshal(line, &c) != nil || c.ID == "" {
			damaged = append(damaged, line)
			continue
		}
		last[c.ID] = len(recs)
		recs = append(recs, c)
	}
	out := make([]Conversation, 0, len(last))
	for i, c := range recs {
		if last[c.ID] == i {
			out = append(out, c)
		}
	}
	return out, damaged, nil
}

// DamagedFile keeps the record lines compaction could not read, so a
// damaged record is never dropped unseen (cairn doctor reports them).
const DamagedFile = "conversations.damaged.jsonl"

// Damaged counts the unreadable record lines: those still in the record
// file and those compaction moved to DamagedFile (its path is returned).
func (s Store) Damaged() (int, string, error) {
	_, inData, err := s.scan()
	if err != nil {
		return 0, "", err
	}
	p := s.path(DamagedFile)
	b, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, p, err
	}
	return len(inData) + bytes.Count(b, []byte("\n")), p, nil
}

// appendLocked writes one record with a single write call. Caller holds the lock.
// Only the final byte is read, to heal a truncated tail left by a crash; a
// read error is returned rather than skipping that guard. Creating the file
// fsyncs the parent directory so the new entry survives a power loss.
func (s Store) appendLocked(c Conversation) error {
	c = c.forRecord()
	events.Note(events.ChangeConv, c.ID)
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	p := s.path(dataFile)
	_, statErr := os.Stat(p)
	created := errors.Is(statErr, os.ErrNotExist)
	f, err := os.OpenFile(p, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	fail := func(err error) error { _ = f.Close(); return err }
	st, err := f.Stat()
	if err != nil {
		return fail(err)
	}
	if st.Size() > 0 {
		var last [1]byte
		if _, err := f.ReadAt(last[:], st.Size()-1); err != nil {
			return fail(fmt.Errorf("read tail of %s: %w", dataFile, err))
		}
		// A crash can leave a truncated line without newline; start on a fresh line.
		if last[0] != '\n' {
			b = append([]byte{'\n'}, b...)
		}
	}
	if _, err := f.Write(b); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	if created {
		if err := syncDir(filepath.Dir(p)); err != nil {
			return err
		}
	}
	s.compactIfGrown(st.Size() + int64(len(b)))
	return nil
}

// compactSlack is how far the record file may grow past twice its size
// after the last compaction before it is compacted again.
const compactSlack = 16 << 10

// compactIfGrown compacts the record file (caller holds the lock) once it
// is more than twice its compacted size plus compactSlack, so a stream of
// updates (one per hook event) keeps it near one line per conversation and
// readers stay fast. The compacted size is a hint in a side file. A failed
// compaction is left for the next write: the record is already appended.
func (s Store) compactIfGrown(size int64) {
	var base int64
	if b, err := os.ReadFile(s.path(compactBase)); err == nil {
		base, _ = strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	}
	if size <= 2*base+compactSlack {
		return
	}
	_ = s.compactLocked()
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}

// Put appends c as the newest record for its id.
func (s Store) Put(c Conversation) error {
	if c.ID == "" {
		return errors.New("conversation id is empty")
	}
	return s.withLock(func() error { return s.appendLocked(c) })
}

// Get returns the latest record for id.
func (s Store) Get(id string) (Conversation, bool, error) {
	recs, err := s.load()
	if err != nil {
		return Conversation{}, false, err
	}
	for _, c := range recs {
		if c.ID == id {
			return c, true, nil
		}
	}
	return Conversation{}, false, nil
}

// List returns matching conversations sorted by id (creation order).
func (s Store) List(f Filter) ([]Conversation, error) {
	recs, err := s.load()
	if err != nil {
		return nil, err
	}
	var out []Conversation
	for _, c := range recs {
		if f.match(c) {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Update applies fn to the latest record under the store lock and appends the
// result. If fn fails nothing is written and the zero Conversation is
// returned. fn runs while the store lock is held and must not call any Store
// method: the flock is not reentrant and that would deadlock.
func (s Store) Update(id string, fn func(*Conversation) error) (Conversation, error) {
	return s.update(-1, id, fn)
}

// TryUpdate is Update waiting at most wait for the store lock; when it
// stays taken nothing is written and ErrBusy is returned. Hooks use it so a
// long compaction never stalls the tool.
func (s Store) TryUpdate(id string, wait time.Duration, fn func(*Conversation) error) (Conversation, error) {
	if wait < 0 {
		wait = 0
	}
	return s.update(wait, id, fn)
}

func (s Store) update(wait time.Duration, id string, fn func(*Conversation) error) (Conversation, error) {
	var res Conversation
	err := s.withLockWait(wait, func() error {
		recs, err := s.load()
		if err != nil {
			return err
		}
		found := false
		for _, c := range recs {
			if c.ID == id {
				res, found = c, true
				break
			}
		}
		if !found {
			return fmt.Errorf("%w: %s", ErrNotFound, id)
		}
		orig := res
		if err := fn(&res); err != nil {
			if errors.Is(err, ErrNoChange) {
				res = orig
				return errNoWrite
			}
			return err
		}
		res.ID = id
		return s.appendLocked(res)
	})
	if errors.Is(err, errNoWrite) {
		return res, nil
	}
	if err != nil {
		return Conversation{}, err
	}
	return res, nil
}

// Compact atomically rewrites the file keeping the last record per id.
// Records hidden by a removed overlay are kept so undo can restore them.
func (s Store) Compact() error { return s.withLock(s.compactLocked) }

func (s Store) compactLocked() error {
	recs, damaged, err := s.scan()
	if err != nil {
		return err
	}
	if len(damaged) > 0 {
		if err := s.keepDamaged(damaged); err != nil {
			return err
		}
	}
	var buf bytes.Buffer
	for _, c := range recs {
		b, err := json.Marshal(c)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if err := s.Root.WriteAtomic(s.Dir+"/"+dataFile, buf.Bytes(), 0o600); err != nil {
		return err
	}
	return os.WriteFile(s.path(compactBase), []byte(strconv.Itoa(buf.Len())), 0o600)
}

// keepDamaged appends the unreadable lines to DamagedFile before a
// compaction rewrites the record file without them.
func (s Store) keepDamaged(lines [][]byte) error {
	f, err := os.OpenFile(s.path(DamagedFile), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	for _, l := range lines {
		if _, err := f.Write(append(l, '\n')); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewID returns a 26-character ULID: 48-bit millisecond timestamp then 80
// random bits, Crockford base32, so ids sort by creation time. A nil rand uses
// crypto/rand.
func NewID(now time.Time, r io.Reader) string {
	if r == nil {
		r = rand.Reader
	}
	var b [16]byte
	ms := uint64(now.UnixMilli())
	for i := 0; i < 6; i++ {
		b[i] = byte(ms >> (8 * (5 - i)))
	}
	if _, err := io.ReadFull(r, b[6:]); err != nil {
		panic("conv: random source failed: " + err.Error())
	}
	// 128 bits -> 26 groups of 5 bits (2 leading zero bits).
	out := make([]byte, 26)
	var acc, bits uint
	idx := 25
	for i := 15; i >= 0; i-- {
		acc |= uint(b[i]) << bits
		bits += 8
		for bits >= 5 {
			out[idx] = crockford[acc&31]
			idx--
			acc >>= 5
			bits -= 5
		}
	}
	if idx == 0 {
		out[0] = crockford[acc&31]
	}
	return string(out)
}

// Txn runs fn under the store lock with every visible record (as List with
// archived ones, in no particular order) and appends the records fn
// returns, which must be existing ids. A decision over several records
// (the concurrency queue) is made this way so no other process changes
// them in between. fn must not call Store methods (the lock is not
// reentrant); an error from fn writes nothing.
func (s Store) Txn(fn func(all []Conversation) ([]Conversation, error)) error {
	return s.TxnWait(-1, fn)
}

// TxnWait is Txn waiting at most wait for the store lock (blocking when
// wait < 0); a lock still taken is ErrBusy and nothing runs.
func (s Store) TxnWait(wait time.Duration, fn func(all []Conversation) ([]Conversation, error)) error {
	return s.withLockWait(wait, func() error {
		recs, err := s.load()
		if err != nil {
			return err
		}
		known := make(map[string]bool, len(recs))
		for _, c := range recs {
			known[c.ID] = true
		}
		out, err := fn(append([]Conversation(nil), recs...))
		if err != nil {
			return err
		}
		for _, c := range out {
			if !known[c.ID] {
				return fmt.Errorf("%w: %s", ErrNotFound, c.ID)
			}
		}
		for _, c := range out {
			if err := s.appendLocked(c); err != nil {
				return err
			}
		}
		return nil
	})
}

// NativeIDs returns the native ids recorded for tool, including those of
// removed conversations (so an import never brings them back).
func (s Store) NativeIDs(tool string) (map[string]bool, error) {
	recs, err := s.loadRaw()
	if err != nil {
		return nil, err
	}
	return nativeIDs(recs, tool), nil
}

func nativeIDs(recs []Conversation, tool string) map[string]bool {
	out := map[string]bool{}
	for _, c := range recs {
		if c.Tool == tool && c.NativeID != "" {
			out[c.NativeID] = true
		}
	}
	return out
}

// InsertNew appends, under the store lock, those of cs whose tool and
// native id are not recorded yet (removed conversations included, and the
// first of duplicates within cs) and returns them. Entries without a native
// id or an id are never written. Two concurrent imports cannot record the
// same native conversation twice.
func (s Store) InsertNew(cs []Conversation) ([]Conversation, error) {
	var added []Conversation
	err := s.withLock(func() error {
		recs, err := s.loadRaw()
		if err != nil {
			return err
		}
		known := map[string]map[string]bool{}
		for _, c := range cs {
			if c.ID == "" || c.NativeID == "" {
				continue
			}
			k, ok := known[c.Tool]
			if !ok {
				k = nativeIDs(recs, c.Tool)
				known[c.Tool] = k
			}
			if k[c.NativeID] {
				continue
			}
			if err := s.appendLocked(c); err != nil {
				return err
			}
			k[c.NativeID] = true
			added = append(added, c)
		}
		return nil
	})
	return added, err
}
