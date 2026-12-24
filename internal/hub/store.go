package hub

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
)

// Layout under the data dir (files 0600, dirs 0700):
//
//	members.json          members (token hashes) and pending invites
//	members.lock          held while members.json is rewritten (hub and the invite/remove CLI)
//	handoffs/<id>.json    one handoff each
//	events.jsonl          notification log, last keepEvents kept
const (
	membersFile = "members.json"
	lockFile    = "members.lock"
	handoffDir  = "handoffs"
	eventsFile  = "events.jsonl"
	keepEvents  = 10_000
	staleLock   = 30 * time.Second
)

type memberRec struct {
	Name       string    `json:"name"`
	Role       string    `json:"role"`
	PersonHash string    `json:"person_hash"`
	AgentHash  string    `json:"agent_hash"`
	Joined     time.Time `json:"joined"`
}

type inviteRec struct {
	CodeHash string    `json:"code_hash"`
	Name     string    `json:"name"`
	Role     string    `json:"role"`
	Expires  time.Time `json:"expires"`
}

type members struct {
	Members []memberRec `json:"members"`
	Invites []inviteRec `json:"invites,omitempty"`
}

// roles maps member → role, as handoff.Apply wants it.
func (m members) roles() map[string]string {
	out := make(map[string]string, len(m.Members))
	for _, r := range m.Members {
		out[r.Name] = r.Role
	}
	return out
}

func (m members) find(name string) int {
	for i, r := range m.Members {
		if r.Name == name {
			return i
		}
	}
	return -1
}

// writeAtomic writes data to path through a temp file and a rename, so a reader never sees a
// half-written file.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(0o600)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = renameRetry(os.Rename, sharingViolation, name, path)
	}
	if err != nil {
		_ = os.Remove(name)
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync() // best effort: not supported on Windows
		_ = d.Close()
	}
	return nil
}

var membersMu sync.Mutex

// lockData serialises rewrites of members.json: within this process by a mutex, across
// processes (the hub and `hub invite`/`hub remove`) by a lock file created with O_EXCL.
// ponytail: a lock file older than staleLock is taken as left by a crashed process and
// removed; the critical section is a read-modify-write of one small file, far shorter. A real
// OS lock (flock/LockFileEx) would avoid the stale guess; one hub process per data dir is the
// documented rule, so this only has to cover the short CLI edits.
func lockData(dir string) (func(), error) {
	membersMu.Lock()
	p := filepath.Join(dir, lockFile)
	deadline := time.Now().Add(5 * time.Second)
	for {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(f, "%d\n", os.Getpid())
			_ = f.Close()
			return func() { _ = os.Remove(p); membersMu.Unlock() }, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			membersMu.Unlock()
			return nil, err
		}
		if fi, err := os.Stat(p); err == nil && time.Since(fi.ModTime()) > staleLock {
			_ = os.Remove(p)
			continue
		}
		if time.Now().After(deadline) {
			membersMu.Unlock()
			return nil, fmt.Errorf("hub data is locked by %s; if no hub command is running, remove that file", p)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func readMembers(dir string) (members, error) {
	var m members
	b, err := os.ReadFile(filepath.Join(dir, membersFile))
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, fmt.Errorf("%s: %w", filepath.Join(dir, membersFile), err)
	}
	return m, nil
}

// updateMembers runs fn on members.json under the lock and writes the result if fn succeeds.
func updateMembers(dir string, fn func(*members) error) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	unlock, err := lockData(dir)
	if err != nil {
		return err
	}
	defer unlock()
	m, err := readMembers(dir)
	if err != nil {
		return err
	}
	if err := fn(&m); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, membersFile), b)
}

func saveHandoff(dir string, h handoff.Handoff) error {
	b, err := json.Marshal(h)
	if err != nil {
		return err
	}
	return writeAtomic(handoffPath(dir, h.ID), b)
}

func handoffPath(dir, id string) string { return filepath.Join(dir, handoffDir, id+".json") }

// loadHandoffs reads every handoff and returns them with the next free numeric id.
func loadHandoffs(dir string) (map[string]*handoff.Handoff, int, error) {
	out := map[string]*handoff.Handoff{}
	next := 1
	ents, err := os.ReadDir(filepath.Join(dir, handoffDir))
	if errors.Is(err, fs.ErrNotExist) {
		return out, next, nil
	}
	if err != nil {
		return nil, 0, err
	}
	for _, e := range ents {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		n, err := strconv.Atoi(id)
		if !ok || err != nil || e.IsDir() {
			continue // temp files and strays
		}
		b, err := os.ReadFile(filepath.Join(dir, handoffDir, e.Name()))
		if err != nil {
			return nil, 0, err
		}
		var h handoff.Handoff
		if err := json.Unmarshal(b, &h); err != nil {
			return nil, 0, fmt.Errorf("handoff %s: %w", e.Name(), err)
		}
		out[id] = &h
		next = max(next, n+1)
	}
	return out, next, nil
}

// loadEvents reads the event log (a torn last line from a crash is skipped).
func loadEvents(dir string) ([]client.Event, error) {
	b, err := os.ReadFile(filepath.Join(dir, eventsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []client.Event
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var e client.Event
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.ID > 0 {
			out = append(out, e)
		}
	}
	if len(out) > keepEvents {
		out = out[len(out)-keepEvents:]
	}
	return out, sc.Err()
}

func appendEvents(dir string, es []client.Event) error {
	f, err := os.OpenFile(filepath.Join(dir, eventsFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	for _, e := range es {
		b, err := json.Marshal(e)
		if err != nil {
			_ = f.Close()
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	_, err = f.Write(buf.Bytes())
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func rewriteEvents(dir string, es []client.Event) error {
	var buf bytes.Buffer
	for _, e := range es {
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return writeAtomic(filepath.Join(dir, eventsFile), buf.Bytes())
}

// sharingViolation: on Windows a rename over a file another handle has open fails with
// ERROR_ACCESS_DENIED (5) or ERROR_SHARING_VIOLATION (32) until that handle closes.
func sharingViolation(err error) bool {
	var en syscall.Errno
	return runtime.GOOS == "windows" && errors.As(err, &en) && (en == 5 || en == 32)
}

// renameRetry renames, retrying a few times with a short backoff while retryable says the
// failure is transient (a reader holding the target open on Windows).
func renameRetry(rename func(from, to string) error, retryable func(error) bool, from, to string) error {
	wait := 5 * time.Millisecond
	for i := 0; ; i++ {
		err := rename(from, to)
		if err == nil || i == 5 || !retryable(err) {
			return err
		}
		time.Sleep(wait)
		wait *= 2
	}
}
