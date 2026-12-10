package term

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Event is what the Events loop delivers: decoded keys, a resize, a
// continue after a stop (redraw fully), or a terminating signal (SIGINT,
// SIGTERM, SIGHUP, or SIGHUP for a terminal that went away), after which
// the terminal is already restored and the caller should exit.
type Event struct {
	Keys   []Key
	Resize bool
	Cont   bool
	Signal os.Signal
}

// events is the state an Events loop shares with Suspend and Resume.
type events struct {
	mu     sync.Mutex
	cond   *sync.Cond
	paused bool
	done   bool
	wakeR  int
	wakeW  int
	sigs   chan os.Signal
}

func (e *events) pause(p bool) {
	e.mu.Lock()
	e.paused = p
	e.cond.Broadcast()
	e.mu.Unlock()
	e.wake()
}

func (e *events) wake() { _, _ = unix.Write(e.wakeW, []byte{0}) }

var watched = []os.Signal{syscall.SIGWINCH, syscall.SIGCONT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT, syscall.SIGTSTP}

// Events starts reading keys and watching signals until ctx is done, when
// the channel closes. SIGTSTP stops the process like Ctrl-Z (Stop); on
// SIGCONT raw mode is re-applied and the next Draw redraws fully; SIGINT,
// SIGTERM and SIGHUP restore the terminal before they are delivered. A
// lone Esc is resolved after EscTimeout. Call it once per Terminal.
func (t *Terminal) Events(ctx context.Context) <-chan Event {
	ch := make(chan Event, 16)
	var p [2]int
	if err := unix.Pipe2(p[:], unix.O_CLOEXEC|unix.O_NONBLOCK); err != nil {
		go func() {
			t.send(ctx, ch, Event{Signal: syscall.SIGHUP})
			close(ch)
		}()
		return ch
	}
	e := &events{wakeR: p[0], wakeW: p[1], sigs: make(chan os.Signal, 8)}
	e.cond = sync.NewCond(&e.mu)
	t.mu.Lock()
	e.paused = t.state != stateActive
	t.ev = e
	t.mu.Unlock()
	signal.Notify(e.sigs, watched...)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); t.readLoop(ctx, e, ch) }()
	go func() { defer wg.Done(); t.signalLoop(ctx, e, ch) }()
	go func() {
		<-ctx.Done()
		e.mu.Lock()
		e.done = true
		e.cond.Broadcast()
		e.mu.Unlock()
		e.wake()
	}()
	go func() {
		wg.Wait()
		signal.Stop(e.sigs)
		t.mu.Lock()
		t.ev = nil
		t.mu.Unlock()
		_ = unix.Close(e.wakeR)
		_ = unix.Close(e.wakeW)
		close(ch)
	}()
	return ch
}

func (t *Terminal) send(ctx context.Context, ch chan<- Event, ev Event) bool {
	select {
	case ch <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

func (t *Terminal) signalLoop(ctx context.Context, e *events, ch chan<- Event) {
	for {
		var s os.Signal
		select {
		case <-ctx.Done():
			return
		case s = <-e.sigs:
		}
		var ev Event
		switch s {
		case syscall.SIGWINCH:
			t.redrawAll()
			ev.Resize = true
		case syscall.SIGTSTP:
			_ = t.Stop()
			continue // the SIGCONT that woke us is delivered next
		case syscall.SIGCONT:
			t.cont()
			ev.Cont = true
		default:
			_ = t.Restore()
			ev.Signal = s
		}
		if !t.send(ctx, ch, ev) {
			return
		}
	}
}

// cont re-applies raw mode after a stop the program did not see coming
// (SIGSTOP), since the shell may have reset the terminal, and forces a
// full redraw.
func (t *Terminal) cont() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.state == stateActive {
		_ = t.setRaw()
		t.prev = nil
	}
}

// readLoop reads the terminal while not paused. Reading stops for good
// when ctx is done or the terminal goes away (EOF, EIO), which is
// delivered as SIGHUP.
func (t *Terminal) readLoop(ctx context.Context, e *events, ch chan<- Event) {
	var dec Decoder
	buf := make([]byte, 4096)
	fd := t.inFd
	for {
		e.mu.Lock()
		for e.paused && !e.done {
			e.cond.Wait()
		}
		done := e.done
		e.mu.Unlock()
		if done {
			return
		}
		timeout := -1
		if dl, ok := dec.Deadline(); ok {
			timeout = max(int(time.Until(dl)/time.Millisecond)+1, 1)
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}, {Fd: int32(e.wakeR), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, timeout)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			t.hangup(ctx, ch)
			return
		}
		if fds[1].Revents != 0 {
			var drain [64]byte
			for {
				if k, _ := unix.Read(e.wakeR, drain[:]); k <= 0 {
					break
				}
			}
		}
		if n == 0 {
			if keys := dec.Flush(time.Now()); len(keys) > 0 && !t.send(ctx, ch, Event{Keys: keys}) {
				return
			}
			continue
		}
		if fds[0].Revents == 0 {
			continue
		}
		e.mu.Lock()
		if e.paused || e.done {
			e.mu.Unlock()
			continue
		}
		k, err := unix.Read(fd, buf)
		e.mu.Unlock()
		if errors.Is(err, unix.EINTR) || errors.Is(err, unix.EAGAIN) {
			continue
		}
		if k <= 0 || err != nil {
			t.hangup(ctx, ch)
			return
		}
		if keys := dec.Feed(buf[:k], time.Now()); len(keys) > 0 && !t.send(ctx, ch, Event{Keys: keys}) {
			return
		}
	}
}

func (t *Terminal) hangup(ctx context.Context, ch chan<- Event) {
	_ = t.Restore()
	t.send(ctx, ch, Event{Signal: syscall.SIGHUP})
}

// Stop is Ctrl-Z: it restores the terminal, stops the process group with
// SIGTSTP and, once continued, re-enters raw mode; the next Draw redraws
// every row.
func (t *Terminal) Stop() error {
	if err := t.Suspend(); err != nil {
		return err
	}
	return errors.Join(stopSelf(), t.Resume())
}

// Guard is deferred first by every caller of Open: on a panic it restores
// the terminal and panics again; otherwise it just restores.
func Guard(t *Terminal) {
	r := recover()
	if t != nil {
		_ = t.Restore()
	}
	if r != nil {
		panic(r)
	}
}
