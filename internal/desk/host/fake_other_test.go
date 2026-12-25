//go:build !linux && !darwin

package host

// The pty tests run on Linux and macOS; Windows builds and vets only.
func fakeTool() {}
