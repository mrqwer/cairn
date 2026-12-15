//go:build linux

package term

import (
	"bytes"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// openPTY opens a private pty pair through /dev/ptmx, skipping the test
// when the machine has none. Neither end becomes a controlling terminal.
func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pty available: %v", err)
	}
	// The ioctls go through SyscallConn, not Fd, which would switch the
	// master to blocking mode so that Close could not interrupt a Read.
	rc, err := master.SyscallConn()
	if err != nil {
		_ = master.Close()
		t.Skipf("no pty available: %v", err)
	}
	var n int
	var ioErr error
	if err := rc.Control(func(fd uintptr) {
		if n, ioErr = unix.IoctlGetInt(int(fd), unix.TIOCGPTN); ioErr == nil {
			ioErr = unix.IoctlSetPointerInt(int(fd), unix.TIOCSPTLCK, 0)
		}
	}); err != nil || ioErr != nil {
		_ = master.Close()
		t.Skipf("no pty available: %v %v", err, ioErr)
	}
	slave, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		_ = master.Close()
		t.Skipf("no pty available: %v", err)
	}
	if err := unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = slave.Close(); _ = master.Close() })
	return master, slave
}

// ptyLog collects everything the far side writes to the master.
type ptyLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func readMaster(master *os.File) *ptyLog {
	l := &ptyLog{}
	go func() {
		p := make([]byte, 4096)
		for {
			n, err := master.Read(p)
			l.mu.Lock()
			l.buf.Write(p[:n])
			l.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return l
}

func (l *ptyLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// waitFor waits until cond holds on the log, failing after 10 s.
func (l *ptyLog) waitFor(t *testing.T, what string, cond func(s string) bool) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if s := l.String(); cond(s) {
			return s
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; output %q", what, l.String())
	return ""
}

func getTermios(t *testing.T, f *os.File) *unix.Termios {
	t.Helper()
	tio, err := unix.IoctlGetTermios(int(f.Fd()), IoctlGetTermios)
	if err != nil {
		t.Fatal(err)
	}
	return tio
}

func sameTermios(a, b *unix.Termios) bool {
	return a.Iflag == b.Iflag && a.Oflag == b.Oflag && a.Cflag == b.Cflag && a.Lflag == b.Lflag && a.Cc == b.Cc
}
