package confighub

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/mrqwer/cairn/v3/internal/fsx"
)

// Test seams of the apply engine.

// SetBeforeWrite installs a func called with each target path before it is
// re-read under the lock; it returns a restore func.
func SetBeforeWrite(f func(path string)) (restore func()) {
	old := beforeWrite
	beforeWrite = f
	return func() { beforeWrite = old }
}

// SetRenameFail makes fsx's rename of the temp file over abs fail, after
// the temp file was written: the old bytes must stay and no temp remain.
func SetRenameFail(abs string) (restore func()) {
	return fsx.SetRenameFailForTest(func(name string) bool { return name == filepath.Base(abs) })
}

// SetCreateFailThen is SetCreateFail running then before failing.
func SetCreateFailThen(abs string, then func()) (restore func()) {
	old := createExclusive
	createExclusive = func(base, rel string, data []byte) error {
		if filepath.Join(base, rel) == abs {
			_ = os.MkdirAll(filepath.Dir(abs), 0o755)
			then()
			return errors.New("create failed")
		}
		return old(base, rel, data)
	}
	return func() { createExclusive = old }
}

// SetCreateFail makes the exclusive create of abs fail after its parent
// directories were made.
func SetCreateFail(abs string) (restore func()) {
	old := createExclusive
	createExclusive = func(base, rel string, data []byte) error {
		if filepath.Join(base, rel) == abs {
			_ = os.MkdirAll(filepath.Dir(abs), 0o755)
			return errors.New("create failed")
		}
		return old(base, rel, data)
	}
	return func() { createExclusive = old }
}

// TrustEverything makes every executable item count as trusted (trust
// arrives with a later task); it returns a restore func.
func TrustEverything() (restore func()) {
	old := trustedSeam
	trustedSeam = func(Item, string) bool { return true }
	return func() { trustedSeam = old }
}

// SetSecretTimeout shortens the secret command timeout.
func SetSecretTimeout(d time.Duration) (restore func()) {
	old := secretTimeout
	secretTimeout = d
	return func() { secretTimeout = old }
}

// SetAfterWrite runs then right after the atomic write of abs.
func SetAfterWrite(abs string, then func()) (restore func()) {
	old := writeAtomic
	writeAtomic = func(base, rel string, data []byte) error {
		err := old(base, rel, data)
		if err == nil && filepath.Join(base, rel) == abs {
			then()
		}
		return err
	}
	return func() { writeAtomic = old }
}

// SetNativeTimeout shortens the native command timeout.
func SetNativeTimeout(d time.Duration) (restore func()) {
	old := nativeTimeout
	nativeTimeout = d
	return func() { nativeTimeout = old }
}

// SetAfterNativeRemove runs f right after a native remove command.
func SetAfterNativeRemove(f func()) (restore func()) {
	old := afterNativeRemove
	afterNativeRemove = f
	return func() { afterNativeRemove = old }
}

// SetNativeBudget shortens the time budget of all native commands of one
// apply, rm or undo.
func SetNativeBudget(d time.Duration) (restore func()) {
	old := nativeBudget
	nativeBudget = d
	return func() { nativeBudget = old }
}

// SetAfterAdoptPlan runs f on the plan Adopt checks its adopted items
// against, before the check.
func SetAfterAdoptPlan(f func(p *Plan)) (restore func()) {
	old := afterAdoptPlan
	afterAdoptPlan = f
	return func() { afterAdoptPlan = old }
}

// ForceState gives a step another state, not held back by trust.
func (s *Step) ForceState(state string) { s.Rendering.State, s.gated = state, false }

// SetGitLookPath replaces the lookup of git for TrackedByGit.
func SetGitLookPath(f func(string) (string, error)) (restore func()) {
	old := gitLookPath
	gitLookPath = f
	return func() { gitLookPath = old }
}
