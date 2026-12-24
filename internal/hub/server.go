// Package hub is the cairn team server: members, handoffs (spec, points, contract) and
// notifications, stored as files under one data directory. It never runs anything on a
// member's machine and stores no code: only spec text, messages, contracts and states.
//
// One hub process per data directory.
package hub

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
)

// readTimeout bounds reading one request, body included.
var readTimeout = 30 * time.Second

// Config is how `hub serve` runs.
type Config struct {
	Listen, Data, Cert, Key string
	// InsecureHTTP serves plain HTTP (a trusted LAN or tests only).
	InsecureHTTP bool
	// BehindProxy serves plain HTTP on a loopback address for a TLS-terminating reverse proxy
	// (nginx, caddy, tailscale serve) on the same machine.
	BehindProxy bool
	// Log gets one line per start and per error (nil: stderr).
	Log io.Writer
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

// check refuses a configuration that would serve tokens in clear text by accident.
func (c Config) check() error {
	if c.Data == "" {
		return errors.New("hub serve: --data is required (the directory the hub keeps its files in)")
	}
	if (c.Cert == "") != (c.Key == "") {
		return errors.New("hub serve: give both --cert and --key")
	}
	tlsOn := c.Cert != ""
	switch {
	case tlsOn && (c.InsecureHTTP || c.BehindProxy):
		return errors.New("hub serve: --cert/--key cannot be combined with --insecure-http or --behind-proxy")
	case c.InsecureHTTP && c.BehindProxy:
		return errors.New("hub serve: choose one of --insecure-http and --behind-proxy")
	case !tlsOn && !c.InsecureHTTP && !c.BehindProxy:
		return errors.New("hub serve: the hub needs TLS: give --cert and --key, or run it behind a TLS proxy with --behind-proxy (loopback only), or use --insecure-http on a trusted network")
	}
	if c.BehindProxy {
		host, _, err := net.SplitHostPort(c.Listen)
		if err != nil || !loopback(host) {
			return fmt.Errorf("hub serve: --behind-proxy listens on loopback only (e.g. 127.0.0.1:8740), not %q", c.Listen)
		}
	}
	if tlsOn {
		if _, err := tls.LoadX509KeyPair(c.Cert, c.Key); err != nil {
			return fmt.Errorf("hub serve: %w", err)
		}
	}
	return nil
}

// Serve runs the hub until ctx ends.
func Serve(ctx context.Context, c Config) error {
	if err := c.check(); err != nil {
		return err
	}
	out := c.Log
	if out == nil {
		out = os.Stderr
	}
	s, err := newServer(c.Data, time.Now, log.New(out, "hub: ", log.LstdFlags))
	if err != nil {
		return err
	}
	s.behindProxy = c.BehindProxy
	ln, err := net.Listen("tcp", c.Listen)
	if err != nil {
		s.close()
		return err
	}
	// No WriteTimeout: event streams stay open. ReadTimeout bounds reading a request (a join
	// body trickled forever); the stream handler lifts it for its own connection.
	srv := &http.Server{Handler: s.handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: readTimeout, IdleTimeout: 2 * time.Minute,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12}, ErrorLog: s.log}
	errc := make(chan error, 1)
	scheme := "http"
	go func() {
		if c.Cert != "" {
			errc <- srv.ServeTLS(ln, c.Cert, c.Key)
			return
		}
		errc <- srv.Serve(ln)
	}()
	if c.Cert != "" {
		scheme = "https"
	}
	s.log.Printf("serving %s://%s, data %s", scheme, ln.Addr(), c.Data)
	select {
	case err := <-errc:
		s.close()
		return err
	case <-ctx.Done():
	}
	s.close() // ends the event streams
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		_ = srv.Close()
	}
	return nil
}

type server struct {
	data string
	now  func() time.Time
	log  *log.Logger

	mu        sync.Mutex // handoffs, nextID, events, subs
	handoffs  map[string]*handoff.Handoff
	nextID    int
	events    []client.Event // the last keepEvents
	lastEvent int64
	logged    int                      // lines in events.jsonl
	subs      map[chan struct{}]string // event stream wake-ups → member

	joinMu    sync.Mutex
	joinTries map[string][]time.Time

	behindProxy bool // loopback listen: the join rate limit keys on X-Forwarded-For

	done     chan struct{}
	doneOnce sync.Once
	unlock   func() // releases hub.lock
}

func newServer(data string, now func() time.Time, lg *log.Logger) (_ *server, err error) {
	if err := os.MkdirAll(data, 0o700); err != nil {
		return nil, err
	}
	// One hub process per data dir: two would hand out the same ids and lose handoffs.
	unlock, err := flockFile(filepath.Join(data, hubLock), 0)
	if errors.Is(err, fsx.ErrWouldBlock) {
		return nil, fmt.Errorf("another hub is already serving %s (it holds %s); stop it first", data, filepath.Join(data, hubLock))
	}
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			unlock()
		}
	}()
	hs, next, err := loadHandoffs(data)
	if err != nil {
		return nil, err
	}
	evs, err := loadEvents(data)
	if err != nil {
		return nil, err
	}
	s := &server{data: data, now: now, log: lg, handoffs: hs, nextID: next, events: evs, logged: len(evs),
		subs: map[chan struct{}]string{}, joinTries: map[string][]time.Time{}, done: make(chan struct{}), unlock: unlock}
	if len(evs) > 0 {
		s.lastEvent = evs[len(evs)-1].ID
	}
	return s, nil
}

// close ends the event streams and releases the data dir.
func (s *server) close() { s.doneOnce.Do(func() { close(s.done); s.unlock() }) }

func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/join", s.handleJoin)
	mux.HandleFunc("GET /v1/me", s.authed(s.handleMe))
	mux.HandleFunc("GET /v1/members", s.authed(s.handleMembers))
	mux.HandleFunc("GET /v1/handoffs", s.authed(s.handleList))
	mux.HandleFunc("POST /v1/handoffs", s.authed(s.handleCreate))
	mux.HandleFunc("GET /v1/handoffs/{id}", s.authed(s.handleGet))
	mux.HandleFunc("POST /v1/handoffs/{id}/messages", s.authed(s.handlePost))
	mux.HandleFunc("GET /v1/events", s.authed(s.handleEvents))
	return mux
}

// NewHandler is the hub's HTTP API on the data dir without a listener (tests, embedding).
// close ends its event streams.
func NewHandler(data string, logw io.Writer) (h http.Handler, close func(), err error) {
	if logw == nil {
		logw = io.Discard
	}
	s, err := newServer(data, time.Now, log.New(logw, "hub: ", log.LstdFlags))
	if err != nil {
		return nil, nil, err
	}
	return s.handler(), s.close, nil
}
