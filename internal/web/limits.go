package web

import (
	"net/http"
	"time"

	"github.com/mrqwer/cairn/internal/view"
)

// Limits of spec §8.3.
const (
	maxBody           = 64 << 10
	maxHeaderBytes    = 16 << 10
	maxInFlight       = 32
	readHeaderTimeout = 5 * time.Second
	idleTimeout       = 60 * time.Second
	shutdownTimeout   = 5 * time.Second
)

// capConcurrency answers 503 at once when maxInFlight requests are being
// served; it never queues.
func (s *Server) capConcurrency(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case s.slots <- struct{}{}:
		default:
			w.Header().Set("Retry-After", "1")
			http.Error(w, view.WebBusy, http.StatusServiceUnavailable)
			return
		}
		defer func() { <-s.slots }()
		next.ServeHTTP(w, r)
	})
}

// capBody refuses a declared body over maxBody before anything reads it,
// and cuts an undeclared one at maxBody (the reader then fails with
// *http.MaxBytesError).
func capBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > maxBody {
			w.Header().Set("Connection", "close")
			http.Error(w, view.WebTooLarge, http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		next.ServeHTTP(w, r)
	})
}
