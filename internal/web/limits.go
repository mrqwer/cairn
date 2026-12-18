package web

import (
	"net/http"
	"time"

	"github.com/mrqwer/cairn/v4/internal/board"
	"github.com/mrqwer/cairn/v4/internal/view"
)

// Limits of spec §8.3.
const (
	maxBody = 64 << 10
	// noteMaxBody is POST /ui/note's own cap: notes of up to
	// board.MaxNotes bytes, URL-encoded (3 bytes a byte at worst: Russian
	// text is 6 a character), and the other fields.
	noteMaxBody       = 3*board.MaxNotes + 1<<10
	maxHeaderBytes    = 16 << 10
	maxInFlight       = 32
	readHeaderTimeout = 5 * time.Second
	idleTimeout       = 60 * time.Second
	shutdownTimeout   = 5 * time.Second
	// bodyTimeout bounds how long a request body may take to arrive: a
	// stalled upload must not hold a concurrency slot (or a connection)
	// for ever. http.Server.ReadTimeout is not used because it would also
	// cut the SSE stream, which clears this deadline for itself.
	bodyTimeout = 10 * time.Second
	// launchCodeTTL is how long a browser launch code stays valid.
	launchCodeTTL = 60 * time.Second
)

// refuse answers code with msg and closes the connection afterwards.
func refuse(w http.ResponseWriter, msg string, code int) {
	closeAfter(w)
	http.Error(w, msg, code)
}

// closeAfter makes the connection close after this response without
// reading what is left of the request body: net/http would otherwise
// drain up to 256 KiB of it, so a stalled body would hold the connection
// (and its goroutine) open. The read deadline in the past ends that drain
// at once.
func closeAfter(w http.ResponseWriter) {
	w.Header().Set("Connection", "close")
	_ = http.NewResponseController(w).SetReadDeadline(time.Now())
}

// capConcurrency answers 503 at once when maxInFlight requests are being
// served; it never queues.
func (s *Server) capConcurrency(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case s.slots <- struct{}{}:
		default:
			w.Header().Set("Retry-After", "1")
			refuse(w, view.WebBusy, http.StatusServiceUnavailable)
			return
		}
		defer func() { <-s.slots }()
		next.ServeHTTP(w, r)
	})
}

// capBody refuses a declared body over maxBody (noteMaxBody for POST
// /ui/note) before anything reads it, and cuts an undeclared one there (the reader then fails with
// *http.MaxBytesError). A request with a body gets a read deadline of
// bodyTimeout; whoever reads the whole body clears it (checkWrite), so a
// long handler is not cut. Requests without a body get none: a read
// deadline would also end net/http's background read and cancel the
// request's context.
func (s *Server) capBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := int64(maxBody)
		if r.Method == http.MethodPost && r.URL.Path == "/ui/note" {
			limit = noteMaxBody
		}
		if r.ContentLength > limit {
			refuse(w, view.WebTooLarge, http.StatusRequestEntityTooLarge)
			return
		}
		if r.ContentLength != 0 {
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(s.bodyTimeout))
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next.ServeHTTP(w, r)
	})
}
