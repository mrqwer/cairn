//go:build windows

package winterm

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Term is a program running in a pseudo console (ConPTY).
type Term struct {
	pid     int
	started string

	proc    windows.Handle
	con     windows.Handle
	inMu    sync.Mutex
	in      *os.File
	copied  chan struct{} // closed when all output was shown
	done    chan struct{} // closed when the tool has ended
	restore func()
}

// Start starts the program in a pseudo console shown in this console, or in
// o.Stdin and o.Stdout when given.
func Start(o Options) (_ *Term, err error) {
	bin, stdin, stdout := o.Bin, o.Stdin, o.Stdout
	if e := strings.ToLower(filepath.Ext(bin)); e != ".exe" {
		return nil, fmt.Errorf("%s: cairn-desk run needs the .exe version of the tool", bin)
	}
	t := &Term{copied: make(chan struct{}), done: make(chan struct{}), restore: func() {}}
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
	size, _ := consoleSize()
	err = windows.CreatePseudoConsole(size, inR, outW, 0, &t.con)
	_ = windows.CloseHandle(inR)
	_ = windows.CloseHandle(outW)
	if err != nil {
		_, _ = t.in.Close(), out.Close()
		return nil, fmt.Errorf("pseudo console: %w", err)
	}
	if err := t.start(bin, o.Args, o.Env, o.Dir); err != nil {
		go func() { _, _ = io.Copy(io.Discard, out) }()
		windows.ClosePseudoConsole(t.con)
		_ = t.in.Close()
		return nil, fmt.Errorf("start %s: %w", bin, err)
	}
	if stdout == nil {
		t.restore = rawConsole()
		stdout = os.Stdout
		go t.follow(size)
	}
	if stdin == nil {
		go t.keys()
	} else {
		go func() { _, _ = io.Copy(writerFunc(t.write), stdin) }()
	}
	go func() {
		_, _ = io.Copy(stdout, out)
		_, _ = io.Copy(io.Discard, out) // stdout failed: never block the tool
		_ = out.Close()
		close(t.copied)
	}()
	return t, nil
}

type writerFunc func([]byte) error

func (f writerFunc) Write(b []byte) (int, error) {
	if err := f(b); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (t *Term) start(bin string, args, env []string, dir string) error {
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
	t.proc, t.pid = pi.Process, int(pi.ProcessId)
	if at, ok := createdAt(pi.Process); ok {
		t.started = strconv.FormatInt(at, 10)
	}
	return nil
}

func (t *Term) write(b []byte) error {
	t.inMu.Lock()
	defer t.inMu.Unlock()
	_, err := t.in.Write(b)
	return err
}

// Wait waits for the program to end and gives the console back.
func (t *Term) Wait() (int, error) {
	_, err := windows.WaitForSingleObject(t.proc, windows.INFINITE)
	var code uint32
	if err == nil {
		err = windows.GetExitCodeProcess(t.proc, &code)
	}
	close(t.done)
	windows.ClosePseudoConsole(t.con)
	<-t.copied
	t.restore()
	_ = windows.CloseHandle(t.proc)
	return int(code), err
}

func consoleSize() (windows.Coord, bool) {
	var i windows.ConsoleScreenBufferInfo
	if windows.GetConsoleScreenBufferInfo(windows.Handle(os.Stdout.Fd()), &i) != nil {
		return windows.Coord{X: 120, Y: 30}, false
	}
	return windows.Coord{X: i.Window.Right - i.Window.Left + 1, Y: i.Window.Bottom - i.Window.Top + 1}, true
}

// follow passes on the window's size changes.
func (t *Term) follow(size windows.Coord) {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-t.done:
			return
		case <-tick.C:
			if n, ok := consoleSize(); ok && n != size && windows.ResizePseudoConsole(t.con, n) == nil {
				size = n
			}
		}
	}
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

// keys passes on what is typed in this console. Not through os.Stdin: it takes
// Ctrl+Z for the end of input.
func (t *Term) keys() {
	in := windows.Handle(os.Stdin.Fd())
	var mode uint32
	if windows.GetConsoleMode(in, &mode) != nil {
		_, _ = io.Copy(writerFunc(t.write), os.Stdin)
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
		if len(b) > 0 && t.write(b) != nil {
			return
		}
	}
}

// createdAt is h's creation time in 100 ns units since 1601.
func createdAt(h windows.Handle) (int64, bool) {
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return 0, false
	}
	return int64(created.HighDateTime)<<32 | int64(created.LowDateTime), true
}
