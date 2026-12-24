//go:build windows

package fsx

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"
)

// Windows has no openat/O_NOFOLLOW, so the *Beneath functions here check
// each component of rel with Lstat, refuse symlinks, junctions and any other
// reparse point (ErrSymlink, as on Unix), then use the plain path.
//
// ponytail: this is check-then-use: a process running as the same user that
// swaps a checked directory for a junction between the Lstat and the open
// can redirect the open. The Unix version has no such window. Acceptable for
// per-user state under the user's own profile; revisit with
// NtCreateFile(OBJ_DONT_REPARSE) if a shared or hostile tree must be served.

// reparse reports whether fi is a symlink, junction or other reparse point.
func reparse(fi fs.FileInfo) bool {
	if fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
		return true
	}
	a, ok := fi.Sys().(*syscall.Win32FileAttributeData)
	return ok && a.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func checkBase(base string) error {
	if !filepath.IsAbs(base) {
		return fmt.Errorf("%w: base %q is not absolute", ErrUnsafePath, base)
	}
	fi, err := os.Stat(base)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return &fs.PathError{Op: "open", Path: base, Err: syscall.ENOTDIR}
	}
	return nil
}

// walkDirs checks (and with mkdir creates, mode dirPerm) each directory of
// parts below base and returns the last one's path.
func walkDirs(base string, parts []string, mkdir bool, dirPerm fs.FileMode) (string, error) {
	cur := base
	for _, p := range parts {
		cur = filepath.Join(cur, p)
		fi, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) && mkdir {
			if err = os.Mkdir(cur, dirPerm.Perm()); err == nil || errors.Is(err, fs.ErrExist) {
				fi, err = os.Lstat(cur)
			}
		}
		if err != nil {
			return "", err
		}
		if reparse(fi) {
			return "", ErrSymlink
		}
		if !fi.IsDir() {
			return "", &fs.PathError{Op: "open", Path: cur, Err: syscall.ENOTDIR}
		}
	}
	return cur, nil
}

// parentForMode checks rel and returns the path of its directory (created
// when mkdir) and its last component.
func parentForMode(base, rel string, mkdir bool, dirPerm fs.FileMode) (dir, name string, err error) {
	if err := CleanRel(rel); err != nil {
		return "", "", err
	}
	if err := checkBase(base); err != nil {
		return "", "", &fs.PathError{Op: "open", Path: base, Err: err}
	}
	parts, name := split(rel)
	dir, err = walkDirs(base, parts, mkdir, dirPerm)
	if err != nil {
		return "", "", &fs.PathError{Op: "open", Path: base + "/" + rel, Err: err}
	}
	return dir, name, nil
}

// lstatTarget is Lstat of dir/name refusing a reparse point; a missing one
// is (nil, nil).
func lstatTarget(dir, name string) (fs.FileInfo, error) {
	fi, err := os.Lstat(filepath.Join(dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if reparse(fi) {
		return nil, ErrSymlink
	}
	return fi, nil
}

// OpenBeneath opens rel below base, which must be an absolute, already
// resolved directory, refusing any reparse point below base (see the race
// note above). rel "." opens base itself.
func (r Root) OpenBeneath(base, rel string, flag int, perm fs.FileMode) (*os.File, error) {
	if rel == "." {
		if err := checkBase(base); err != nil {
			return nil, &fs.PathError{Op: "open", Path: base, Err: err}
		}
		return os.OpenFile(base, flag, 0)
	}
	dir, name, err := parentForMode(base, rel, flag&os.O_CREATE != 0, 0o755)
	if err != nil {
		return nil, err
	}
	if _, err := lstatTarget(dir, name); err != nil {
		return nil, &fs.PathError{Op: "open", Path: base + "/" + rel, Err: err}
	}
	return os.OpenFile(filepath.Join(dir, name), flag, perm)
}

// ReadFileBeneath reads rel below base, failing with ErrTooLarge when it
// holds more than max bytes. Only regular files are read.
func (r Root) ReadFileBeneath(base, rel string, max int64) ([]byte, fs.FileInfo, error) {
	f, err := r.OpenBeneath(base, rel, os.O_RDONLY, 0)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("%w: %s is not a regular file", ErrUnsafePath, rel)
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) > max {
		return nil, nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrTooLarge, rel, max)
	}
	return data, info, nil
}

// ReadDirBeneath lists rel ("." for base itself), sorted by name. Entries
// are not followed.
func (r Root) ReadDirBeneath(base, rel string) ([]fs.DirEntry, error) {
	f, err := r.OpenBeneath(base, rel, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	ents, err := f.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
	return ents, nil
}

// newTemp creates and fills a synced temp file in dir and returns its path.
func newTemp(dir, name string, data []byte, mode fs.FileMode) (string, error) {
	tn, err := tempName(name)
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, tn)
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode.Perm())
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(p)
		return "", err
	}
	return p, nil
}

// removeOldTemps deletes stale temp files left in dir by crashed writers.
func removeOldTemps(dir string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if !tempRe.MatchString(e.Name()) || !e.Type().IsRegular() {
			continue
		}
		if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > staleTemp {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// WriteAtomicBeneath writes data to rel below base through a temp file in the
// same directory (fsync, rename), creating missing parent directories. A
// reparse point at the target is refused. Windows has no directory fsync.
func (r Root) WriteAtomicBeneath(base, rel string, data []byte, perm fs.FileMode) error {
	dir, name, err := parentForMode(base, rel, true, 0o755)
	if err != nil {
		return err
	}
	removeOldTemps(dir)
	if _, err := lstatTarget(dir, name); err != nil {
		return err
	}
	tp, err := newTemp(dir, name, data, perm)
	if err != nil {
		return err
	}
	if err := os.Rename(tp, filepath.Join(dir, name)); err != nil {
		_ = os.Remove(tp)
		return err
	}
	return nil
}

// CreateExclusiveBeneath creates rel below base only when nothing exists
// there: a synced temp file is hard-linked into place, which fails
// atomically with fs.ErrExist.
func (r Root) CreateExclusiveBeneath(base, rel string, data []byte, perm fs.FileMode) error {
	return r.CreateExclusiveBeneathDirs(base, rel, data, perm, 0o755)
}

// CreateExclusiveBeneathDirs is CreateExclusiveBeneath creating missing
// parent directories with mode dirPerm.
func (r Root) CreateExclusiveBeneathDirs(base, rel string, data []byte, perm, dirPerm fs.FileMode) error {
	dir, name, err := parentForMode(base, rel, true, dirPerm)
	if err != nil {
		return err
	}
	removeOldTemps(dir)
	if _, err := lstatTarget(dir, name); err != nil {
		return err
	}
	tp, err := newTemp(dir, name, data, perm)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tp) }()
	if err := link(tp, filepath.Join(dir, name)); err != nil {
		return linkError(base+"/"+rel, err)
	}
	return nil
}

// RemoveBeneath deletes the file rel below base; a missing file is not an
// error and a reparse point is refused.
func (r Root) RemoveBeneath(base, rel string) error {
	return removeBeneath(base, rel, false)
}

// RemoveEmptyDirBeneath deletes the empty directory rel below base; a
// missing one is not an error. A directory that is not empty, a file and a
// reparse point are refused and left alone.
func (r Root) RemoveEmptyDirBeneath(base, rel string) error {
	return removeBeneath(base, rel, true)
}

func removeBeneath(base, rel string, wantDir bool) error {
	dir, name, err := parentForMode(base, rel, false, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	fi, err := lstatTarget(dir, name)
	if err != nil || fi == nil {
		return err
	}
	p := filepath.Join(dir, name)
	if fi.IsDir() != wantDir {
		e := syscall.EISDIR
		if wantDir {
			e = syscall.ENOTDIR
		}
		return &fs.PathError{Op: "remove", Path: p, Err: e}
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
