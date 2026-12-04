package knowledge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/mrqwer/cairn/internal/agents/index"
	"golang.org/x/sys/unix"
)

const (
	manifestFile     = "manifest.json"
	manifestVersion  = 1
	maxManifestBytes = 256 << 20
	pruneAfter       = 30 * 24 * time.Hour
)

// Entry is one indexed note in the manifest. Everything in it is redacted;
// Size, times and Inode say which file state it was built from.
type Entry struct {
	Ref      string  `json:"ref"`
	Size     int64   `json:"size"`
	MtimeNS  int64   `json:"mtime_ns"`
	CtimeNS  int64   `json:"ctime_ns"`
	Inode    uint64  `json:"inode"`
	Redactor string  `json:"redactor"`
	Key      string  `json:"key"`
	Summary  Summary `json:"summary"`
}

type manifest struct {
	Version int    `json:"version"`
	Root    string `json:"root"`
	// Projects hashes the project ids the summaries were built with.
	Projects string           `json:"projects"`
	Notes    map[string]Entry `json:"notes"`
	Skipped  []Skip           `json:"skipped"`
}

func emptyManifest(root string) manifest {
	return manifest{Version: manifestVersion, Root: root, Notes: map[string]Entry{}, Skipped: []Skip{}}
}

// textKey names the text file of a note: 32 hex of the sha256 of its ref.
func textKey(ref string) string {
	h := sha256.Sum256([]byte(ref))
	return hex.EncodeToString(h[:])[:32]
}

func textRel(key string) string { return "text/" + key[:2] + "/" + key + ".txt" }

// loadManifestRaw reads the manifest; a missing, unparsable or foreign one
// is empty, so everything is indexed again.
func (s Store) loadManifestRaw() (manifest, []byte) {
	b, _, err := s.FS.ReadFileBeneath(s.CacheDir, manifestFile, maxManifestBytes)
	if err != nil {
		return emptyManifest(s.Root.Resolved), nil
	}
	var m manifest
	if json.Unmarshal(b, &m) != nil || m.Version != manifestVersion || m.Notes == nil {
		return emptyManifest(s.Root.Resolved), nil
	}
	for ref, e := range m.Notes {
		if len(e.Key) != 32 || e.Key != textKey(ref) {
			delete(m.Notes, ref)
		}
	}
	if m.Skipped == nil {
		m.Skipped = []Skip{}
	}
	return m, b
}

func (s Store) loadManifest() manifest {
	m, _ := s.loadManifestRaw()
	return m
}

// maxStoredSkips bounds the skips kept in the manifest; the report of the
// refresh that found them still counts every one.
const maxStoredSkips = 1000

// storedSkips is what the manifest keeps of skips: redacted (names and error
// texts are not note text but may carry secrets), the first maxStoredSkips
// plus one entry that counts the rest.
func storedSkips(in []Skip) []Skip {
	n := len(in)
	if n > maxStoredSkips {
		n = maxStoredSkips
	}
	out := make([]Skip, 0, n+1)
	for _, k := range in[:n] {
		out = append(out, Skip{index.Redact(k.Ref), index.Redact(k.Reason)})
	}
	if len(in) > n {
		out = append(out, Skip{"...", fmt.Sprintf("%d more skipped", len(in)-n)})
	}
	return out
}

// projectsKey hashes the sorted project ids.
func projectsKey(ps []Project) string {
	ids := make([]string, len(ps))
	for i, p := range ps {
		ids[i] = p.ID
	}
	sort.Strings(ids)
	h := sha256.Sum256([]byte(strings.Join(ids, "\x00")))
	return hex.EncodeToString(h[:8])
}

func encodeManifest(m manifest) ([]byte, error) {
	m.Skipped = storedSkips(m.Skipped)
	return json.Marshal(m)
}

func (s Store) saveManifest(m manifest) error {
	if err := s.ensureCacheDir(); err != nil {
		return err
	}
	b, err := encodeManifest(m)
	if err != nil {
		return err
	}
	return s.FS.WriteAtomicBeneath(s.CacheDir, manifestFile, b, 0o600)
}

// ensureCacheDir creates the cache directories (0700); the files in them are
// written 0600.
func (s Store) ensureCacheDir() error {
	for _, d := range []string{s.CacheDir, filepath.Join(s.CacheDir, "text")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(d, 0o700); err != nil {
			return err
		}
	}
	return nil
}

func (s Store) writeText(key string, data []byte) error {
	dir := filepath.Join(s.CacheDir, "text", key[:2])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	return s.FS.WriteAtomicBeneath(s.CacheDir, textRel(key), data, 0o600)
}

func (s Store) hasText(key string) bool {
	var st unix.Stat_t
	return unix.Stat(filepath.Join(s.CacheDir, textRel(key)), &st) == nil
}

// Entries are the notes of the last complete manifest, sorted by ref.
// Readers never take the lock: the manifest is replaced atomically.
func (s Store) Entries() []Entry {
	return sortedEntries(s.loadManifest().Notes)
}

func sortedEntries(notes map[string]Entry) []Entry {
	out := make([]Entry, 0, len(notes))
	for _, e := range notes {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ref < out[j].Ref })
	return out
}

// Skipped are the skips of the last complete manifest.
func (s Store) Skipped() []Skip { return s.loadManifest().Skipped }

// Text is the redacted indexed text of e.
func (s Store) Text(e Entry) (string, error) {
	if len(e.Key) != 32 {
		return "", errors.New("knowledge: entry without text key")
	}
	b, _, err := s.FS.ReadFileBeneath(s.CacheDir, textRel(e.Key), maxManifestBytes)
	return string(b), err
}

// tryLock takes the write lock without waiting.
func (s Store) tryLock() (release func(), err error) { return tryLockPath(s.LockPath) }

func tryLockPath(lockPath string) (release func(), err error) {
	dir := filepath.Dir(lockPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }, nil
}

// touchAndPrune marks this root's cache as refreshed now and removes the
// cache directories of other roots not refreshed for 30 days.
func (s Store) touchAndPrune() {
	now := s.now()
	_ = os.Chtimes(s.CacheDir, now, now)
	parent := filepath.Dir(s.CacheDir)
	ents, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	for _, de := range ents {
		p := filepath.Join(parent, de.Name())
		if p == s.CacheDir || de.Type()&fs.ModeType != fs.ModeDir {
			continue
		}
		if info, err := de.Info(); err == nil && now.Sub(info.ModTime()) > pruneAfter {
			_ = os.RemoveAll(p)
		}
	}
}

func statOf(info fs.FileInfo) (ctimeNS int64, ino uint64) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return st.Ctim.Nano(), st.Ino
	}
	return 0, 0
}
