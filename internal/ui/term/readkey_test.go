//go:build linux

package term

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// While suspended for a handoff, ReadKey takes one key without Enter (raw
// mode, main screen), then leaves the terminal cooked again; the events
// loop stays paused and gets nothing.
func TestReadKeyWhileSuspended(t *testing.T) {
	master, slave := openPTY(t)
	log := readMaster(master)
	before := getTermios(t, slave)
	term, err := Open(slave, slave, func(string) string { return "xterm" })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = term.Restore() }()
	if term.TTY() != slave {
		t.Fatal("TTY is not the terminal's input")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := term.Events(ctx)
	if err := term.Suspend(); err != nil {
		t.Fatal(err)
	}
	// The master is read asynchronously: wait until Suspend's leave-alt-screen
	// has arrived, or the mark lands before Open's output and that output
	// would be blamed on ReadKey.
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(log.String(), "\x1b[?1049l"); {
		if time.Now().After(deadline) {
			t.Fatal("Suspend output never arrived")
		}
		time.Sleep(5 * time.Millisecond)
	}
	mark := len(log.String())
	got := make(chan error, 1)
	go func() { got <- term.ReadKey(ctx) }()
	time.Sleep(50 * time.Millisecond)
	if _, err := master.Write([]byte("x")); err != nil { // no Enter
		t.Fatal(err)
	}
	select {
	case err := <-got:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ReadKey did not return on one key")
	}
	if !sameTermios(before, getTermios(t, slave)) {
		t.Error("ReadKey left the terminal raw")
	}
	if s := log.String()[mark:]; len(s) > 0 && (strings.Contains(s, "\x1b[?1049h") || strings.Contains(s, "x")) {
		t.Errorf("ReadKey wrote %q (alt screen or echo)", s)
	}
	select {
	case ev := <-events:
		t.Errorf("event while suspended: %+v", ev)
	default:
	}

	// A context that ends stops the wait.
	cctx, ccancel := context.WithCancel(context.Background())
	go func() { got <- term.ReadKey(cctx) }()
	time.Sleep(50 * time.Millisecond)
	ccancel()
	select {
	case err := <-got:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ReadKey after cancel: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ReadKey ignored its context")
	}
	if !sameTermios(before, getTermios(t, slave)) {
		t.Error("cancelled ReadKey left the terminal raw")
	}
}

// A terminal that goes away while ReadKey waits is an error, not a key.
func TestReadKeyHangup(t *testing.T) {
	master, slave := openPTY(t)
	term, err := Open(slave, slave, func(string) string { return "xterm" })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = term.Restore() }()
	if err := term.Suspend(); err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() { got <- term.ReadKey(context.Background()) }()
	time.Sleep(50 * time.Millisecond)
	_ = master.Close()
	select {
	case err := <-got:
		if err == nil {
			t.Fatal("ReadKey reported a key after hangup")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ReadKey did not see the hangup")
	}
}
