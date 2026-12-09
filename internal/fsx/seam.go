package fsx

import "errors"

// SetRenameFailForTest is a test seam: only _test.go files may call it.
//
// It makes the rename of WriteAtomicBeneath fail, after
// the temp file was written and synced, for every target name fail
// reports; it returns a restore func. It is a seam for other packages'
// tests; production code never calls it.
func SetRenameFailForTest(fail func(name string) bool) (restore func()) {
	old := renameat
	renameat = func(olddirfd int, oldpath string, newdirfd int, newpath string) error {
		if fail(newpath) {
			return errors.New("rename failed (injected)")
		}
		return old(olddirfd, oldpath, newdirfd, newpath)
	}
	return func() { renameat = old }
}
