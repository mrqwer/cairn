package events

import (
	"context"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// notify signals each rename into dir (how seq is replaced) until ctx
// ends; nil when inotify cannot be set up, closed when it fails later or
// dir itself goes away (removed or moved: the watch is then gone, and
// Watch polls until it can watch the new dir).
func notify(ctx context.Context, dir string) <-chan struct{} {
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		return nil
	}
	if _, err := unix.InotifyAddWatch(fd, dir, unix.IN_MOVED_TO|unix.IN_CLOSE_WRITE|unix.IN_DELETE_SELF|unix.IN_MOVE_SELF); err != nil {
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
			n, err := f.Read(buf)
			if err != nil || dirGone(buf[:n]) {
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

// dirGone reports whether the events in buf say the watched dir itself
// went away (IN_IGNORED follows the end of every watch).
func dirGone(buf []byte) bool {
	const gone = unix.IN_DELETE_SELF | unix.IN_MOVE_SELF | unix.IN_IGNORED
	for len(buf) >= unix.SizeofInotifyEvent {
		ev := (*unix.InotifyEvent)(unsafe.Pointer(&buf[0]))
		if ev.Mask&gone != 0 {
			return true
		}
		next := unix.SizeofInotifyEvent + int(ev.Len)
		if next > len(buf) {
			break
		}
		buf = buf[next:]
	}
	return false
}
