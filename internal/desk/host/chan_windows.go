package host

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const pipePrefix = `\\.\pipe\cairn-desk-`

// pipeListener serves a named pipe only this user can open.
type pipeListener struct {
	name   *uint16
	path   string
	sa     *windows.SecurityAttributes
	mu     sync.Mutex
	next   windows.Handle // the instance the next Accept connects (0: none yet)
	closed bool
	// accepting: an Accept waits in ConnectNamedPipe on an instance.
	accepting bool
}

// listen opens the host's channel: a named pipe whose DACL grants only
// the current user, taken as the first instance (no one can squat it).
func listen(_, id string) (net.Listener, string, error) {
	tok := windows.GetCurrentProcessToken()
	u, err := tok.GetTokenUser()
	if err != nil {
		return nil, "", err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;" + u.User.Sid.String() + ")")
	if err != nil {
		return nil, "", err
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	path := pipePrefix + id
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, "", err
	}
	l := &pipeListener{name: name, path: path, sa: sa}
	if l.next, err = l.instance(true); err != nil {
		return nil, "", err
	}
	return l, path, nil
}

func (l *pipeListener) instance(first bool) (windows.Handle, error) {
	mode := uint32(windows.PIPE_ACCESS_DUPLEX)
	if first {
		mode |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
	}
	return windows.CreateNamedPipe(l.name, mode,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		windows.PIPE_UNLIMITED_INSTANCES, 64<<10, 64<<10, 0, l.sa)
}

// Accept connects the waiting instance to the next client. An instance
// whose client left before it was connected (ERROR_NO_DATA) or that broke
// is closed and a fresh one waits instead; l.next never names a closed
// handle.
func (l *pipeListener) Accept() (net.Conn, error) {
	for {
		l.mu.Lock()
		if l.closed {
			l.mu.Unlock()
			return nil, net.ErrClosed
		}
		if l.next == 0 { // the last instance could not be made: try again
			h, err := l.instance(false)
			if err != nil {
				l.mu.Unlock()
				return nil, err
			}
			l.next = h
		}
		h := l.next
		l.accepting = true
		l.mu.Unlock()

		err := windows.ConnectNamedPipe(h, nil)

		l.mu.Lock()
		l.accepting = false
		l.next = 0 // h is this call's now
		if l.closed {
			l.mu.Unlock()
			_ = windows.CloseHandle(h)
			return nil, net.ErrClosed
		}
		if next, nerr := l.instance(false); nerr == nil {
			l.next = next
		}
		l.mu.Unlock()
		if err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			_ = windows.CloseHandle(h)
			continue
		}
		return &pipeConn{File: os.NewFile(uintptr(h), l.path)}, nil
	}
}

func (l *pipeListener) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	if !l.accepting && l.next != 0 {
		_ = windows.CloseHandle(l.next)
		l.next = 0
		l.mu.Unlock()
		return nil
	}
	l.mu.Unlock()
	// Wake the blocked ConnectNamedPipe; Accept then closes the instance.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if c, err := dial(ctx, l.path); err == nil {
		_ = c.Close()
	}
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr(l.path) }

type pipeAddr string

func (pipeAddr) Network() string  { return "pipe" }
func (a pipeAddr) String() string { return string(a) }

// pipeConn is a pipe handle in blocking mode: no deadlines (a call's
// context closes it instead).
type pipeConn struct{ *os.File }

func (c *pipeConn) LocalAddr() net.Addr              { return pipeAddr(c.Name()) }
func (c *pipeConn) RemoteAddr() net.Addr             { return pipeAddr(c.Name()) }
func (c *pipeConn) SetDeadline(time.Time) error      { return nil }
func (c *pipeConn) SetReadDeadline(time.Time) error  { return nil }
func (c *pipeConn) SetWriteDeadline(time.Time) error { return nil }

func dial(ctx context.Context, endpoint string) (net.Conn, error) {
	name, err := windows.UTF16PtrFromString(endpoint)
	if err != nil {
		return nil, err
	}
	for {
		h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil,
			windows.OPEN_EXISTING, windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IDENTIFICATION, 0)
		if err == nil {
			return &pipeConn{File: os.NewFile(uintptr(h), endpoint)}, nil
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// removeEndpoint: a pipe goes away with its host.
func removeEndpoint(Info) {}
