// Package history implements cairn's private append-only history of config
// changes, with file snapshots so a change can be undone or restored.
//
// The AllowedRoots guard is defence in depth for a user-owned config
// directory: paths are cleaned and must be strict descendants of a root, but
// symlinked intermediate directories inside the roots are followed (except
// below a Confined root), and a root of "/" allows everything. Undo and
// Restore write new files with mode 0644.
package history

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v4/internal/fsx"
)

// Event kinds recorded by Undo and Restore.
const (
	KindUndo    = "undo"
	KindRestore = "restore"
	// KindDamaged marks where an unreadable line was: the line itself is
	// kept in the damaged file (DamagedPath); its id, when readable, stays
	// taken. It is neither undone nor restored, and a bare undo stops at it.
	KindDamaged = "damaged"
)

// ErrDamaged is returned by Undo and Restore for a damaged event.
var ErrDamaged = errors.New("history: the event is damaged")

// ErrConflict is returned by Undo when a file is neither at the event's After
// nor at its Before state.
var ErrConflict = errors.New("history: files changed since the event")

// ErrAlreadyApplied is returned by Undo when the event is already undone.
var ErrAlreadyApplied = errors.New("history: already undone")

// ErrRecordOnly is returned by Undo and Restore for an event that only
// records what happened (RecordOnly).
var ErrRecordOnly = errors.New("history: not undoable: it records keys sent to an agent's pane")

// RecordOnly reports whether events of kind only record that something
// happened outside any file (an approval, a denial or a reply typed into
// an agent's pane): there is nothing to undo or restore, and a bare undo
// skips them.
func RecordOnly(kind string) bool {
	switch kind {
	case "agent.approve", "agent.deny", "agent.send":
		return true
	}
	return false
}

// FileChange is a snapshot of one file before and after a change. Path is
// absolute. Before and After are base64 in JSON.
type FileChange struct {
	Path         string `json:"path"`
	Before       []byte `json:"before"`
	After        []byte `json:"after"`
	BeforeExists bool   `json:"before_exists"`
	AfterExists  bool   `json:"after_exists"`
}

// Event is one history record. ID is a zero-padded sequence (000001, ...):
// the number of valid events already in the file plus one at append time. IDs
// are unique and ordered per history file. Ops is a module's own record of
// what the event changed (config.* events: targets, keys and value hashes,
// never values); events without it omit the key, as before it existed.
// Origin is the surface that made the change ("tui" or "web"); events made
// at the CLI, and every event recorded before it existed, omit the key.
type Event struct {
	ID      string          `json:"id"`
	TS      time.Time       `json:"ts"`
	Kind    string          `json:"kind"`
	Summary string          `json:"summary"`
	Files   []FileChange    `json:"files"`
	Ops     json.RawMessage `json:"ops,omitempty"`
	Origin  string          `json:"origin,omitempty"`
}

// UndoHook computes the undo of event e for one kind of events (keyed by
// kind prefix in Store.UndoHooks) instead of the whole-file inverse. cur
// reads a file's present content the way Undo does (allowed roots only,
// confined below a Confined root). The hook must not write.
type UndoHook func(e Event, cur func(path string) ([]byte, bool, error)) (UndoPlan, error)

// UndoPlan is what an UndoHook decided. Files are written (Before is the
// content the hook read: compared again before writing, a file that differs
// becomes a conflict), Native runs after the file writes, Ops is recorded
// on the undo event, and Conflicts name the targets left alone because
// someone else changed them.
type UndoPlan struct {
	Files     []FileChange
	Ops       json.RawMessage
	Conflicts []string
	// Refused are targets the hook will not write back for a reason other
	// than a change since the event, each with that reason and its fix
	// (config hub: executable content not approved now).
	Refused []string
	Native  func() error
	// FinalOps, when set, is called after Native and replaces Ops: what
	// was really undone (a failed native step is left out). An undo that
	// wrote no file and has no final ops records no event, so the event
	// can be undone again once the tool works.
	FinalOps func() json.RawMessage
}

// ErrRefused is returned by Undo when the undo hook refused every target
// it did not undo for a reason of its own (UndoPlan.Refused).
var ErrRefused = errors.New("history: not undone")

// PartialError is returned by Undo, together with the recorded undo event,
// when an undo hook undid part of an event and left the Conflicts (and the
// Refused targets) alone. With nothing undone it is returned without an
// event.
type PartialError struct {
	ID        string
	Conflicts []string
	Refused   []string
}

func (e *PartialError) Error() string {
	var parts []string
	if len(e.Refused) > 0 {
		parts = append(parts, fmt.Sprintf("%v: %s", ErrRefused, strings.Join(e.Refused, "; ")))
	}
	if len(e.Conflicts) > 0 {
		parts = append(parts, fmt.Sprintf("%v: %s", ErrConflict, strings.Join(e.Conflicts, ", ")))
	}
	return fmt.Sprintf("%s; the rest of event %s is undone; run cairn history restore <id> to put a target back",
		strings.Join(parts, "; "), e.ID)
}

// Unwrap makes a PartialError an ErrConflict.
func (e *PartialError) Unwrap() error { return ErrConflict }

// NativeError is returned by Undo, together with the recorded undo event,
// when an undo hook's Native step failed after the files were written.
type NativeError struct {
	ID  string // the event being undone
	Err error
}

func (e *NativeError) Error() string {
	return fmt.Sprintf("history: undo of event %s: native step failed: %v", e.ID, e.Err)
}

func (e *NativeError) Unwrap() error { return e.Err }

// Store is an append-only JSONL history file at Path under Root (mode 0600).
// Undo and Restore only write paths inside AllowedRoots; with none, they
// refuse every path. Below a Confined root (the knowledge root, which may be
// a synced vault other programs write to) they read, write and remove
// relative to that root without following any symlink inside it.
type Store struct {
	Root         fsx.Root
	Path         string
	AllowedRoots []string
	Confined     []string
	// Private are roots whose files Undo and Restore write with mode 0600
	// (cairn's own private state, such as the project boards).
	Private []string
	// Lock, when set, is taken by Undo and Restore before anything else (the
	// CLI passes the knowledge write lock with its bounded wait), so they
	// never race a cairn writer; its error is returned as is.
	Lock func() (release func(), err error)
	// UndoHooks, keyed by event kind prefix ("config."), undo the matching
	// events per entry (the longest matching prefix wins); every other kind
	// is undone whole-file.
	UndoHooks map[string]UndoHook
	// KindRoots, keyed by event kind prefix, are further roots (allowed and
	// confined) for Undo and Restore of the matching events only: of an
	// event of that kind, or of an undo or restore event that reverted one.
	// They are loaded only then. A path with a ".git" component below one
	// is refused.
	KindRoots map[string]RootsFunc
	// KindGuards, keyed by event kind prefix, further check every path of
	// an event of that kind (or of an undo or restore event that reverted
	// one) for Undo and Restore, after the root checks: the config hub
	// allows only paths a currently enabled target produces. They are
	// loaded only then.
	KindGuards map[string]GuardFunc
	// RestoreChecks, keyed by event kind prefix, may refuse the Restore of
	// a whole event of that kind (or of an undo or restore that reverted
	// one) before anything is written, and the Undo of an undo or restore
	// event that reverted one (checked as an event whose After states are
	// the whole files that undo writes back): the config hub refuses an
	// event recorded without ops on a structured or executable target, and
	// executable content without a current approval.
	RestoreChecks map[string]func(Event) error
	// Origin is recorded on every event this store appends, undo and
	// restore events included ("" records none).
	Origin string
	// Notify, when set, is told of every event this store appended, undo
	// and restore events included (the CLI announces them on the bus).
	Notify func(Event)

	kindRoots  []string             // the KindRoots in force (set by scoped)
	kindGuards []func(string) error // the KindGuards in force (set by scoped)
	hints      []string             // why some KindRoots could not be loaded
}

// RootsFunc returns the roots of an event kind; hint, when set, says why
// some could not be resolved and is added to an "outside the allowed
// roots" refusal.
type RootsFunc func() (roots []string, hint error)

// GuardFunc loads a path check of an event kind: the returned func refuses
// a path with the reason.
type GuardFunc func() func(path string) error

// ErrRootMissing is returned by Undo and Restore when a confined root does
// not exist (an unmounted or moved vault): nothing is recreated.
var ErrRootMissing = errors.New("history: root is missing")

// maxConfinedRead bounds a snapshot read below a confined root.
const maxConfinedRead = 64 << 20

// header is the cheap per-line view used to scan the file without
// materialising snapshots.
type header struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Summary string `json:"summary"`
}

// scanPath streams the valid lines of the history file (a missing file is
// empty). Lines of any length are supported; unparsable lines are skipped.
func (s Store) scanPath(fn func(h header, line []byte)) error {
	return s.scanAll(func(_ int, h header, line []byte, ok bool) {
		if ok {
			fn(h, line)
		}
	})
}

// scanAll streams every non-empty line with its number (from 1) and
// whether it parses as an event.
func (s Store) scanAll(fn func(n int, h header, line []byte, ok bool)) error {
	f, err := os.Open(s.Root.Path(s.Path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck // read only
	br := bufio.NewReader(f)
	for n := 1; ; n++ {
		line, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var h header
			ok := json.Unmarshal(line, &h) == nil && h.ID != ""
			fn(n, h, line, ok)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// idRe finds the id still readable in a damaged line.
var idRe = regexp.MustCompile(`"id"\s*:\s*"(\d+)"`)

// DamagedPath is where unreadable history lines are kept
// (history.damaged.jsonl beside history.jsonl).
func (s Store) DamagedPath() string {
	return strings.TrimSuffix(s.Path, ".jsonl") + ".damaged.jsonl"
}

// Damage is what Damaged found.
type Damage struct {
	// Lines are the numbers of the lines that do not parse (not yet moved
	// aside: the next write moves them).
	Lines []int
	// Newest: the last line of the file is one of them, or a damaged event.
	Newest bool
	// Marked counts damaged events (lines already moved aside).
	Marked int
}

// Damaged scans for unreadable lines and damaged events.
func (s Store) Damaged() (Damage, error) {
	var d Damage
	err := s.scanAll(func(n int, h header, _ []byte, ok bool) {
		switch {
		case !ok:
			d.Lines = append(d.Lines, n)
			d.Newest = true
		case h.Kind == KindDamaged:
			d.Marked++
			d.Newest = true
		default:
			d.Newest = false
		}
	})
	return d, err
}

// prepareLocked reads the file once under the flock. It returns the next id
// (max numeric id of every event, a damaged line's readable id included,
// +1, so no id is ever reused) and moves unreadable lines to DamagedPath
// (appended, fsynced first), rewriting the file with a damaged event in
// place of each so a bare undo stops there. A damaged event keeps the
// line's readable id unless a readable event or another damaged line has it
// too; then it gets a fresh id and its summary names the original. On
// repair the file is replaced, so the caller must lock again (lock checks
// the inode). A failed repair comes back as repairErr with next still
// valid: the caller appends anyway and the next write tries again.
func (s Store) prepareLocked() (next string, repaired bool, repairErr, err error) {
	type damagedLine struct {
		at, n int // index in lines, line number
		id    string
	}
	var lines [][]byte
	var bad []damagedLine
	used := map[string]int{}
	maxID := 0
	err = s.scanAll(func(n int, h header, line []byte, ok bool) {
		id := h.ID
		if !ok {
			id = ""
			if m := idRe.FindSubmatch(line); m != nil {
				id = string(m[1])
			}
			bad = append(bad, damagedLine{at: len(lines), n: n, id: id})
		}
		if id != "" {
			used[id]++
		}
		if v, err := strconv.Atoi(id); err == nil && v > maxID {
			maxID = v
		}
		lines = append(lines, bytes.TrimRight(line, "\n"))
	})
	next = fmt.Sprintf("%06d", maxID+1)
	if err != nil || len(bad) == 0 {
		return next, false, nil, err
	}
	var kept bytes.Buffer
	fresh := maxID
	now := time.Now().UTC().Truncate(time.Second)
	for _, d := range bad {
		kept.Write(lines[d.at])
		kept.WriteByte('\n')
		sum := fmt.Sprintf("unreadable line %d, kept in %s", d.n, filepath.Base(s.DamagedPath()))
		id := d.id
		if id == "" || used[id] > 1 {
			fresh++
			if id != "" {
				sum += fmt.Sprintf("; it had id %s, which another event has", id)
			}
			id = fmt.Sprintf("%06d", fresh)
		}
		b, _ := json.Marshal(Event{ID: id, TS: now, Kind: KindDamaged, Summary: sum})
		lines[d.at] = b
	}
	if err := s.keepDamagedLines(kept.Bytes()); err != nil {
		return next, false, err, nil
	}
	if err := s.Root.WriteAtomic(s.Path, append(bytes.Join(lines, []byte("\n")), '\n'), 0o600); err != nil {
		return next, false, err, nil
	}
	return fmt.Sprintf("%06d", fresh+1), true, nil, nil
}

// keepDamagedLines appends b to DamagedPath and fsyncs.
func (s Store) keepDamagedLines(b []byte) error {
	kf, err := os.OpenFile(s.Root.Path(s.DamagedPath()), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if _, err := kf.Write(b); err != nil {
		_ = kf.Close()
		return err
	}
	if err := kf.Sync(); err != nil {
		_ = kf.Close()
		return err
	}
	return kf.Close()
}

// lock takes the exclusive flock on the lock file next to the history
// (<Path>.lock), opens the history file (creating it 0600) and returns the
// next event id; the returned func releases both. Unreadable lines are moved
// aside before the caller writes. If moving them fails the caller still
// writes (the record is never lost) and the next write tries again; cairn
// doctor's History row names the lines left.
//
// The separate lock file lets a repair replace the history file while the
// lock is held, which Windows refuses for a file that is open. On Unix the
// history file itself is flocked too, as cairn before v4.1 did, so an older
// cairn still running excludes this one and the reverse.
func (s Store) lock() (*os.File, func(), string, error) {
	if err := s.Root.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return nil, nil, "", err
	}
	lf, err := fsx.OpenNoFollow(s.Root.Path(s.Path+".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, nil, "", err
	}
	if err := fsx.Flock(lf, fsx.LockEx); err != nil {
		_ = lf.Close()
		return nil, nil, "", fmt.Errorf("lock history: %w", err)
	}
	release := func() { _ = fsx.Flock(lf, fsx.LockUn); _ = lf.Close() }
	f, unlock, next, err := s.lockData()
	if err != nil {
		release()
		return nil, nil, "", err
	}
	return f, func() { unlock(); release() }, next, nil
}

// lockData opens the history file for appending under the lock file's
// flock and repairs it first (see lock).
func (s Store) lockData() (*os.File, func(), string, error) {
	open := func() (*os.File, error) {
		return os.OpenFile(s.Root.Path(s.Path), os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o600)
	}
	if runtime.GOOS == "windows" {
		// No older cairn ever locked the history file here: repair with
		// the file closed, then open it.
		next, _, _, err := s.prepareLocked()
		if err != nil {
			return nil, nil, "", err
		}
		f, err := open()
		if err != nil {
			return nil, nil, "", err
		}
		return f, func() { _ = f.Close() }, next, nil
	}
	for range 10 {
		f, err := open()
		if err != nil {
			return nil, nil, "", err
		}
		if err := fsx.Flock(f, fsx.LockEx); err != nil {
			_ = f.Close()
			return nil, nil, "", fmt.Errorf("lock history: %w", err)
		}
		unlock := func() { _ = fsx.Flock(f, fsx.LockUn); _ = f.Close() }
		held, err1 := f.Stat()
		now, err2 := os.Stat(s.Root.Path(s.Path))
		if err1 != nil || err2 != nil || !os.SameFile(held, now) {
			unlock()
			continue
		}
		next, repaired, _, err := s.prepareLocked()
		if err != nil {
			unlock()
			return nil, nil, "", err
		}
		if repaired {
			unlock()
			continue
		}
		return f, unlock, next, nil
	}
	return nil, nil, "", errors.New("history: the file keeps changing under the lock; try again")
}

// Append records an event and fsyncs. The file is locked exclusively while the
// next ID is computed and the line written, so concurrent processes never
// produce the same ID. IDs are unique and ordered per file. A torn trailing
// line is terminated first so the new record is not merged into it. Kind
// "undo" is refused: only Undo writes undo events (they carry the
// "undo <id>: ..." summary UndoneIDs relies on).
func (s Store) Append(kind, summary string, files []FileChange) (Event, error) {
	return s.AppendOps(kind, summary, files, nil)
}

// AppendOps is Append with the module's ops recorded on the event (nil
// records none).
func (s Store) AppendOps(kind, summary string, files []FileChange, ops json.RawMessage) (Event, error) {
	if kind == KindUndo {
		return Event{}, errors.New("history: undo events are written by Undo only")
	}
	f, unlock, id, err := s.lock()
	if err != nil {
		return Event{}, err
	}
	defer unlock()
	return s.appendLocked(f, id, kind, summary, files, ops)
}

// appendLocked appends while the caller holds the flock on f.
func (s Store) appendLocked(f *os.File, id, kind, summary string, files []FileChange, ops json.RawMessage) (Event, error) {
	e := Event{ID: id, TS: time.Now().UTC().Truncate(time.Second), Kind: kind, Summary: summary, Files: files, Ops: ops, Origin: s.Origin}
	b, err := json.Marshal(e)
	if err != nil {
		return Event{}, fmt.Errorf("marshal event: %w", err)
	}
	b = append(b, '\n')
	st, err := f.Stat()
	if err != nil {
		return Event{}, err
	}
	if st.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, st.Size()-1); err != nil {
			return Event{}, err
		}
		if last[0] != '\n' {
			b = append([]byte{'\n'}, b...)
		}
	}
	if _, err := f.Write(b); err != nil {
		return Event{}, err
	}
	if err := f.Sync(); err != nil {
		return Event{}, err
	}
	if s.Notify != nil {
		s.Notify(e)
	}
	return e, nil
}

// List returns events newest first; limit <= 0 returns all. Only the returned
// events are fully decoded.
func (s Store) List(limit int) ([]Event, error) {
	var lines [][]byte
	if err := s.scanPath(func(_ header, line []byte) { lines = append(lines, line) }); err != nil {
		return nil, err
	}
	var evs []Event
	for i := len(lines) - 1; i >= 0 && (limit <= 0 || len(evs) < limit); i-- {
		var e Event
		if json.Unmarshal(lines[i], &e) == nil {
			evs = append(evs, e)
		}
	}
	return evs, nil
}

// Get returns the event with the given id, decoding only that event.
func (s Store) Get(id string) (Event, error) {
	e, _, err := s.find(id)
	return e, err
}

// undoTarget returns the id an undo event reverted ("undo <id>: ..." as
// recorded by Undo); ok is false for any other event.
func undoTarget(kind, summary string) (string, bool) {
	if kind != KindUndo {
		return "", false
	}
	return revertedID(kind, summary)
}

// revertedID returns the id named by an undo or restore event's summary
// ("<kind> <id>: ...").
func revertedID(kind, summary string) (string, bool) {
	rest, ok := strings.CutPrefix(summary, kind+" ")
	if !ok {
		return "", false
	}
	id, _, ok := strings.Cut(rest, ": ")
	return id, ok && id != ""
}

// UndoneIDs returns the ids of the events in evs that an undo event in evs
// reverted.
func UndoneIDs(evs []Event) map[string]bool {
	out := map[string]bool{}
	for _, e := range evs {
		if id, ok := undoTarget(e.Kind, e.Summary); ok {
			out[id] = true
		}
	}
	return out
}

// find returns event id and whether an undo event for it is recorded.
func (s Store) find(id string) (Event, bool, error) {
	var found []byte
	undone := false
	err := s.scanPath(func(h header, line []byte) {
		if h.ID == id && found == nil {
			found = line
		}
		if t, ok := undoTarget(h.Kind, h.Summary); ok && t == id {
			undone = true
		}
	})
	if err != nil {
		return Event{}, false, err
	}
	var e Event
	if found == nil || json.Unmarshal(found, &e) != nil {
		return Event{}, false, fmt.Errorf("history: event %q not found", id)
	}
	return e, undone, nil
}

// OriginKind is the kind of the event e reverts, following undo and
// restore events back; e's own kind for any other event.
func (s Store) OriginKind(e Event) string { return s.originKind(e) }

// originKind is the kind of the event e reverts, following undo and
// restore events back (bounded); e's own kind for any other event.
func (s Store) originKind(e Event) string {
	kind, summary := e.Kind, e.Summary
	for range 64 {
		if kind != KindUndo && kind != KindRestore {
			return kind
		}
		id, ok := revertedID(kind, summary)
		if !ok {
			return kind
		}
		t, _, err := s.find(id)
		if err != nil {
			return kind
		}
		kind, summary = t.Kind, t.Summary
	}
	return kind
}

// scoped is s with the KindRoots of kind loaded and in force.
func (s Store) scoped(kind string) Store {
	for prefix, roots := range s.KindRoots {
		if prefix == "" || roots == nil || !strings.HasPrefix(kind, prefix) {
			continue
		}
		rs, hint := roots()
		s.AllowedRoots = append(slices.Clone(s.AllowedRoots), rs...)
		s.Confined = append(slices.Clone(s.Confined), rs...)
		s.kindRoots = append(slices.Clone(s.kindRoots), rs...)
		if hint != nil {
			s.hints = append(slices.Clone(s.hints), hint.Error())
		}
	}
	for prefix, g := range s.KindGuards {
		if prefix == "" || g == nil || !strings.HasPrefix(kind, prefix) {
			continue
		}
		if check := g(); check != nil {
			s.kindGuards = append(slices.Clone(s.kindGuards), check)
		}
	}
	return s
}

// sep is the OS path separator ("/" on Unix).
const sep = string(filepath.Separator)

// below reports whether c lies strictly below root r.
func below(c, r string) (rest string, ok bool) {
	r = filepath.Clean(r)
	rest, ok = strings.CutPrefix(c, strings.TrimSuffix(r, sep)+sep)
	return rest, ok && rest != ""
}

// guard returns the cleaned form of p, or why it may not be written: it
// must be absolute, free of "..", a strict descendant of an allowed root
// (compared on path boundaries; the root itself is refused), and have no
// ".git" component below a kind root. Callers must use the returned
// cleaned path, never the raw one.
func (s Store) guard(p string) (string, error) {
	outside := errors.New("outside the allowed roots")
	if len(s.hints) > 0 {
		outside = fmt.Errorf("outside the allowed roots (some roots could not be resolved: %s)", strings.Join(s.hints, "; "))
	}
	if !filepath.IsAbs(p) {
		return "", outside
	}
	for _, el := range strings.Split(filepath.ToSlash(p), "/") {
		if el == ".." {
			return "", outside
		}
	}
	c := filepath.Clean(p)
	for _, r := range s.kindRoots {
		if rest, ok := below(c, r); ok && slices.Contains(strings.Split(filepath.ToSlash(rest), "/"), ".git") {
			return "", errors.New("inside a .git directory")
		}
	}
	for _, r := range s.AllowedRoots {
		if _, ok := below(c, r); ok {
			for _, check := range s.kindGuards {
				if err := check(c); err != nil {
					return "", err
				}
			}
			return c, nil
		}
	}
	return "", outside
}

// allowed is guard as a boolean.
func (s Store) allowed(p string) (string, bool) {
	c, err := s.guard(p)
	return c, err == nil
}

// checkPaths validates every path of e and rewrites them to cleaned form.
func (s Store) checkPaths(e Event) (Event, error) {
	files := make([]FileChange, len(e.Files))
	for i, f := range e.Files {
		c, err := s.guard(f.Path)
		if err != nil {
			return e, fmt.Errorf("history: refusing path %q in event %s: %w", f.Path, e.ID, err)
		}
		f.Path = c
		files[i] = f
	}
	e.Files = files
	return e, nil
}

// confined returns the confined root p lies strictly below (the longest
// one) and p relative to it.
func (s Store) confined(p string) (base, rel string, ok bool) {
	for _, r := range s.Confined {
		r = filepath.Clean(r)
		if rest, found := strings.CutPrefix(p, strings.TrimSuffix(r, sep)+sep); found && rest != "" && len(r) > len(base) {
			base, rel, ok = r, filepath.ToSlash(rest), true
		}
	}
	return s.Root.Path(base), rel, ok
}

// confinedBase checks that a confined root is an existing directory. A
// kind root (a tool base) gets the generic wording, the others (the
// knowledge roots) the vault one.
func (s Store) confinedBase(base string) error {
	st, err := os.Stat(base)
	if err == nil && st.IsDir() {
		return nil
	}
	for _, r := range s.kindRoots {
		if s.Root.Path(filepath.Clean(r)) == base {
			return fmt.Errorf("%w: base directory %s does not exist; is the volume mounted?", ErrRootMissing, base)
		}
	}
	return fmt.Errorf("%w: %s; not undoing (is the vault mounted?)", ErrRootMissing, base)
}

// current reads the file's present content and existence.
func (s Store) current(p string) ([]byte, bool, error) {
	if base, rel, ok := s.confined(p); ok {
		if err := s.confinedBase(base); err != nil {
			return nil, false, err
		}
		b, _, err := s.Root.ReadFileBeneath(base, rel, maxConfinedRead)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		if err != nil {
			return nil, false, err
		}
		return b, true, nil
	}
	b, err := s.Root.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}

func (s Store) put(p string, data []byte, exists bool) error {
	if base, rel, ok := s.confined(p); ok {
		if err := s.confinedBase(base); err != nil {
			return err
		}
		if !exists {
			return s.Root.RemoveBeneath(base, rel)
		}
		return s.Root.WriteAtomicBeneath(base, rel, data, 0o644)
	}
	if !exists {
		return s.Root.Remove(p)
	}
	perm := fs.FileMode(0o644)
	for _, r := range s.Private {
		if _, ok := below(filepath.Clean(p), filepath.Clean(r)); ok {
			perm = 0o600
			if err := s.Root.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				return err
			}
		}
	}
	return s.Root.WriteAtomic(p, data, perm)
}

func at(cur []byte, exists bool, want []byte, wantExists bool) bool {
	return exists == wantExists && (!exists || bytes.Equal(cur, want))
}

// Undo applies the inverse of event id under the history flock. A file at the
// event's After state is reverted; one already at Before counts as reverted
// (so re-running after a crash completes the undo); anything else is an
// ErrConflict naming the paths, with nothing written. If a write fails the
// files already written are rolled back best-effort. The reversed changes are
// recorded as an "undo" event; if only that append fails, the files stay
// reverted and a re-run completes and records it. When every file is already
// reverted and an undo of id is recorded, ErrAlreadyApplied is returned.
func (s Store) Undo(id string) (Event, error) {
	if s.Lock != nil {
		release, err := s.Lock()
		if err != nil {
			return Event{}, err
		}
		defer release()
	}
	f, unlock, next, err := s.lock()
	if err != nil {
		return Event{}, err
	}
	defer unlock()
	e, undone, err := s.find(id)
	if err != nil {
		return Event{}, err
	}
	if e.Kind == KindDamaged {
		return Event{}, fmt.Errorf("%w: %s (%s)", ErrDamaged, id, e.Summary)
	}
	if RecordOnly(e.Kind) {
		return Event{}, ErrRecordOnly
	}
	origin := s.originKind(e)
	s = s.scoped(origin)
	if e, err = s.checkPaths(e); err != nil {
		return Event{}, err
	}
	// Undoing an undo or restore event writes whole files back, as a
	// restore of the original would: the original kind's RestoreChecks
	// judge those writes (the event with each file's Before as its After).
	if origin != e.Kind {
		rev := e
		rev.Files = make([]FileChange, len(e.Files))
		for i, c := range e.Files {
			rev.Files[i] = FileChange{Path: c.Path, Before: c.After, After: c.Before, BeforeExists: c.AfterExists, AfterExists: c.BeforeExists}
		}
		for prefix, check := range s.RestoreChecks {
			if prefix != "" && check != nil && strings.HasPrefix(origin, prefix) {
				if err := check(rev); err != nil {
					return Event{}, err
				}
			}
		}
	}
	if hook := s.hookFor(e.Kind); hook != nil {
		return s.undoWithHook(f, next, e, undone, hook)
	}
	var conflicts []string
	var todo []FileChange
	rev := make([]FileChange, 0, len(e.Files))
	for _, c := range e.Files {
		cur, exists, err := s.current(c.Path)
		if err != nil {
			return Event{}, err
		}
		switch {
		case at(cur, exists, c.After, c.AfterExists):
			ch := FileChange{Path: c.Path, Before: cur, After: c.Before, BeforeExists: exists, AfterExists: c.BeforeExists}
			rev = append(rev, ch)
			todo = append(todo, ch)
		case at(cur, exists, c.Before, c.BeforeExists):
			rev = append(rev, FileChange{Path: c.Path, Before: c.After, After: c.Before, BeforeExists: c.AfterExists, AfterExists: c.BeforeExists})
		default:
			conflicts = append(conflicts, c.Path)
		}
	}
	if len(conflicts) > 0 {
		return Event{}, fmt.Errorf("%w: %s", ErrConflict, strings.Join(conflicts, ", "))
	}
	if len(todo) == 0 && undone {
		return Event{}, fmt.Errorf("%w: event %s", ErrAlreadyApplied, id)
	}
	if err := s.writeAll(todo); err != nil {
		return Event{}, err
	}
	return s.appendLocked(f, next, KindUndo, fmt.Sprintf("%s %s: %s", KindUndo, e.ID, e.Summary), rev, nil)
}

// hookFor returns the undo hook of the longest kind prefix matching kind.
func (s Store) hookFor(kind string) UndoHook {
	var best string
	var hook UndoHook
	for p, h := range s.UndoHooks {
		if h != nil && p != "" && strings.HasPrefix(kind, p) && len(p) > len(best) {
			best, hook = p, h
		}
	}
	return hook
}

// undoWithHook undoes e as its hook plans it, under the locks Undo holds.
// The plan's paths pass the same guard as the event's, each file is
// compared with the content the hook read (compare-and-swap: a difference
// is a conflict for that file only) and written through put, so a missing
// confined base is ErrRootMissing and never recreated. With nothing written
// and conflicts left, nothing is recorded (ErrConflict); otherwise the undo
// event is recorded with the hook's ops and a PartialError names the
// conflicts. An event already undone is not undone again (ErrAlreadyApplied,
// the hook is not asked): its Native step must not run twice.
//
// Native runs while the writer locks (confighub, knowledge) and the history
// flock are held, so every cairn writer waits for it: Native steps must be
// bounded (Task 13: the 30 s native argv timeout).
func (s Store) undoWithHook(f *os.File, next string, e Event, undone bool, hook UndoHook) (Event, error) {
	if undone {
		return Event{}, fmt.Errorf("%w: event %s", ErrAlreadyApplied, e.ID)
	}
	cur := func(p string) ([]byte, bool, error) {
		c, ok := s.allowed(p)
		if !ok {
			return nil, false, fmt.Errorf("history: refusing path %q in event %s: outside the allowed roots", p, e.ID)
		}
		return s.current(c)
	}
	plan, err := hook(e, cur)
	if err != nil {
		return Event{}, err
	}
	checked, err := s.checkPaths(Event{ID: e.ID, Files: plan.Files})
	if err != nil {
		return Event{}, err
	}
	conflicts := slices.Clone(plan.Conflicts)
	var todo []FileChange
	for _, c := range checked.Files {
		now, exists, err := s.current(c.Path)
		if err != nil {
			return Event{}, err
		}
		switch {
		case at(now, exists, c.Before, c.BeforeExists):
			todo = append(todo, c)
		case at(now, exists, c.After, c.AfterExists):
		default:
			conflicts = append(conflicts, c.Path)
		}
	}
	if len(todo) == 0 && plan.Native == nil && len(plan.Refused) > 0 {
		msg := strings.Join(plan.Refused, "; ")
		if len(conflicts) > 0 {
			msg += fmt.Sprintf("; %v: %s", ErrConflict, strings.Join(conflicts, ", "))
		}
		return Event{}, fmt.Errorf("%w: %s", ErrRefused, msg)
	}
	if len(todo) == 0 && plan.Native == nil && len(conflicts) > 0 {
		return Event{}, fmt.Errorf("%w: %s", ErrConflict, strings.Join(conflicts, ", "))
	}
	if err := s.writeAll(todo); err != nil {
		return Event{}, err
	}
	var nativeErr error
	if plan.Native != nil {
		if err := plan.Native(); err != nil {
			nativeErr = &NativeError{ID: e.ID, Err: err}
		}
	}
	ops := plan.Ops
	if plan.FinalOps != nil {
		ops = plan.FinalOps()
		if nativeErr != nil && len(todo) == 0 && len(ops) == 0 {
			return Event{}, nativeErr
		}
	}
	ev, err := s.appendLocked(f, next, KindUndo, fmt.Sprintf("%s %s: %s", KindUndo, e.ID, e.Summary), todo, ops)
	if err != nil {
		return Event{}, err
	}
	var partial error
	if len(conflicts) > 0 || len(plan.Refused) > 0 {
		partial = &PartialError{ID: e.ID, Conflicts: conflicts, Refused: plan.Refused}
	}
	// errors.Join keeps both findable with errors.As.
	return ev, errors.Join(nativeErr, partial)
}

// Restore writes every file of event id to its After state regardless of
// later changes (a file already there is skipped) and records a "restore"
// event. Failure handling matches Undo.
func (s Store) Restore(id string) (Event, error) {
	if s.Lock != nil {
		release, err := s.Lock()
		if err != nil {
			return Event{}, err
		}
		defer release()
	}
	f, unlock, next, err := s.lock()
	if err != nil {
		return Event{}, err
	}
	defer unlock()
	e, err := s.Get(id)
	if err != nil {
		return Event{}, err
	}
	if e.Kind == KindDamaged {
		return Event{}, fmt.Errorf("%w: %s (%s)", ErrDamaged, id, e.Summary)
	}
	if RecordOnly(e.Kind) {
		return Event{}, ErrRecordOnly
	}
	origin := s.originKind(e)
	s = s.scoped(origin)
	if e, err = s.checkPaths(e); err != nil {
		return Event{}, err
	}
	for prefix, check := range s.RestoreChecks {
		if prefix != "" && check != nil && strings.HasPrefix(origin, prefix) {
			if err := check(e); err != nil {
				return Event{}, err
			}
		}
	}
	var todo []FileChange
	ch := make([]FileChange, 0, len(e.Files))
	for _, c := range e.Files {
		cur, exists, err := s.current(c.Path)
		if err != nil {
			return Event{}, err
		}
		fc := FileChange{Path: c.Path, Before: cur, After: c.After, BeforeExists: exists, AfterExists: c.AfterExists}
		ch = append(ch, fc)
		if !at(cur, exists, c.After, c.AfterExists) {
			todo = append(todo, fc)
		}
	}
	if err := s.writeAll(todo); err != nil {
		return Event{}, err
	}
	return s.appendLocked(f, next, KindRestore, fmt.Sprintf("%s %s: %s", KindRestore, e.ID, e.Summary), ch, nil)
}

// writeAll applies each change's After state; on failure it best-effort rolls
// back the files already written and returns the original error.
func (s Store) writeAll(ch []FileChange) error {
	for i, c := range ch {
		if err := s.put(c.Path, c.After, c.AfterExists); err != nil {
			err = fmt.Errorf("write %s: %w", c.Path, err)
			var failed []string
			for _, d := range ch[:i] {
				if rerr := s.put(d.Path, d.Before, d.BeforeExists); rerr != nil {
					failed = append(failed, d.Path)
				}
			}
			if len(failed) > 0 {
				err = fmt.Errorf("%w (rollback also failed for: %s)", err, strings.Join(failed, ", "))
			}
			return err
		}
	}
	return nil
}

// Diff renders a small line-based diff: common prefix and suffix lines are
// trimmed, the middle is shown as removed ("- ") then added ("+ ") lines.
func Diff(c FileChange) string {
	old, nu := sides(c)
	return diff(c, old, nu, old, nu)
}

// RedactedDiff is Diff for printing a snapshot that may hold secrets: the
// changed lines are found on the raw contents and shown from the contents
// passed through redact, a line that redact changed prefixed "[line N
// redacted]", so a changed secret line is never dropped because both sides
// mask alike. When redact changes the line count (a masked block), the diff
// of the redacted contents is shown, with "[changed lines redacted]" when
// that hides a change.
func RedactedDiff(c FileChange, redact func(string) string) string {
	old, nu := sides(c)
	r := c
	r.Before, r.After = []byte(redact(string(c.Before))), []byte(redact(string(c.After)))
	rold, rnu := sides(r)
	if len(rold) != len(old) || len(rnu) != len(nu) {
		d := diff(r, rold, rnu, rold, rnu)
		if !bytes.Equal(c.Before, c.After) && bytes.Equal(r.Before, r.After) && c.BeforeExists == c.AfterExists {
			d += "[changed lines redacted]\n"
		}
		return d
	}
	mark := func(raw, shown []string) []string {
		out := make([]string, len(shown))
		for i := range shown {
			out[i] = shown[i]
			if shown[i] != raw[i] {
				out[i] = fmt.Sprintf("[line %d redacted] %s", i+1, shown[i])
			}
		}
		return out
	}
	return diff(c, old, nu, mark(old, rold), mark(nu, rnu))
}

func sides(c FileChange) (old, nu []string) {
	if c.BeforeExists {
		old = lines(c.Before)
	}
	if c.AfterExists {
		nu = lines(c.After)
	}
	return old, nu
}

// diff compares old and nu and prints the changed lines from oldShown and
// nuShown (same lengths).
func diff(c FileChange, old, nu, oldShown, nuShown []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "--- %s\n+++ %s\n", c.Path, c.Path)
	switch {
	case !c.BeforeExists && !c.AfterExists:
		return b.String()
	case !c.BeforeExists:
		b.WriteString("(new file)\n")
	case !c.AfterExists:
		b.WriteString("(removed)\n")
	}
	p := 0
	for p < len(old) && p < len(nu) && old[p] == nu[p] {
		p++
	}
	sfx := 0
	for sfx < len(old)-p && sfx < len(nu)-p && old[len(old)-1-sfx] == nu[len(nu)-1-sfx] {
		sfx++
	}
	for _, l := range oldShown[p : len(old)-sfx] {
		b.WriteString("- " + l + "\n")
	}
	for _, l := range nuShown[p : len(nu)-sfx] {
		b.WriteString("+ " + l + "\n")
	}
	return b.String()
}

func lines(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}
