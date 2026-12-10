package disk

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// ErrWalkLimit is returned with a partial result when a walk stops at its
// entry limit or deadline.
var ErrWalkLimit = errors.New("disk walk limit reached")

// Walker defaults.
const (
	DefaultMaxEntries = 200_000
	DefaultWalkTime   = 30 * time.Second
)

// devOf reports the device of a file (a seam for tests).
var devOf = func(fi fs.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Dev) //nolint:unconvert // Dev is not uint64 on every platform
	}
	return 0
}

// mntID reports the mount id of name relative to dirfd without following a
// symlink (name "" means dirfd itself). A same-filesystem bind mount has
// the root's st_dev but its own mount id. It is a seam for tests; 0 means
// the kernel does not report mount ids.
var mntID = func(dirfd int, name string) (uint64, error) {
	flags := unix.AT_SYMLINK_NOFOLLOW
	if name == "" {
		flags |= unix.AT_EMPTY_PATH
	}
	var stx unix.Statx_t
	if err := unix.Statx(dirfd, name, flags, unix.STATX_MNT_ID, &stx); err != nil {
		return 0, err
	}
	if stx.Mask&unix.STATX_MNT_ID == 0 {
		return 0, nil
	}
	return stx.Mnt_id, nil
}

// Walker is a bounded walk that never follows symlinks and stays on the
// root's mount (device and mount id). Zero fields mean the defaults.
type Walker struct {
	MaxEntries int
	Deadline   time.Time
}

// FileInfo is one regular file found by a walk.
type FileInfo struct {
	Path  string
	Size  int64
	MTime time.Time
	// Nlink is the hard link count; removing a file with others frees
	// nothing.
	Nlink uint64
}

func nlinkOf(fi fs.FileInfo) uint64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Nlink) //nolint:unconvert // Nlink is not uint64 on every platform
	}
	return 1
}

// Freed is what removing f frees: 0 when other hard links remain.
func (f FileInfo) Freed() int64 {
	if f.Nlink > 1 {
		return 0
	}
	return f.Size
}

// entry is anything a walk saw below the root (not the root itself).
type entry struct {
	path string
	info fs.FileInfo
}

// rootInfo checks that root is a real directory (not a symlink to one).
func rootInfo(root string) (fs.FileInfo, error) {
	fi, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("%s: not a directory (symlinks are not followed)", root)
	}
	return fi, nil
}

// walk lists the entries under root in post-order (a directory after its
// contents). Directories on another device are listed but not entered and
// reported in foreign.
func (w Walker) walk(root string) (out []entry, foreign []string, err error) {
	rfi, err := rootInfo(root)
	if err != nil {
		return nil, nil, err
	}
	max := w.MaxEntries
	if max <= 0 {
		max = DefaultMaxEntries
	}
	deadline := w.Deadline
	if deadline.IsZero() {
		deadline = time.Now().Add(DefaultWalkTime)
	}
	dev := devOf(rfi)
	mnt, err := mntID(unix.AT_FDCWD, root)
	if err != nil {
		return nil, nil, err
	}
	n := 0
	var visit func(dir string) error
	visit = func(dir string) error {
		names, err := readNames(dir)
		if err != nil {
			return err
		}
		for _, name := range names {
			if n >= max || time.Now().After(deadline) {
				return ErrWalkLimit
			}
			n++
			p := filepath.Join(dir, name)
			fi, err := os.Lstat(p)
			if err != nil {
				continue // vanished
			}
			if fi.IsDir() {
				if m, merr := mntID(unix.AT_FDCWD, p); devOf(fi) != dev || merr != nil || m != mnt {
					foreign = append(foreign, p)
					continue
				}
				if err := visit(p); err != nil {
					return err
				}
			}
			out = append(out, entry{p, fi})
		}
		return nil
	}
	if time.Now().After(deadline) {
		return nil, nil, ErrWalkLimit
	}
	err = visit(root)
	return out, foreign, err
}

func readNames(dir string) ([]string, error) {
	f, err := os.Open(dir) //nolint:gosec // dir was Lstat'ed as a directory
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return f.Readdirnames(-1)
}

// Files lists the regular files under root. Symlinks are not followed and
// directories on another device are not entered. Past the limits it returns
// what it has with ErrWalkLimit.
func (w Walker) Files(root string) ([]FileInfo, error) {
	es, _, err := w.walk(root)
	var out []FileInfo
	for _, e := range es {
		if e.info.Mode().IsRegular() {
			out = append(out, FileInfo{Path: e.path, Size: e.info.Size(), MTime: e.info.ModTime(), Nlink: nlinkOf(e.info)})
		}
	}
	return out, err
}

// DirSizes sums regular file sizes for root and every directory at most
// depth levels below it.
func (w Walker) DirSizes(root string, depth int) (map[string]int64, error) {
	files, err := w.Files(root)
	if errors.Is(err, ErrWalkLimit) || err == nil {
		sizes := map[string]int64{root: 0}
		for _, f := range files {
			rel, rerr := filepath.Rel(root, filepath.Dir(f.Path))
			if rerr != nil {
				continue
			}
			sizes[root] += f.Size
			if rel == "." {
				continue
			}
			parts := splitPath(rel)
			for i := 0; i < len(parts) && i < depth; i++ {
				sizes[filepath.Join(append([]string{root}, parts[:i+1]...)...)] += f.Size
			}
		}
		return sizes, err
	}
	return nil, err
}

func splitPath(rel string) []string {
	var parts []string
	for rel != "." && rel != "" {
		d, f := filepath.Split(rel)
		parts = append([]string{f}, parts...)
		rel = filepath.Clean(d)
		if d == "" {
			break
		}
	}
	return parts
}
