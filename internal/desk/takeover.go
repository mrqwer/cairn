package desk

import (
	"errors"
	"net/http"
	"os"
	"strconv"
	"time"
)

var errElsewhere = errors.New("this conversation is open in another claude; close it there first")

// startedHere says whether pid descends from this desk. A var for tests.
var startedHere = func(pid int) bool { return descends(pid, os.Getpid()) }

func descends(pid, from int) bool {
	up := parentPIDs()
	for range 32 {
		p, ok := up[pid]
		if !ok || p <= 0 {
			return false
		}
		if p == from {
			return true
		}
		pid = p
	}
	return false
}

type openNow struct {
	openIn
	Running string `json:"running,omitempty"` // key of the live desk session
	Size    int64  `json:"size"`              // of the transcript: it grows with every message
	Sent    string `json:"sent,omitempty"`    // see sentState; asked for with after and sum
}

// openState says where a conversation is open now, without its messages.
func (s *Server) openState(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectOr404(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	tool, id := q.Get("tool"), q.Get("id")
	dir, err := s.resolveAccount(tool, q.Get("account"), id, p.Path)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	out := openNow{openIn: s.elsewhere(tool, dir, id)}
	path := findConversation(tool, dir, id, p.Path)
	if fi, err := os.Stat(path); err == nil {
		out.Size = fi.Size()
	}
	if after, err := strconv.ParseInt(q.Get("after"), 10, 64); err == nil && after >= 0 && path != "" {
		out.Sent = sentState(path, sentMark{After: after, Sum: q.Get("sum")})
	}
	for _, si := range s.sess.list(p.ID) {
		if si.Running && si.Tool == tool && si.ID == id {
			out.Running = si.Key
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// takeOver ends the claude that has the conversation open in a terminal, so it
// can continue here. Only an idle one: nothing it was doing is cut off.
func (s *Server) takeOver(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectOr404(w, r)
	if !ok {
		return
	}
	var in struct {
		Tool    string `json:"tool"`
		ID      string `json:"id"`
		Account string `json:"account"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	dir, err := s.resolveAccount(in.Tool, in.Account, in.ID, p.Path)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if findConversation(in.Tool, dir, in.ID, p.Path) == "" {
		fail(w, http.StatusNotFound, errors.New("no such conversation in this project"))
		return
	}
	o := openElsewhere(in.Tool, dir)[in.ID]
	switch {
	case o.Where == "": // closed meanwhile
		w.WriteHeader(http.StatusNoContent)
		return
	case o.Where != "terminal":
		err = errors.New("claude runs it in the background; stop it there")
	case o.State != "idle":
		err = errors.New("claude is busy in the terminal; take it over when it is idle")
	}
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	if err := endProcess(o.pid, o.started); err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	for range 50 {
		if openElsewhere(in.Tool, dir)[in.ID].Where == "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	fail(w, http.StatusConflict, errors.New("it is still open in a terminal; close it there"))
}
