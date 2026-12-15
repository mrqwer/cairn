package disk

import "golang.org/x/sys/unix"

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
