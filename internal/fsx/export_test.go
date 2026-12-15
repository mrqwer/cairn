//go:build linux || darwin

package fsx

// SetLink replaces the hard-link function and returns a restore function.
func SetLink(f func(oldname, newname string) error) (restore func()) {
	old := link
	link = f
	return func() { link = old }
}

// SetRenameat replaces the renameat syscall and returns a restore function.
func SetRenameat(f func(olddirfd int, oldpath string, newdirfd int, newpath string) error) (restore func()) {
	old := renameat
	renameat = f
	return func() { renameat = old }
}
