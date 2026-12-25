package desk

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// convRow is one conversation of a project as the page lists it.
type convRow struct {
	ID      string    `json:"id"`
	Tool    string    `json:"tool"`
	Account string    `json:"account,omitempty"`
	Title   string    `json:"title"`
	At      time.Time `json:"at"`
	// Key is the desk session to open; "" opens the saved messages.
	Key string `json:"key,omitempty"`
	openIn
	// Ctx is how full the context window is, in percent; absent when unknown.
	Ctx *int `json:"ctx,omitempty"`
}

// openIn says where a conversation runs and what it does there.
type openIn struct {
	Where string `json:"where,omitempty"` // desk|terminal|background; "": nowhere we know of
	State string `json:"state,omitempty"` // working|waiting|idle|ended; "": unknown
	// Reply: the desk can type into that terminal (cairn-desk run).
	Reply bool `json:"reply,omitempty"`

	pid     int
	started string
}

// conversations merges the tools' own transcripts (saved, newest first), the
// ones started from the desk and the sessions of this run into one list,
// newest first.
func (s *Server) conversations(p Project, saved []Recent) []convRow {
	recs := slices.Clone(saved)
	accounts := map[string][]accountInfo{}
	elsewhere := map[string]openIn{}
	for tool := range toolHomes {
		accounts[tool] = s.enabledAccounts(tool)
		for _, a := range accounts[tool] {
			for id, o := range openElsewhere(tool, a.Dir) {
				elsewhere[tool+"/"+id] = o
			}
		}
	}
	for _, r := range p.Recent {
		if slices.ContainsFunc(recs, func(x Recent) bool { return x.Tool == r.Tool && x.ID == r.ID }) {
			continue
		}
		for _, a := range accounts[r.Tool] {
			if r.Account != "" && !samePath(a.Dir, r.Account) {
				continue
			}
			if f := findConversation(r.Tool, a.Dir, r.ID, p.Path); f != "" {
				if fi, err := os.Stat(f); err == nil {
					r.Account, r.path, r.At = a.Dir, f, fi.ModTime().UTC()
					recs = append(recs, r)
				}
				break
			}
		}
	}
	slices.SortStableFunc(recs, func(a, b Recent) int { return b.At.Compare(a.At) })
	ctx := s.hist.contexts(recs)
	rows := make([]convRow, 0, len(recs))
	at := map[string]int{}
	for _, r := range recs {
		k := r.Tool + "/" + r.ID
		row := convRow{ID: r.ID, Tool: r.Tool, Account: r.Account, Title: r.Title, At: r.At, openIn: elsewhere[k]}
		if t := s.hist.aiTitle(r.Tool, r.path); t != "" {
			row.Title = t
		}
		if pct, ok := ctx[k]; ok {
			row.Ctx = &pct
		}
		at[k] = len(rows)
		rows = append(rows, row)
	}
	for _, si := range s.sess.list(p.ID) {
		i, known := at[si.Tool+"/"+si.ID]
		if known && !si.Running {
			continue
		}
		if !known {
			i = len(rows)
			rows = append(rows, convRow{ID: si.ID, Tool: si.Tool, Account: si.Account, Title: si.Title, At: si.Started})
		}
		rows[i].Key, rows[i].openIn = si.Key, openIn{Where: "desk", State: si.state()}
	}
	slices.SortStableFunc(rows, func(a, b convRow) int { return b.At.Compare(a.At) })
	return rows
}

func (si sessionInfo) state() string {
	switch {
	case !si.Running:
		return "ended"
	case si.Pending > 0:
		return "waiting"
	case si.Working:
		return "working"
	}
	return "idle"
}

// openElsewhere is what claude itself says of its running processes, by
// conversation id: one <pid>.json each in <config folder>/sessions. The format
// is claude's own and undocumented, so anything unexpected is skipped, and so
// are the ones this desk started. codex
// keeps nothing like it.
func openElsewhere(tool, account string) map[string]openIn {
	out := map[string]openIn{}
	if tool != "claude" {
		return out
	}
	for _, f := range globIn(account, "sessions/*.json") {
		fi, err := os.Stat(f)
		if err != nil || fi.Size() > 64<<10 {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var x struct {
			PID       int    `json:"pid"`
			SessionID string `json:"sessionId"`
			Kind      string `json:"kind"`
			Status    string `json:"status"`
			ProcStart string `json:"procStart"`
		}
		if json.Unmarshal(b, &x) != nil || x.SessionID == "" || x.PID <= 0 || !processLive(x.PID, x.ProcStart) || startedHere(x.PID) {
			continue
		}
		o := openIn{Where: "terminal", State: map[string]string{"busy": "working", "waiting": "waiting", "idle": "idle"}[x.Status],
			pid: x.PID, started: x.ProcStart}
		if x.Kind == "bg" {
			o.Where = "background"
		}
		out[x.SessionID] = o
	}
	return out
}

// aiTitleScan is how much of a transcript's end, then of its start, is
// searched for the title claude gave it (it repeats it as it goes).
const aiTitleScan = 512 << 10

type aiTitle struct {
	size  int64
	mtime time.Time
	title string
}

// aiTitle is the title claude itself gave the conversation at path, or "".
func (h *history) aiTitle(tool, path string) string {
	if tool != "claude" || path == "" {
		return ""
	}
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	h.mu.Lock()
	c, ok := h.ai[path]
	h.mu.Unlock()
	if ok && c.size == fi.Size() && c.mtime.Equal(fi.ModTime()) {
		return c.title
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	t := scanAITitle(f, max(0, fi.Size()-aiTitleScan))
	if t == "" && fi.Size() > aiTitleScan {
		t = scanAITitle(f, 0)
	}
	h.mu.Lock()
	if h.ai == nil {
		h.ai = map[string]aiTitle{}
	}
	h.ai[path] = aiTitle{size: fi.Size(), mtime: fi.ModTime(), title: t}
	h.mu.Unlock()
	return t
}

func scanAITitle(f io.ReaderAt, off int64) string {
	b, err := io.ReadAll(io.NewSectionReader(f, off, aiTitleScan))
	if err != nil {
		return ""
	}
	lines := bytes.Split(b, []byte("\n"))
	for _, l := range slices.Backward(lines) {
		if !bytes.Contains(l, []byte(`"ai-title"`)) {
			continue
		}
		var x struct {
			Type    string `json:"type"`
			AITitle string `json:"aiTitle"`
		}
		if json.Unmarshal(l, &x) == nil && x.Type == "ai-title" {
			if t := index.Title(x.AITitle, nil); strings.TrimSpace(t) != "" {
				return t
			}
		}
	}
	return ""
}

// ctxBudget bounds what one listing reads of transcripts for their context
// use; the rest comes with the next refreshes.
const ctxBudget = 64 << 20

// contexts is how full each conversation's context window is, in percent, by
// tool/id; one that is unknown (yet) is absent.
func (h *history) contexts(rs []Recent) map[string]int {
	h.ctxMu.Lock()
	defer h.ctxMu.Unlock()
	root := fsx.Root{Dir: "/"}
	if h.adapters == nil {
		h.adapters = map[string]adapter.Adapter{}
		as, _, _ := adapter.Load(root, xdg.Dirs{Config: h.state})
		for _, a := range as {
			h.adapters[a.Name] = a
		}
	}
	files := make([]index.CtxFile, 0, len(rs))
	for _, r := range rs {
		files = append(files, index.CtxFile{Key: r.Tool + "/" + r.ID, Path: r.path, Parser: transcriptParser[r.Tool], MTime: r.At})
	}
	cache := index.CtxCache{File: filepath.Join(h.state, "ctx.json"), Root: root, Budget: ctxBudget}
	out := map[string]int{}
	for k, x := range cache.Read(files) {
		tool, _, _ := strings.Cut(k, "/")
		w := h.adapters[tool].ContextWindow(x.Model, x.Tokens)
		if w == 0 {
			w = x.Window
		}
		if pct := index.Pct(x.Tokens, w); pct >= 0 {
			out[k] = pct
		}
	}
	return out
}
