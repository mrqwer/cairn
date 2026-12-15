// Package trash is cairn's trash for transcripts (spec §10): a purged
// transcript is moved, never deleted, to <state>/trash/<date>/<name>/ next
// to a manifest that says where it came from. Only Empty deletes, and only
// when the owner asks; nothing here expires on its own.
package trash

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

const manifestFile = "manifest.json"

// Item is one trashed file: its manifest. ID is "<date>/<name>", the
// entry's directory below the trash.
type Item struct {
	ID        string    `json:"id"`
	Path      string    `json:"path"` // where the file was, absolute
	File      string    `json:"file"` // its name inside the entry
	Size      int64     `json:"size"`
	SHA256    string    `json:"sha256"`
	Mode      uint32    `json:"mode"`
	TrashedAt time.Time `json:"trashed_at"`
	// What the file belonged to (shown by trash ls).
	Conv  string `json:"conv,omitempty"`
	Tool  string `json:"tool,omitempty"`
	Title string `json:"title,omitempty"`
	// Event is the history event that trashed it, once recorded.
	Event string `json:"event,omitempty"`
	// Damaged, set by List only, says why the entry's manifest cannot be
	// read: its files are still there (Size counts them), never skipped.
	Damaged string `json:"damaged,omitempty"`
}

// ErrExists is returned by Restore when the original path holds another
// file: nothing is overwritten and the trashed copy stays.
var ErrExists = errors.New("the original path holds another file")

// ErrNotFound is an entry that is not in the trash.
var ErrNotFound = errors.New("not in the trash")

var (
	idRe   = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}/[A-Za-z0-9_-]{1,100}$`)
	convRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,63}$`)
)

// ValidID reports whether id is an entry id's form (it is joined to the
// trash directory, so nothing else is accepted).
func ValidID(id string) bool { return idRe.MatchString(id) }

// Put moves the regular file at path into a new entry of the trash dir
// and returns its manifest (it.ID, when set and free, names the entry:
// putting a restored file back). The manifest is written first, so a file
// in the trash always says where it came from; across filesystems the
// file is copied, synced and compared before the original is removed.
func Put(dir, path string, it Item, now time.Time) (Item, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return Item{}, err
	}
	if !fi.Mode().IsRegular() {
		return Item{}, fmt.Errorf("%s is not a regular file; not moved", path)
	}
	sum, err := hashFile(path)
	if err != nil {
		return Item{}, err
	}
	it.Path, it.File, it.Size, it.SHA256, it.Mode = path, filepath.Base(path), fi.Size(), sum, uint32(fi.Mode().Perm())
	it.TrashedAt, it.Damaged = now.UTC().Truncate(time.Second), ""
	day := filepath.Join(dir, now.Format("2006-01-02"))
	if err := os.MkdirAll(day, 0o700); err != nil {
		return Item{}, err
	}
	_ = os.Chmod(dir, 0o700)
	syncDir(dir)
	if it.ID == "" || !ValidID(it.ID) || os.Mkdir(filepath.Join(dir, it.ID), 0o700) != nil {
		if it.ID, err = newEntry(dir, day, it.Conv, now); err != nil {
			return Item{}, err
		}
	}
	entry := filepath.Join(dir, it.ID)
	syncDir(filepath.Dir(entry))
	if err := writeManifest(entry, it); err != nil {
		_ = os.RemoveAll(entry)
		return Item{}, err
	}
	if err := move(path, filepath.Join(entry, it.File), sum); err != nil {
		_ = os.Remove(filepath.Join(entry, manifestFile))
		_ = os.Remove(entry)
		return Item{}, err
	}
	syncDir(entry)
	syncDir(filepath.Dir(path))
	return it, nil
}

// syncDir makes a directory's entries durable (best effort: a filesystem
// that cannot sync a directory is left as it is).
func syncDir(dir string) {
	if f, err := os.Open(dir); err == nil {
		_ = f.Sync()
		_ = f.Close()
	}
}

// newEntry makes a fresh entry directory in day: the time, the end of the
// conversation id and a counter ("154520-p0pt25-1"), a form the
// transcript redaction leaves readable.
func newEntry(dir, day, conv string, now time.Time) (string, error) {
	base := now.Format("150405")
	if convRe.MatchString(conv) {
		base += "-" + strings.ToLower(conv[max(0, len(conv)-6):])
	}
	for n := 1; n < 10000; n++ {
		name := fmt.Sprintf("%s-%d", base, n)
		err := os.Mkdir(filepath.Join(day, name), 0o700)
		if err == nil {
			return filepath.Base(day) + "/" + name, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("no free trash entry name in %s", day)
}

// Get reads the manifest of entry id.
func Get(dir, id string) (Item, error) {
	if !ValidID(id) {
		return Item{}, fmt.Errorf("%q is not a trash entry (see: cairn system trash ls)", id)
	}
	b, err := os.ReadFile(filepath.Join(dir, id, manifestFile))
	if errors.Is(err, fs.ErrNotExist) {
		return Item{}, fmt.Errorf("%s: %w", id, ErrNotFound)
	}
	if err != nil {
		return Item{}, err
	}
	var it Item
	if err := json.Unmarshal(b, &it); err != nil {
		return Item{}, fmt.Errorf("%s: manifest: %w", id, err)
	}
	it.ID = id
	if it.File == "" || it.File != filepath.Base(it.File) || it.File == manifestFile || !filepath.IsAbs(it.Path) {
		return Item{}, fmt.Errorf("%s: manifest names no usable file", id)
	}
	return it, nil
}

// List is every entry of the trash, newest first.
func List(dir string) ([]Item, error) {
	days, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Item
	for _, d := range days {
		if !d.IsDir() {
			continue
		}
		es, err := os.ReadDir(filepath.Join(dir, d.Name()))
		if err != nil {
			return nil, err
		}
		for _, e := range es {
			id := d.Name() + "/" + e.Name()
			if !e.IsDir() || !ValidID(id) {
				continue
			}
			it, err := Get(dir, id)
			if err != nil {
				// A torn or unreadable manifest: listed, never hidden.
				it = Item{ID: id, Damaged: "unreadable manifest: " + err.Error()}
				if fs, err := os.ReadDir(filepath.Join(dir, id)); err == nil {
					for _, f := range fs {
						if fi, err := f.Info(); err == nil && f.Type().IsRegular() && f.Name() != manifestFile {
							it.Size += fi.Size()
						}
					}
				}
			}
			out = append(out, it)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].TrashedAt.Equal(out[j].TrashedAt) {
			return out[i].TrashedAt.After(out[j].TrashedAt)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// SetEvent records the history event that trashed entry id.
func SetEvent(dir, id, event string) error {
	it, err := Get(dir, id)
	if err != nil {
		return err
	}
	it.Event = event
	return writeManifest(filepath.Join(dir, id), it)
}

// Restore moves entry id back to where it was (its directory is made when
// missing) and removes the entry. A file at the original path is never
// overwritten (ErrExists), unless it is the trashed content itself (a
// restore that already happened): then only the entry goes.
func Restore(dir, id string) (Item, error) {
	it, err := Get(dir, id)
	if err != nil {
		return Item{}, err
	}
	entry := filepath.Join(dir, id)
	src := filepath.Join(entry, it.File)
	if fi, err := os.Lstat(it.Path); err == nil {
		// Only a regular file that is not the trashed copy itself (a hard or
		// symbolic link to it) can be "already back"; anything else at the
		// path is another file, and removing src would lose the bytes.
		if sfi, serr := os.Stat(src); !fi.Mode().IsRegular() || (serr == nil && os.SameFile(fi, sfi)) {
			return it, fmt.Errorf("%s: %w; both are kept, the trashed copy in %s", it.Path, ErrExists, entry)
		}
		at, herr := hashFile(it.Path)
		copySum, cerr := hashFile(src)
		switch {
		case errors.Is(cerr, fs.ErrNotExist) && herr == nil && at == it.SHA256:
			return it, removeEntry(entry) // moved back before, the entry left over
		case herr == nil && cerr == nil && at == copySum:
			// Already back: the copy's own bytes are at the path.
			if err := os.Remove(src); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return Item{}, err
			}
			return it, removeEntry(entry)
		}
		return it, fmt.Errorf("%s: %w; both are kept, the trashed copy in %s", it.Path, ErrExists, entry)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Item{}, err
	}
	if err := os.MkdirAll(filepath.Dir(it.Path), 0o700); err != nil {
		return Item{}, err
	}
	sum, err := hashFile(src) // the copy as it is now (a tool may have appended to it)
	if err != nil {
		return Item{}, err
	}
	if err := moveNoReplace(src, it.Path, sum); err != nil {
		return Item{}, err
	}
	syncDir(filepath.Dir(it.Path))
	return it, removeEntry(entry)
}

// Check reports why Restore of entry id (a file that was at path with
// content sum) could not bring the transcript back, or nil when it can:
// the entry is there and the path is free or holds the same bytes, or the
// entry is gone but the same bytes are back at the path already.
func Check(dir, id, path, sum string) error {
	it, err := Get(dir, id)
	if errors.Is(err, ErrNotFound) {
		if Holds(path, sum) {
			return nil
		}
		return fmt.Errorf("%s is no longer in cairn's trash (was it emptied?)", path)
	}
	if err != nil {
		return err
	}
	if _, err := os.Lstat(it.Path); err == nil {
		copySum, cerr := hashFile(filepath.Join(dir, id, it.File))
		if cerr != nil || !Holds(it.Path, copySum) {
			return fmt.Errorf("%s: %w (the trashed copy is entry %s)", it.Path, ErrExists, id)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, err := os.Lstat(filepath.Join(dir, id, it.File)); err != nil {
		return fmt.Errorf("entry %s has lost its file: %w", id, err)
	}
	return nil
}

// Remove deletes entry id for good (Empty of one entry).
func Remove(dir, id string) error {
	it, err := Get(dir, id)
	if err != nil {
		return err
	}
	entry := filepath.Join(dir, id)
	if err := os.Remove(filepath.Join(entry, it.File)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return removeEntry(entry)
}

// removeEntry removes the manifest and the entry directory (only when it
// is then empty) and the day directory when that is empty too.
func removeEntry(entry string) error {
	if err := os.Remove(filepath.Join(entry, manifestFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Remove(entry); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	_ = os.Remove(filepath.Dir(entry))
	return nil
}

// Usage is the number of entries and the bytes of their files.
func Usage(dir string) (n int, size int64, err error) {
	its, err := List(dir)
	for _, it := range its {
		size += it.Size
	}
	return len(its), size, err
}

func writeManifest(entry string, it Item) error {
	b, err := json.MarshalIndent(it, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(entry, "."+manifestFile+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, filepath.Join(entry, manifestFile)); err != nil {
		return err
	}
	syncDir(entry)
	return nil
}

// move renames src to dst (dst does not exist: a fresh entry), or across
// filesystems copies, syncs and checks it against sum before removing src.
func move(src, dst, sum string) error {
	err := os.Rename(src, dst)
	if err == nil || !errors.Is(err, syscall.EXDEV) {
		return err
	}
	return copyThenRemove(src, dst, sum)
}

// moveNoReplace is move that never replaces a file at dst (a link, then
// the source's removal; across filesystems an exclusive copy).
func moveNoReplace(src, dst, sum string) error {
	err := os.Link(src, dst)
	if err == nil {
		return os.Remove(src)
	}
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s: %w", dst, ErrExists)
	}
	if !errors.Is(err, syscall.EXDEV) && !errors.Is(err, syscall.EPERM) && !errors.Is(err, syscall.ENOTSUP) {
		return err
	}
	return copyThenRemove(src, dst, sum)
}

func copyThenRemove(src, dst, sum string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close() //nolint:errcheck // read only
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fi.Mode().Perm())
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%s: %w", dst, ErrExists)
	}
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, h), in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && hex.EncodeToString(h.Sum(nil)) != sum {
		err = fmt.Errorf("%s changed while it was copied", src)
	}
	if err == nil {
		var got string
		if got, err = hashFile(dst); err == nil && got != sum {
			err = fmt.Errorf("the copy at %s differs from %s", dst, src)
		}
	}
	if err != nil {
		_ = os.Remove(dst)
		return err
	}
	syncDir(filepath.Dir(dst)) // the copy is durable before the original goes
	return os.Remove(src)
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close() //nolint:errcheck // read only
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Holds reports whether the file at p has the sha256 sum.
func Holds(p, sum string) bool {
	got, err := hashFile(p)
	return err == nil && got == sum
}
