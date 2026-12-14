package events

import (
	"context"
	"os"

	"golang.org/x/sys/unix"
)

// notify signals each rename into dir (how seq is replaced) until ctx
// ends; nil when inotify cannot be set up, closed when it fails later.
func notify(ctx context.Context, dir string) <-chan struct{} {
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		return nil
	}
	if _, err := unix.InotifyAddWatch(fd, dir, unix.IN_MOVED_TO|unix.IN_CLOSE_WRITE); err != nil {
		_ = unix.Close(fd)
		return nil
	}
	// A non-blocking fd is read through the runtime poller, so Close
	// ends a pending Read.
	f := os.NewFile(uintptr(fd), "inotify")
	stop := context.AfterFunc(ctx, func() { _ = f.Close() })
	out := make(chan struct{}, 1)
	go func() {
		defer close(out)
		defer stop()
		buf := make([]byte, 64*(unix.SizeofInotifyEvent+unix.NAME_MAX+1))
		for {
			if _, err := f.Read(buf); err != nil {
				_ = f.Close()
				return
			}
			select {
			case out <- struct{}{}:
			default: // one wake-up already waits
			}
		}
	}()
	return out
}
