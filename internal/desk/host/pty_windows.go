package host

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

// term is the tool running in a pseudo console (ConPTY).
type term struct {
	proc    windows.Handle
	procID  int
	con     windows.Handle
	conMu   sync.Mutex
	conOpen bool
	inMu    sync.Mutex
	in      *os.File
	copied  chan struct{} // closed when all output was shown
	done    chan struct{} // closed when the tool has ended
	restore func()
}

// startTerm starts the tool in a pseudo console whose output goes to
// o.Out; with o.Console this console is put in raw mode and its size is
// passed on.
func startTerm(o termOptions) (_ *term, err error) {
	if e := strings.ToLower(filepath.Ext(o.Bin)); e != ".exe" {
		return nil, fmt.Errorf("%s: cairn-desk run needs the .exe version of the tool", o.Bin)
	}
	t := &term{copied: make(chan struct{}), done: make(chan struct{}), restore: func() {}}
	var inR, inW, outR, outW windows.Handle
	if err := windows.CreatePipe(&inR, &inW, nil, 0); err != nil {
		return nil, err
	}
	if err := windows.CreatePipe(&outR, &outW, nil, 0); err != nil {
		_ = windows.CloseHandle(inR)
		_ = windows.CloseHandle(inW)
		return nil, err
	}
	t.in = os.NewFile(uintptr(inW), "conpty-in")
	out := os.NewFile(uintptr(outR), "conpty-out")
	size := windows.Coord{X: 120, Y: 30}
	if o.Console {
		if s, ok := consoleSize(); ok {
			size = s
		}
	}
	err = windows.CreatePseudoConsole(size, inR, outW, 0, &t.con)
	_ = windows.CloseHandle(inR)
	_ = windows.CloseHandle(outW)
	if err != nil {
		_, _ = t.in.Close(), out.Close()
		return nil, fmt.Errorf("pseudo console: %w", err)
	}
	t.conOpen = true
	if err := t.start(o.Bin, o.Args, o.Env, o.Dir); err != nil {
		go func() { _, _ = io.Copy(io.Discard, out) }()
		t.closeConsole()
		_ = t.in.Close()
		return nil, fmt.Errorf("start %s: %w", o.Bin, err)
	}
	if o.Console {
		t.restore = rawConsole()
		go t.follow(size)
	}
	go func() {
		_, _ = io.Copy(o.Out, out)
		_, _ = io.Copy(io.Discard, out) // Out failed: never block the tool
		_ = out.Close()
		close(t.copied)
	}()
	return t, nil
}

func (t *term) start(bin string, args, env []string, dir string) error {
	al, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return err
	}
	defer al.Delete()
	// The attribute's value is the console handle itself, not a pointer to it.
	if err := al.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&t.con)), unsafe.Sizeof(t.con)); err != nil {
		return err
	}
	si := windows.StartupInfoEx{ProcThreadAttributeList: al.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	si.Flags = windows.STARTF_USESTDHANDLES // none: do not pass on our redirected ones
	app, err := windows.UTF16PtrFromString(bin)
	if err != nil {
		return err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{bin}, args...)))
	if err != nil {
		return err
	}
	if dir == "" {
		if dir, err = os.Getwd(); err != nil {
			return err
		}
	}
	cwd, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	var block []uint16
	for _, kv := range env {
		u, err := windows.UTF16FromString(kv)
		if err != nil {
			return err
		}
		block = append(block, u...)
	}
	block = append(block, 0, 0)
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(app, line, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_UNICODE_ENVIRONMENT,
		&block[0], cwd, &si.StartupInfo, &pi); err != nil {
		return err
	}
	_ = windows.CloseHandle(pi.Thread)
	t.proc, t.procID = pi.Process, int(pi.ProcessId)
	return nil
}

func (t *term) pid() int { return t.procID }

func (t *term) write(b []byte) error {
	t.inMu.Lock()
	defer t.inMu.Unlock()
	_, err := t.in.Write(b)
	return err
}

func (t *term) closeConsole() {
	t.conMu.Lock()
	defer t.conMu.Unlock()
	if t.conOpen {
		windows.ClosePseudoConsole(t.con)
		t.conOpen = false
	}
}

// hangup ends the session as a closed console does: closing the pseudo
// console ends the programs attached to it.
func (t *term) hangup() { t.closeConsole() }

// wait waits for the tool to end and gives the console back.
func (t *term) wait() (int, error) {
	_, err := windows.WaitForSingleObject(t.proc, windows.INFINITE)
	var code uint32
	if err == nil {
		err = windows.GetExitCodeProcess(t.proc, &code)
	}
	close(t.done)
	t.closeConsole()
	select {
	case <-t.copied:
	case <-time.After(2 * time.Second):
	}
	t.restore()
	_ = windows.CloseHandle(t.proc)
	return int(code), err
}

func consoleSize() (windows.Coord, bool) {
	var i windows.ConsoleScreenBufferInfo
	if windows.GetConsoleScreenBufferInfo(windows.Handle(os.Stdout.Fd()), &i) != nil {
		return windows.Coord{}, false
	}
	return windows.Coord{X: i.Window.Right - i.Window.Left + 1, Y: i.Window.Bottom - i.Window.Top + 1}, true
}

// follow passes on the window's size changes (the console has no signal
// for them).
func (t *term) follow(size windows.Coord) {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-t.done:
			return
		case <-tick.C:
			t.conMu.Lock()
			if n, ok := consoleSize(); ok && t.conOpen && n != size && windows.ResizePseudoConsole(t.con, n) == nil {
				size = n
			}
			t.conMu.Unlock()
		}
	}
}

// isConsole reports whether stdin and stdout are a console.
func isConsole() bool {
	var m uint32
	return windows.GetConsoleMode(windows.Handle(os.Stdin.Fd()), &m) == nil &&
		windows.GetConsoleMode(windows.Handle(os.Stdout.Fd()), &m) == nil
}

// rawConsole hands this console over to the tool: every key goes to it as is.
func rawConsole() (restore func()) {
	in, out := windows.Handle(os.Stdin.Fd()), windows.Handle(os.Stdout.Fd())
	var inMode, outMode uint32
	inOK, outOK := windows.GetConsoleMode(in, &inMode) == nil, windows.GetConsoleMode(out, &outMode) == nil
	if inOK {
		_ = windows.SetConsoleMode(in, inMode&^(windows.ENABLE_LINE_INPUT|windows.ENABLE_ECHO_INPUT|windows.ENABLE_PROCESSED_INPUT)|windows.ENABLE_VIRTUAL_TERMINAL_INPUT)
	}
	if outOK {
		_ = windows.SetConsoleMode(out, outMode|windows.ENABLE_PROCESSED_OUTPUT|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING|windows.DISABLE_NEWLINE_AUTO_RETURN)
	}
	return func() {
		if outOK {
			// Modes a killed tool leaves on: win32 keys, focus, mouse, paste, alternate screen, hidden cursor.
			_, _ = os.Stdout.WriteString("\x1b[?9001l\x1b[?1004l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?2004l\x1b[?1049l\x1b[?25h\x1b[0m")
			_ = windows.SetConsoleMode(out, outMode)
		}
		if inOK {
			_ = windows.SetConsoleMode(in, inMode)
		}
	}
}

// consoleKeys passes on what is typed in this console. Not through
// os.Stdin: it takes Ctrl+Z for the end of input.
func consoleKeys(fn func([]byte) error) {
	in := windows.Handle(os.Stdin.Fd())
	var mode uint32
	if windows.GetConsoleMode(in, &mode) != nil {
		_, _ = io.Copy(writerFunc(fn), os.Stdin)
		return
	}
	buf := make([]uint16, 4096)
	held := 0 // half of a surrogate pair kept from the last read
	for {
		var n uint32
		if windows.ReadConsole(in, &buf[held], uint32(len(buf)-held), &n, nil) != nil {
			return
		}
		u := buf[:held+int(n)]
		held = 0
		if len(u) > 0 && utf16.IsSurrogate(rune(u[len(u)-1])) && u[len(u)-1] < 0xdc00 {
			held = 1
		}
		var b []byte
		for _, r := range utf16.Decode(u[:len(u)-held]) {
			b = utf8.AppendRune(b, r)
		}
		if held == 1 {
			buf[0] = u[len(u)-1]
		}
		if len(b) > 0 && fn(b) != nil {
			return
		}
	}
}
