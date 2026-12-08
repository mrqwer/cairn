package confighub

// Test seams of the apply engine.

// SetBeforeWrite installs a func called with each target path before it is
// re-read under the lock; it returns a restore func.
func SetBeforeWrite(f func(path string)) (restore func()) {
	old := beforeWrite
	beforeWrite = f
	return func() { beforeWrite = old }
}

// SetRenameFail makes the atomic replace of abs fail the way a crash
// between the temp file and the rename does: the old bytes stay.
func SetRenameFail(abs string) (restore func()) {
	old := writeAtomic
	writeAtomic = func(base, rel string, data []byte) error {
		if joinBase(base, rel) == abs {
			return errRenameInjected
		}
		return old(base, rel, data)
	}
	return func() { writeAtomic = old }
}
