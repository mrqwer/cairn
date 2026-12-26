package host

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

// Clients that leave before Accept connects them do not break the channel.
func TestPipeSurvivesClientsThatLeave(t *testing.T) {
	ln, ep, err := listen("", randHex(8))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for range 3 { // connect to the waiting instance and leave at once
		c, err := dial(ctx, ep)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
	}
	got := make(chan string, 1)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			b, _ := io.ReadAll(io.LimitReader(c, 5))
			_ = c.Close()
			if len(b) > 0 {
				got <- string(b)
				return
			}
		}
	}()
	c, err := dial(ctx, ep)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	select {
	case s := <-got:
		if s != "hello" {
			t.Fatal(s)
		}
	case <-ctx.Done():
		t.Fatal("no connection accepted")
	}
	_ = c.Close()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ln.Accept(); err != net.ErrClosed {
		t.Fatalf("Accept after Close: %v", err)
	}
}
