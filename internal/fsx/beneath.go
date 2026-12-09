//go:build linux

package fsx

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var (
	// ErrUnsafePath is returned for a relative path that is empty, absolute,
	// or contains ".", "..", empty segments or control characters.
	ErrUnsafePath = errors.New("unsafe path")
	// ErrSymlink is returned when a path component is a symlink; symlinks
	// below a confined base are never followed.
	ErrSymlink = errors.New("symlink, not followed")
	// ErrTooLarge is returned when a file exceeds the caller's size limit.
	ErrTooLarge = errors.New("file too large")
)

// Test seams.
var (
	openat2  = unix.Openat2
	renameat = unix.Renameat
)

const staleTemp = time.Hour

// tempRe matches exactly the names tempName generates.
var tempRe = regexp.MustCompile(`^\..+\.tmp[0-9a-f]{12}$`)

// CleanRel refuses relative paths that could leave their base or hide
// something: empty, absolute, "." or ".." segments, empty segments and
// control characters.
func CleanRel(rel string) error {
	if rel == "" || rel[0] == '/' {
		return fmt.Errorf("%w: %q", ErrUnsafePath, rel)
	}
	for _, c := range []byte(rel) {
		if c < 0x20 || c == 0x7f {
			return fmt.Errorf("%w: %q has a control character", ErrUnsafePath, rel)
		}
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%w: %q", ErrUnsafePath, rel)
		}
	}
	return nil
}

func split(rel string) (dir []string, name string) {
	parts := strings.Split(rel, "/")
	return parts[:len(parts)-1], parts[len(parts)-1]
}

func openBase(base string) (int, error) {
	if !strings.HasPrefix(base, "/") {
		return -1, fmt.Errorf("%w: base %q is not absolute", ErrUnsafePath, base)
	}
	for {
		fd, err := unix.Open(base, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if err != unix.EINTR {
			return fd, err
		}
	}
}

// isSymlink reports whether name in dirfd is a symlink (not followed).
func isSymlink(dirfd int, name string) bool {
	var st unix.Stat_t
	return unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK
}

// symErr maps the errors a refused symlink produces to ErrSymlink.
func symErr(dirfd int, name string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, unix.ELOOP):
		return ErrSymlink
	case errors.Is(err, unix.ENOTDIR) && isSymlink(dirfd, name):
		return ErrSymlink
	}
	return err
}

// descend opens each directory component below dirfd without following
// symlinks, creating missing ones when mkdir is set. The caller owns the
// returned fd; dirfd is left open.
func descend(dirfd int, parts []string, mkdir bool) (int, error) {
	return descendMode(dirfd, parts, mkdir, 0o755)
}

// descendMode is descend creating missing directories with mode dirPerm
// (before the umask).
func descendMode(dirfd int, parts []string, mkdir bool, dirPerm fs.FileMode) (int, error) {
	cur, err := unix.FcntlInt(uintptr(dirfd), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	for _, p := range parts {
		next, err := unix.Openat(cur, p, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENOENT) && mkdir {
			if err = unix.Mkdirat(cur, p, uint32(dirPerm.Perm())); err == nil || errors.Is(err, unix.EEXIST) {
				next, err = unix.Openat(cur, p, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
			}
		}
		if err != nil {
			err = symErr(cur, p, err)
			_ = unix.Close(cur)
			return -1, err
		}
		_ = unix.Close(cur)
		cur = next
	}
	return cur, nil
}

// OpenBeneath opens rel below base, which must be an absolute, already
// resolved directory. No symlink below base is followed: it uses openat2 with
// RESOLVE_BENEATH|RESOLVE_NO_SYMLINKS and, where the kernel lacks it, walks
// the components with O_NOFOLLOW. rel "." opens base itself.
func (r Root) OpenBeneath(base, rel string, flag int, perm fs.FileMode) (*os.File, error) {
	if rel != "." {
		if err := CleanRel(rel); err != nil {
			return nil, err
		}
	}
	bfd, err := openBase(base)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: base, Err: err}
	}
	defer func() { _ = unix.Close(bfd) }()
	if rel == "." {
		fd, err := unix.Openat(bfd, ".", flag|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, &fs.PathError{Op: "open", Path: base, Err: err}
		}
		return os.NewFile(uintptr(fd), base), nil
	}
	fd, err := openAt2(bfd, rel, flag, perm)
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EPERM) || errors.Is(err, unix.E2BIG) {
		fd, err = openWalk(bfd, rel, flag, perm)
	}
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: base + "/" + rel, Err: mapOpenErr(err)}
	}
	return os.NewFile(uintptr(fd), base+"/"+rel), nil
}

func mapOpenErr(err error) error {
	switch {
	case errors.Is(err, unix.ELOOP):
		return ErrSymlink
	case errors.Is(err, unix.EXDEV):
		return ErrUnsafePath
	}
	return err
}

func openAt2(bfd int, rel string, flag int, perm fs.FileMode) (int, error) {
	how := unix.OpenHow{
		Flags:   uint64(flag | unix.O_CLOEXEC),
		Mode:    uint64(perm.Perm()),
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS,
	}
	for {
		fd, err := openat2(bfd, rel, &how)
		if err != unix.EINTR {
			return fd, err
		}
	}
}

func openWalk(bfd int, rel string, flag int, perm fs.FileMode) (int, error) {
	dir, name := split(rel)
	pfd, err := descend(bfd, dir, flag&unix.O_CREAT != 0)
	if err != nil {
		return -1, err
	}
	defer func() { _ = unix.Close(pfd) }()
	fd, err := unix.Openat(pfd, name, flag|unix.O_NOFOLLOW|unix.O_CLOEXEC, uint32(perm.Perm()))
	if errors.Is(err, unix.ENOTDIR) && isSymlink(pfd, name) {
		return -1, unix.ELOOP
	}
	return fd, err
}

// ReadFileBeneath reads rel below base, failing with ErrTooLarge when it
// holds more than max bytes. Only regular files are read.
func (r Root) ReadFileBeneath(base, rel string, max int64) ([]byte, fs.FileInfo, error) {
	f, err := r.OpenBeneath(base, rel, os.O_RDONLY|unix.O_NONBLOCK, 0)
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
	f, err := r.OpenBeneath(base, rel, os.O_RDONLY|unix.O_DIRECTORY, 0)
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

func tempName(name string) (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "." + name + ".tmp" + hex.EncodeToString(b[:]), nil
}

// newTemp creates and fills a synced temp file in dirfd and returns its name.
func newTemp(dirfd int, name string, data []byte, mode fs.FileMode) (string, error) {
	tn, err := tempName(name)
	if err != nil {
		return "", err
	}
	fd, err := unix.Openat(dirfd, tn, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return "", err
	}
	f := os.NewFile(uintptr(fd), tn)
	fail := func(err error) (string, error) {
		_ = f.Close()
		_ = unix.Unlinkat(dirfd, tn, 0)
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		return fail(err)
	}
	if err := f.Chmod(mode.Perm()); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		_ = unix.Unlinkat(dirfd, tn, 0)
		return "", err
	}
	return tn, nil
}

// removeOldTemps deletes stale temp files left in dirfd by crashed writers.
func removeOldTemps(dirfd int) {
	fd, err := unix.Openat(dirfd, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return
	}
	d := os.NewFile(uintptr(fd), ".")
	defer func() { _ = d.Close() }()
	ents, err := d.ReadDir(-1)
	if err != nil {
		return
	}
	for _, e := range ents {
		n := e.Name()
		if !tempRe.MatchString(n) || !e.Type().IsRegular() {
			continue
		}
		// Stat relative to dirfd: DirEntry.Info would resolve "." against the cwd.
		var st unix.Stat_t
		if unix.Fstatat(dirfd, n, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && time.Since(time.Unix(st.Mtim.Unix())) > staleTemp {
			_ = unix.Unlinkat(dirfd, n, 0)
		}
	}
}

// parentFor opens the directory that holds rel (creating it when mkdir).
func parentFor(base, rel string, mkdir bool) (pfd int, name string, err error) {
	return parentForMode(base, rel, mkdir, 0o755)
}

// parentForMode is parentFor creating missing directories with dirPerm.
func parentForMode(base, rel string, mkdir bool, dirPerm fs.FileMode) (pfd int, name string, err error) {
	if err := CleanRel(rel); err != nil {
		return -1, "", err
	}
	bfd, err := openBase(base)
	if err != nil {
		return -1, "", &fs.PathError{Op: "open", Path: base, Err: err}
	}
	defer func() { _ = unix.Close(bfd) }()
	dir, name := split(rel)
	pfd, err = descendMode(bfd, dir, mkdir, dirPerm)
	if err != nil {
		return -1, "", &fs.PathError{Op: "open", Path: base + "/" + rel, Err: err}
	}
	return pfd, name, nil
}

func syncDir(fd int) error {
	for {
		if err := unix.Fsync(fd); err != unix.EINTR {
			return err
		}
	}
}

// WriteAtomicBeneath writes data to rel below base through a temp file in the
// same directory (fsync, renameat, directory fsync), creating missing parent
// directories. An existing target keeps its mode; perm applies to new files.
// A symlink at the target is refused.
func (r Root) WriteAtomicBeneath(base, rel string, data []byte, perm fs.FileMode) error {
	pfd, name, err := parentFor(base, rel, true)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(pfd) }()
	removeOldTemps(pfd)
	mode := perm
	var st unix.Stat_t
	switch err := unix.Fstatat(pfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); {
	case err == nil:
		if st.Mode&unix.S_IFMT == unix.S_IFLNK {
			return ErrSymlink
		}
		mode = fs.FileMode(st.Mode & 0o777) // no setuid/setgid/sticky carried over
	case !errors.Is(err, unix.ENOENT):
		return err
	}
	tn, err := newTemp(pfd, name, data, mode)
	if err != nil {
		return err
	}
	if err := renameat(pfd, tn, pfd, name); err != nil {
		_ = unix.Unlinkat(pfd, tn, 0)
		return err
	}
	return syncDir(pfd)
}

// CreateExclusiveBeneath creates rel below base only when nothing exists
// there: a synced temp file is hard-linked into place with linkat, which fails
// atomically with fs.ErrExist. There is no fallback for filesystems without
// hard links (see CreateExclusive).
func (r Root) CreateExclusiveBeneath(base, rel string, data []byte, perm fs.FileMode) error {
	return r.CreateExclusiveBeneathDirs(base, rel, data, perm, 0o755)
}

// CreateExclusiveBeneathDirs is CreateExclusiveBeneath creating missing
// parent directories with mode dirPerm (private trees: 0700).
func (r Root) CreateExclusiveBeneathDirs(base, rel string, data []byte, perm, dirPerm fs.FileMode) error {
	pfd, name, err := parentForMode(base, rel, true, dirPerm)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(pfd) }()
	removeOldTemps(pfd)
	if isSymlink(pfd, name) {
		return ErrSymlink
	}
	tn, err := newTemp(pfd, name, data, perm)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Unlinkat(pfd, tn, 0) }()
	if err := unix.Linkat(pfd, tn, pfd, name, 0); err != nil {
		return linkError(base+"/"+rel, err)
	}
	return syncDir(pfd)
}

// RemoveBeneath deletes rel below base; a missing file is not an error and a
// symlink is refused.
func (r Root) RemoveBeneath(base, rel string) error {
	pfd, name, err := parentFor(base, rel, false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	defer func() { _ = unix.Close(pfd) }()
	if isSymlink(pfd, name) {
		return ErrSymlink
	}
	if err := unix.Unlinkat(pfd, name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	return nil
}

// RemoveEmptyDirBeneath deletes the empty directory rel below base; a
// missing one is not an error. A directory that is not empty, a file and a
// symlink are refused and left alone.
func (r Root) RemoveEmptyDirBeneath(base, rel string) error {
	pfd, name, err := parentFor(base, rel, false)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	defer func() { _ = unix.Close(pfd) }()
	if isSymlink(pfd, name) {
		return ErrSymlink
	}
	if err := unix.Unlinkat(pfd, name, unix.AT_REMOVEDIR); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	return nil
}
