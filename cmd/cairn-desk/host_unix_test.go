//go:build linux || darwin

package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/desk/host"
)

type lockedBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// echoTool, the test binary run with CAIRN_DESK_TEST_ECHO=1, prints each
// line it reads (paste markers kept, so the test sees how it was typed).
func echoTool() {
	sc := bufio.NewScanner(os.Stdin)
	fmt.Print("echo ready\r\n")
	for sc.Scan() {
		fmt.Printf("line %q\r\n", sc.Text())
	}
}

func TestSendAndQueueToHostedSession(t *testing.T) {
	state := home(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out := &lockedBuf{}
	pr, pw := io.Pipe()
	defer func() { _ = pw.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	ready := make(chan host.Info, 1)
	go func() {
		code, _ := host.Run(ctx, host.Options{State: state, Tool: "codex", Bin: self, Self: self, Dir: t.TempDir(),
			Env: append(os.Environ(), "CAIRN_DESK_TEST_ECHO=1"), Stdin: pr, Stdout: out,
			Quiet: 50 * time.Millisecond, Settle: 10 * time.Millisecond, Ready: func(i host.Info) { ready <- i }})
		done <- code
	}()
	defer func() {
		cancel()
		<-done
	}()
	var info host.Info
	select {
	case info = <-ready:
	case <-time.After(10 * time.Second):
		t.Fatal("host not ready")
	}
	if s := runOK(t, "sessions"); !strings.Contains(s, info.ID[:8]) || !strings.Contains(s, "codex") {
		t.Fatal(s)
	}
	if s := runOK(t, "send", info.ID[:8], "hello", "there"); !strings.Contains(s, "queued") {
		t.Fatal(s)
	}
	for end := time.Now().Add(10 * time.Second); !strings.Contains(out.String(), "hello there"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("not typed:\n%s", out.String())
		}
	}
	// codex is working now (no notify from the echo tool): sends wait.
	runOK(t, "send", info.ID[:8], "second")
	a := runOK(t, "send", info.ID[:8], "third")
	q := runOK(t, "queue", info.ID[:8])
	if !strings.Contains(q, "1. ") || !strings.Contains(q, "second") || !strings.Contains(q, "third") {
		t.Fatal(q)
	}
	id := strings.Fields(a)[1]
	if q := runOK(t, "queue", info.ID[:8], "--move", id, "1"); strings.Index(q, "third") > strings.Index(q, "second") {
		t.Fatal(q)
	}
	if q := runOK(t, "queue", info.ID[:8], "--drop", id); strings.Contains(q, "third") {
		t.Fatal(q)
	}
	// A draft in the terminal: queue says how much was typed and when.
	if _, err := pw.Write([]byte("ab")); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		q := runOK(t, "queue", info.ID[:8])
		if strings.Contains(q, "held: unsent text in the terminal (2 characters typed at ") &&
			strings.Contains(q, "; send or clear it there, or: cairn-desk queue "+info.ID[:8]+" --release") {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("not held:\n%s", q)
		}
	}
	runOK(t, "queue", info.ID[:8], "--release") // codex still works: it waits for the turn end
}
