package desk

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/index"
)

// transcriptParser is the index parser of each tool's transcripts.
var transcriptParser = map[string]string{"claude": "claude-jsonl@1", "codex": "codex-jsonl@1"}

const (
	pastPage = 60
	freshFor = time.Minute
)

// pastMsg is one item of a saved conversation: redacted, capped text.
type pastMsg struct {
	Role    string    `json:"role"` // user|assistant|tool
	Kind    string    `json:"kind"` // text|tool_use|tool_result
	At      time.Time `json:"at"`
	Text    string    `json:"text"`
	Summary string    `json:"summary,omitempty"`
}

// pastPageJSON is one page, oldest first; Prev is the next "before" (0: the
// start was reached).
type pastPageJSON struct {
	Title   string    `json:"title,omitempty"`
	Account string    `json:"account,omitempty"`
	Found   bool      `json:"found"`
	Running string    `json:"running,omitempty"` // key of the live session, if any
	openIn            // where else it is open
	Fresh   bool      `json:"fresh,omitempty"` // written within freshFor, by a program we do not know
	Size    int64     `json:"size"`
	Msgs    []pastMsg `json:"msgs"`
	Prev    int64     `json:"prev"`
}

// readPast reads the page of the transcript at path that ends before offset
// before (0: its end).
func readPast(tool, path string, before int64) ([]pastMsg, int64, error) {
	hr, ok := index.HistoryFor(transcriptParser[tool])
	if !ok {
		return nil, 0, fmt.Errorf("no history reader for %q", tool)
	}
	es, prev, err := hr.Page(path, before, pastPage)
	if err != nil {
		return nil, 0, err
	}
	out := make([]pastMsg, 0, len(es))
	for _, e := range es {
		out = append(out, pastMsg{Role: e.Role, Kind: e.Kind, At: e.At,
			Text: index.CapText(index.Redact(e.Text)), Summary: index.Redact(e.Summary)})
	}
	return out, prev, nil
}

// title is the title of the transcript at path (claude's own, else its first
// prompt), or "".
func (h *history) title(tool, path string) string {
	if t := h.aiTitle(tool, path); t != "" {
		return t
	}
	hp, ok := index.Parsers()[transcriptParser[tool]].(headParser)
	if !ok {
		return ""
	}
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	hi, _ := h.head(hp, path, fi)
	return hi.title
}

func beforeParam(r *http.Request) (int64, error) {
	v := r.URL.Query().Get("before")
	if v == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("before: a byte offset")
	}
	return n, nil
}

// pastConversation shows a saved conversation without starting anything.
func (s *Server) pastConversation(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectOr404(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	tool, id := q.Get("tool"), q.Get("id")
	before, err := beforeParam(r)
	if _, known := toolHomes[tool]; err == nil && (!known || id == "" || len(id) > 200) {
		err = errors.New("tool (claude or codex) and id are needed")
	}
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	dir, err := s.resolveAccount(tool, q.Get("account"), id, p.Path)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	out := pastPageJSON{Account: dir, Msgs: []pastMsg{}}
	for _, si := range s.sess.list(p.ID) {
		if si.Running && si.Tool == tool && si.ID == id {
			out.Running = si.Key
		}
	}
	if path := findConversation(tool, dir, id, p.Path); path != "" {
		out.Found = true
		out.Title = s.hist.title(tool, path)
		out.openIn = s.elsewhere(tool, dir, id)
		if fi, err := os.Stat(path); err == nil {
			out.Size = fi.Size()
			out.Fresh = out.Where == "" && s.now().Sub(fi.ModTime()) < freshFor
		}
		if out.Msgs, out.Prev, err = readPast(tool, path, before); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// sessionPast shows what a resumed conversation held before this session
// started; what came after is in the session's own log.
func (s *Server) sessionPast(w http.ResponseWriter, r *http.Request) {
	ss, ok := s.sessionOr404(w, r)
	if !ok {
		return
	}
	before, err := beforeParam(r)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	out := pastPageJSON{Account: ss.Account, Msgs: []pastMsg{}}
	if ss.pastEnd > 0 {
		out.Found = true
		if before == 0 || before > ss.pastEnd {
			before = ss.pastEnd
		}
		if out.Msgs, out.Prev, err = readPast(ss.Tool, ss.pastFile, before); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, out)
}
