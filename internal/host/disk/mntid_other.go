//go:build !linux

package disk

// mntID: only linux reports mount ids (0); the walk then stays on the
// root's device alone.
var mntID = func(int, string) (uint64, error) { return 0, nil }
