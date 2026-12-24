package web

import (
	"io"
	"net/http"
	"strings"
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
	noteMaxBody = 3*board.MaxNotes + 1<<10
	// hubMaxBody is the hub inbox API's cap: the hub's own (a spec and a
	// contract of 256 KiB each, JSON-escaped).
	hubMaxBody        = 1 << 20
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
	// drainTimeout bounds how long a refused over-long body is read and
	// thrown away before the 413 goes out (tooLarge).
	drainTimeout = 2 * time.Second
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
// /ui/note) before anything past it reads, and cuts an undeclared one there (the reader then fails with
// *http.MaxBytesError). A request with a body gets a read deadline of
// bodyTimeout; whoever reads the whole body clears it (checkWrite), so a
// long handler is not cut. Requests without a body get none: a read
// deadline would also end net/http's background read and cancel the
// request's context.
func (s *Server) capBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := bodyCap(r)
		if r.ContentLength > limit {
			tooLarge(w, r)
			return
		}
		if r.ContentLength != 0 {
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(s.bodyTimeout))
		}
		r.Body = &cappedBody{ReadCloser: http.MaxBytesReader(w, r.Body, limit), raw: r.Body}
		next.ServeHTTP(w, r)
	})
}

// bodyCap is the most a request body may hold: maxBody, or noteMaxBody
// for POST /ui/note.
func bodyCap(r *http.Request) int64 {
	if r.Method == http.MethodPost && r.URL.Path == "/ui/note" {
		return noteMaxBody
	}
	if strings.HasPrefix(r.URL.Path, hubPrefix+"/") {
		return hubMaxBody
	}
	return maxBody
}

// cappedBody is a request body cut at limit that keeps the raw body
// underneath, so tooLarge can throw away what is left of it.
type cappedBody struct {
	io.ReadCloser
	raw io.ReadCloser
}

// tooLarge answers 413 to a body over its route's cap. It first reads
// and throws away the rest of the body, up to twice the cap and for at
// most drainTimeout: a server that closes the connection on unread
// request bytes makes the kernel reset it, and the client (a phone
// sending an over-long note) then sees a network error instead of the
// answer. A body larger than that, or one the client holds back for
// "Expect: 100-continue", is not read: it is refused at once and the
// connection closed as before.
func tooLarge(w http.ResponseWriter, r *http.Request) {
	raw, limit := r.Body, bodyCap(r)
	if c, ok := r.Body.(*cappedBody); ok {
		raw = c.raw
	}
	drain := 2 * limit
	if raw != nil && r.ContentLength <= drain && r.Header.Get("Expect") == "" {
		_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(drainTimeout))
		_, _ = io.Copy(io.Discard, io.LimitReader(raw, drain))
	}
	refuse(w, view.WebTooLarge, http.StatusRequestEntityTooLarge)
}
