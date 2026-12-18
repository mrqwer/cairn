package board

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/history"
)

// Event kinds recorded in the config history.
const (
	KindTask = "board.task"
	KindNote = "board.note"
)

// Store reads and writes the boards in Dir (<state>/board). Record, when
// set, is called under the lock after each write with the change, so the
// history keeps the writes in order; its error is returned (the write
// stays).
type Store struct {
	Root   fsx.Root
	Dir    string
	Record func(kind, summary string, change history.FileChange) error
	// Wait bounds how long a writer waits for the lock (0: 10 s).
	Wait time.Duration
}

// Dir is the boards' directory below state.
func Dir(state string) string { return filepath.Join(state, "board") }

// TasksPath and NotesPath are a board's files.
func (s Store) TasksPath(key string) string { return filepath.Join(s.Dir, key+".json") }
func (s Store) NotesPath(key string) string { return filepath.Join(s.Dir, key+".md") }

// real is Dir on disk (Root.Path; Dir itself with a zero Root).
func (s Store) real() string {
	if s.Root.Dir == "" {
		return s.Dir
	}
	return s.Root.Path(s.Dir)
}

func (s Store) read(p string, max int64) ([]byte, bool, error) {
	b, _, err := s.Root.ReadFileBeneath(s.real(), filepath.Base(p), max)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}

// Load is board key's tasks (an empty board when it has none yet).
func (s Store) Load(key string) (File, error) {
	if !ValidKey(key) {
		return File{}, fmt.Errorf("invalid board %q", key)
	}
	b, _, err := s.read(s.TasksPath(key), maxFile)
	if err != nil {
		return File{}, err
	}
	return decode(b, key)
}

// Notes is board key's notes ("" when it has none), at most max bytes
// (<= 0: MaxNotes); trunc reports that there was more.
func (s Store) Notes(key string, max int) (notes []byte, trunc bool, err error) {
	if !ValidKey(key) {
		return nil, false, fmt.Errorf("invalid board %q", key)
	}
	if max <= 0 {
		max = MaxNotes
	}
	b, _, err := s.read(s.NotesPath(key), int64(MaxNotes)+1)
	if err != nil {
		return nil, false, err
	}
	if len(b) > max {
		return b[:max], true, nil
	}
	return b, false, nil
}

// Lock takes the boards' write lock (waiting up to Wait); the returned
// func releases it.
func (s Store) Lock() (func(), error) { return Lock(s.real(), s.Wait) }

// Lock takes the write lock of the boards in dir, waiting up to wait (0:
// 10 s): writers and cairn undo take it, so their read-modify-writes never
// interleave.
func Lock(dir string, wait time.Duration) (func(), error) {
	if wait <= 0 {
		wait = 10 * time.Second
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) || time.Now().After(deadline) {
			_ = f.Close()
			if errors.Is(err, unix.EWOULDBLOCK) {
				return nil, errors.New("the project board is busy (another cairn is writing it); try again")
			}
			return nil, err
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// write puts data at p (0600, atomic) and records the change.
func (s Store) write(kind, summary, p string, before []byte, existed bool, after []byte) error {
	if err := os.MkdirAll(s.real(), 0o700); err != nil {
		return err
	}
	if err := s.Root.WriteAtomicBeneath(s.real(), filepath.Base(p), after, 0o600); err != nil {
		return err
	}
	if s.Record == nil {
		return nil
	}
	if err := s.Record(kind, summary, history.FileChange{Path: p, Before: before, BeforeExists: existed, After: after, AfterExists: true}); err != nil {
		return fmt.Errorf("saved %s but not recorded in history: %w", p, err)
	}
	return nil
}

// Update applies fn to board key's tasks under the lock and writes the
// result; fn returns the history summary of its change. An error from fn
// writes nothing.
func (s Store) Update(key string, fn func(f *File) (summary string, err error)) (File, error) {
	if !ValidKey(key) {
		return File{}, fmt.Errorf("invalid board %q", key)
	}
	unlock, err := s.Lock()
	if err != nil {
		return File{}, err
	}
	defer unlock()
	p := s.TasksPath(key)
	before, existed, err := s.read(p, maxFile)
	if err != nil {
		return File{}, err
	}
	f, err := decode(before, key)
	if err != nil {
		return File{}, err
	}
	summary, err := fn(&f)
	if err != nil {
		return File{}, err
	}
	after, err := encode(f)
	if err != nil {
		return File{}, err
	}
	if existed && bytes.Equal(before, after) {
		return f, nil
	}
	return f, s.write(KindTask, summary, p, before, existed, after)
}

// SetNotes replaces board key's notes with what fn makes of the current
// ones, under the lock; unchanged notes write nothing (changed false).
func (s Store) SetNotes(key, summary string, fn func(old []byte) ([]byte, error)) (changed bool, err error) {
	if !ValidKey(key) {
		return false, fmt.Errorf("invalid board %q", key)
	}
	unlock, err := s.Lock()
	if err != nil {
		return false, err
	}
	defer unlock()
	p := s.NotesPath(key)
	before, existed, err := s.read(p, int64(MaxNotes)+1)
	if err != nil {
		return false, err
	}
	after, err := fn(before)
	if err != nil {
		return false, err
	}
	if err := CheckNotes(after); err != nil {
		return false, err
	}
	if bytes.Equal(before, after) && (existed || len(after) == 0) {
		return false, nil
	}
	return true, s.write(KindNote, summary, p, before, existed, after)
}
