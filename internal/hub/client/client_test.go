package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestAPIError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, `{"error":"missing bearer token"}`, http.StatusUnauthorized)
			return
		}
		http.Error(w, "plain text failure", http.StatusBadGateway)
	}))
	defer ts.Close()
	_, err := (&Client{URL: ts.URL}).Me(context.Background())
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != 401 || ae.Msg != "missing bearer token" {
		t.Fatalf("err %v", err)
	}
	_, err = (&Client{URL: ts.URL + "/", Token: "tok"}).Get(context.Background(), "1")
	if !errors.As(err, &ae) || ae.Status != 502 || ae.Msg != "plain text failure" {
		t.Fatalf("err %v", err)
	}
}

// Events reconnects after the stream drops, resuming with the last id it saw.
func TestEventsReconnect(t *testing.T) {
	ReconnectMin, ReconnectMax = 10*time.Millisecond, 20*time.Millisecond
	var mu sync.Mutex
	var lastIDs []string
	conns := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		conns++
		n := conns
		lastIDs = append(lastIDs, r.Header.Get("Last-Event-ID"))
		mu.Unlock()
		if n == 3 {
			http.Error(w, `{"error":"unknown token"}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, ": hi\n\nid: %d\nevent: new\ndata: {\"id\":%d,\"kind\":\"new\",\"handoff\":\"%d\"}\n\n", n*10, n*10, n)
		// Then the connection ends (hub restart).
	}))
	defer ts.Close()
	ch, err := (&Client{URL: ts.URL, Token: "t"}).Events(context.Background(), "5")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for e := range ch { // closes when the hub refuses the token
		got = append(got, e.Handoff)
	}
	mu.Lock()
	defer mu.Unlock()
	if fmt.Sprint(got) != "[1 2]" || fmt.Sprint(lastIDs) != "[5 10 20]" {
		t.Fatalf("got %v, last ids %v", got, lastIDs)
	}
}

func TestEventsFirstConnectError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"unknown token"}`, http.StatusUnauthorized)
	}))
	defer ts.Close()
	if _, err := (&Client{URL: ts.URL, Token: "t"}).Events(context.Background(), ""); err == nil {
		t.Fatal("no error")
	}
}
