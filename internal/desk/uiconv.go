package desk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"github.com/mrqwer/cairn/v4/internal/board"
	"github.com/mrqwer/cairn/v4/internal/desk/host"
	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/viewdoc"
)

// The conversations the page lists, one list per project: the desk's own
// sessions (key "s…"), the terminal-hosted ones ("t-<host id>") and the
// saved ones from the tools' transcripts ("<tool>-<conversation id>"). A
// saved conversation that runs (here or in a terminal) is listed once, as
// the running one.

type uiTone struct {
	Text string `json:"text"`
	Tone string `json:"tone"`
}

type uiTask struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
	At     int64  `json:"at"`
	Conv   string `json:"conv,omitempty"`
}

type uiBoard struct {
	Open     int      `json:"open"`
	Todo     int      `json:"todo"`
	All      int      `json:"all"`
	Doing    []uiTask `json:"doing"`
	Next     []uiTask `json:"next"`
	Done     []uiTask `json:"done"`
	Notes    string   `json:"notes"`
	NotesRev string   `json:"notesRev"`
	NotesCut bool     `json:"notesCut"`
}

type uiProject struct {
	ID      string   `json:"id"`
	Root    string   `json:"root"`
	Running bool     `json:"running"`
	Live    int      `json:"live"`
	Total   int      `json:"total"`
	State   uiTone   `json:"state"`
	Changes int      `json:"changes"`
	Windows []any    `json:"windows"`
	Convs   []string `json:"convs"`
	Rev     string   `json:"rev"`
	Board   *uiBoard `json:"board,omitempty"`
	Key     string   `json:"key"` // the desk's own id (its /api/projects/{id})
}

type uiConv struct {
	ID          string   `json:"id"`
	Label       string   `json:"label"`
	Title       string   `json:"title"`
	Tool        string   `json:"tool"`
	Project     string   `json:"project"`
	State       string   `json:"state"`
	Glyph       string   `json:"glyph"`
	Tone        string   `json:"tone"`
	At          int64    `json:"at"`
	Live        bool     `json:"live"`
	Open        bool     `json:"open"`
	Important   bool     `json:"important"`
	Archived    bool     `json:"archived"`
	Accounts    bool     `json:"accounts"`
	Account     string   `json:"account,omitempty"`
	Rev         string   `json:"rev"`
	ToolAt      string   `json:"toolAt"`
	Waiting     string   `json:"waiting,omitempty"`
	Need        string   `json:"need,omitempty"`
	Answers     []string `json:"answers,omitempty"`
	Ctx         string   `json:"ctx,omitempty"`
	CtxTone     string   `json:"ctxTone,omitempty"`
	Compactions int      `json:"compactions,omitempty"`
	Hosted      bool     `json:"hosted,omitempty"` // runs in a terminal (cairn-desk run)
}

type uiStateJSON struct {
	Now        []uiTone    `json:"now"`
	Projects   []uiProject `json:"projects"`
	Unassigned []string    `json:"unassigned"`
	Convs      []uiConv    `json:"convs"`
	Needs      []string    `json:"needs"`
	Working    []string    `json:"working"`
	Problems   []any       `json:"problems"`
	Empty      string      `json:"empty"`
	Tools      []string    `json:"tools"`
	ReadOnly   bool        `json:"readOnly"`
	Busy       string      `json:"busy"`
	Keys       []any       `json:"keys"`
	At         int64       `json:"at"`
	Caps       any         `json:"caps"`
}

// convRow is one listed conversation and what it is.
type convRow struct {
	c       uiConv
	project Project // zero: none
	sess    *session
	host    *HostInfo
	saved   *Recent
	path    string // its transcript ("": not known)
	native  string // the tool's conversation id ("": not yet)
}

var slugBad = regexp.MustCompile(`[^a-z0-9_-]+`)

// uiProjectIDs names each project for the page: its folder's name as an
// id (viewdoc.CheckID's rule), made unique with a piece of its desk id.
func uiProjectIDs(ps []Project) map[string]string {
	out := map[string]string{}
	used := map[string]bool{}
	for _, p := range ps {
		id := strings.Trim(slugBad.ReplaceAllString(strings.ToLower(p.Name), "-"), "-_")
		if len(id) > 40 {
			id = id[:40]
		}
		if id == "" || id[0] == '_' || id[0] == '-' {
			id = "p" + id
		}
		if used[id] {
			id += "-" + p.ID[1:5]
		}
		used[id] = true
		out[p.ID] = id
	}
	return out
}

// projectByUI is the project the page names id.
func (s *Server) projectByUI(id string) (Project, bool) {
	ps := s.store.projects()
	ids := uiProjectIDs(ps)
	for _, p := range ps {
		if ids[p.ID] == id {
			return p, true
		}
	}
	return Project{}, false
}

// rows lists every conversation, project by project, then the hosted
// ones in no project's folder.
func (s *Server) rows(ctx context.Context) ([]Project, map[string]string, []convRow) {
	ps := s.store.projects()
	ids := uiProjectIDs(ps)
	bases := s.histBases()
	hosted, _ := s.host().List()
	usedHost := make([]bool, len(hosted))
	var out []convRow
	for _, p := range ps {
		hist := s.hist.list(p.Path, bases)
		pathOf := func(tool, id string) string {
			for _, h := range hist {
				if h.Tool == tool && h.ID == id {
					return h.Path
				}
			}
			return ""
		}
		running := map[string]bool{}
		for _, ss := range s.sess.all(p.ID) {
			si := ss.info()
			r := convRow{project: p, sess: ss, native: si.ID, path: pathOf(si.Tool, si.ID)}
			r.c = uiConv{ID: si.Key, Tool: si.Tool, Label: si.Title, Title: si.Title, At: si.Started.UnixMilli(), Live: si.Running, Account: ss.Account}
			if r.c.Label == "" {
				r.c.Label = "new " + si.Tool + " conversation"
			}
			switch {
			case !si.Running:
				r.c.State = "stopped"
			case si.Pending > 0:
				r.c.State = "waiting"
				r.c.Waiting, r.c.Need = "permission", "approve a tool call"
				r.c.Answers = []string{"agents.approve", "agents.deny"}
			case ss.busy():
				r.c.State = "working"
			default:
				r.c.State = "idle"
			}
			if si.ID != "" { // ended too: its row stands for the saved one
				running[si.Tool+"\x00"+si.ID] = true
			}
			out = append(out, r)
		}
		for i := range hosted {
			if !usedHost[i] && samePath(hosted[i].Dir, p.Path) {
				usedHost[i] = true
				r := s.hostedRow(ctx, &hosted[i], p)
				r.path = pathOf(r.c.Tool, r.native)
				if r.native != "" {
					running[r.c.Tool+"\x00"+r.native] = true
				}
				out = append(out, r)
			}
		}
		saved := slices.Clone(p.Recent)
		for _, h := range hist {
			if i := slices.IndexFunc(saved, func(r Recent) bool { return r.Tool == h.Tool && r.ID == h.ID }); i >= 0 {
				saved[i].Path = h.Path
				if saved[i].Title == "" {
					saved[i].Title = h.Title
				}
				saved[i].At = later(saved[i].At, h.At)
				continue
			}
			saved = append(saved, h)
		}
		for i := range saved {
			rc := saved[i]
			if running[rc.Tool+"\x00"+rc.ID] || !validNative(rc.ID) {
				continue
			}
			r := convRow{project: p, saved: &rc, native: rc.ID, path: rc.Path}
			r.c = uiConv{ID: rc.Tool + "-" + rc.ID, Tool: rc.Tool, Label: rc.Title, Title: rc.Title, State: "stopped", At: rc.At.UnixMilli(), Account: rc.Account}
			if r.c.Label == "" {
				r.c.Label = rc.Tool + " " + rc.ID[:min(8, len(rc.ID))]
			}
			out = append(out, r)
		}
	}
	for i := range hosted {
		if !usedHost[i] {
			r := s.hostedRow(ctx, &hosted[i], Project{})
			for _, h := range s.hist.list(hosted[i].Dir, bases) {
				if h.Tool == r.c.Tool && h.ID == r.native {
					r.path = h.Path
				}
			}
			out = append(out, r)
		}
	}
	s.fillCtx(out)
	for i := range out {
		c := &out[i].c
		c.Project = ids[out[i].project.ID]
		c.Label, c.Title, c.Account = ui.SafeLine(c.Label), ui.SafeLine(c.Title), ui.SafeLine(c.Account)
		if c.Account == "main" {
			c.Account = ""
		}
		c.Accounts = len(s.accountsOf(c.Tool)) > 1
		g, t := viewdoc.ConvGlyph(c.State)
		c.Glyph, c.Tone = g, string(t)
	}
	return ps, ids, out
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

var nativeRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,56}$`)

func validNative(id string) bool { return nativeRE.MatchString(id) }

// hostedRow is a terminal-hosted session's row (its state from the host).
func (s *Server) hostedRow(ctx context.Context, h *HostInfo, p Project) convRow {
	r := convRow{project: p, host: h}
	r.c = uiConv{ID: hostConvID(h.ID), Tool: h.Tool, Label: h.Tool + " in a terminal", State: "idle", Live: true, Hosted: true, At: h.Started.UnixMilli(), Account: h.Account}
	cctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	cl, err := s.host().Dial(*h)
	if err != nil {
		r.c.State = "stopped"
		return r
	}
	st, err := cl.Status(cctx)
	if err != nil {
		r.c.State = "stopped"
		return r
	}
	if validNative(st.Conversation) {
		r.native = st.Conversation
	}
	if st.Held != "" && st.QueueLen > 0 {
		r.c.Need = fmt.Sprintf("%d queued, held: %s", st.QueueLen, ui.SafeLine(st.Held))
	}
	switch st.State {
	case "working":
		r.c.State = "working"
	case "waits":
		r.c.State = "waiting"
		r.c.Waiting, r.c.Need = "input", "waits on you"
		if as, err := cl.Approvals(cctx); err == nil && len(as) > 0 {
			r.c.Waiting, r.c.Need = "permission", "approve "+ui.SafeLine(as[0].Tool)
			r.c.Answers = []string{"agents.approve", "agents.deny"}
		}
	}
	return r
}

// hostConvID is a hosted session's conversation id on the page.
func hostConvID(id string) string {
	if validNative(id) && len(id) <= 60 {
		return "t-" + id
	}
	h := sha256.Sum256([]byte(id))
	return "t-" + hex.EncodeToString(h[:8])
}

// fillCtx sets the context use of each row whose transcript is known.
func (s *Server) fillCtx(rs []convRow) {
	ads := s.adapters()
	var fs []index.CtxFile
	for i, r := range rs {
		if a, ok := ads[r.c.Tool]; ok && r.path != "" {
			fs = append(fs, index.CtxFile{Key: strconv.Itoa(i), Path: r.path, Parser: a.History.Parser})
		}
	}
	if len(fs) == 0 {
		return
	}
	cc := index.CtxCache{File: filepath.Join(s.o.State, "ctx.json"), Budget: 64 << 20}
	for k, x := range cc.Read(fs) {
		i, _ := strconv.Atoi(k)
		w := ads[rs[i].c.Tool].ContextWindow(x.Model, x.Tokens)
		if w == 0 {
			w = x.Window
		}
		c := viewdoc.ConvCtx{Pct: index.Pct(x.Tokens, w), Tokens: x.Tokens, Window: w, Compactions: x.Compactions}
		rs[i].c.Ctx, rs[i].c.Compactions = c.CtxCell(), c.Compactions
		if c.Known() {
			rs[i].c.CtxTone = string(c.Tone())
		}
	}
}

// uiStateDoc answers GET /ui/state.
func (s *Server) uiStateDoc(w http.ResponseWriter, r *http.Request) {
	ps, ids, rows := s.rows(r.Context())
	st := uiStateJSON{Now: []uiTone{}, Projects: []uiProject{}, Unassigned: []string{}, Convs: []uiConv{}, Needs: []string{}, Working: []string{},
		Problems: []any{}, Tools: slices.Clone(deskTools), Keys: []any{}, At: s.now().UnixMilli(), Caps: deskCaps()}
	if len(ps) == 0 {
		st.Empty = "Add a project: a folder you work in (Add project, top right of Home)."
	}
	byProject := map[string][]string{}
	for _, rw := range rows {
		st.Convs = append(st.Convs, rw.c)
		if rw.project.ID == "" {
			st.Unassigned = append(st.Unassigned, rw.c.ID)
		} else {
			byProject[rw.project.ID] = append(byProject[rw.project.ID], rw.c.ID)
		}
		switch rw.c.State {
		case "waiting":
			st.Needs = append(st.Needs, rw.c.ID)
		case "working":
			st.Working = append(st.Working, rw.c.ID)
		}
	}
	if n := len(st.Needs); n > 0 {
		st.Now = append(st.Now, uiTone{fmt.Sprintf("%d waiting", n), "warn"})
	}
	if n := len(st.Working); n > 0 {
		st.Now = append(st.Now, uiTone{fmt.Sprintf("%d working", n), "info"})
	}
	for _, p := range ps {
		up := uiProject{ID: ids[p.ID], Key: p.ID, Root: ui.SafeLine(p.Path), Windows: []any{}, Convs: byProject[p.ID], State: uiTone{"idle", "idle"}}
		if up.Convs == nil {
			up.Convs = []string{}
		}
		for _, rw := range rows {
			if rw.project.ID == p.ID && rw.c.Live && rw.c.State != "stopped" {
				up.Live++
			}
		}
		up.Total, up.Running = len(up.Convs), up.Live > 0
		if up.Running {
			up.State = uiTone{"running", "ok"}
		}
		up.Board = s.boardOf(p.ID)
		st.Projects = append(st.Projects, up)
	}
	writeJSON(w, http.StatusOK, st)
}

// boardOf is the project's board as the page reads it (viewdoc.BoardOf,
// cairn web's reading; nil: none).
func (s *Server) boardOf(key string) *uiBoard {
	bs, ok := s.board.(boardStore)
	if !ok {
		return nil
	}
	b, err := viewdoc.BoardOf(bs.s, key)
	if err != nil {
		return nil
	}
	tasks := func(ts []board.Task) []uiTask {
		out := make([]uiTask, 0, len(ts))
		for _, t := range ts {
			at := t.Updated
			if t.DoneAt != nil {
				at = *t.DoneAt
			}
			out = append(out, uiTask{ID: t.ID, Title: t.Title, Status: t.Status, At: at.UnixMilli(), Conv: t.Conv})
		}
		return out
	}
	return &uiBoard{Open: b.Open, Todo: b.Todo, All: b.All, Doing: tasks(b.Doing), Next: tasks(b.Next), Done: tasks(b.Done),
		Notes: b.NotesRaw, NotesRev: b.NotesRev, NotesCut: b.NotesCut}
}

// convIDOK is the page's conversation id rule (cairn web's).
func convIDOK(id string) bool {
	return id != "" && !strings.ContainsAny(id, "/\\") && !strings.HasPrefix(id, "-") && len(id) <= 64
}

// rowOf is the listed conversation id.
func (s *Server) rowOf(ctx context.Context, id string) (convRow, error) {
	if !convIDOK(id) {
		return convRow{}, errors.New("parameter conv: want a conversation id")
	}
	if ss, ok := s.sess.get(id); ok {
		// A desk session is found without listing everything.
		si := ss.info()
		p, _ := s.store.project(si.Project)
		r := convRow{project: p, sess: ss, native: si.ID}
		r.c = uiConv{ID: si.Key, Tool: si.Tool, Label: si.Title, Live: si.Running, Project: uiProjectIDs(s.store.projects())[p.ID]}
		r.c.State = map[bool]string{true: "idle", false: "stopped"}[si.Running]
		if r.c.Label == "" {
			r.c.Label = "new " + si.Tool + " conversation"
		}
		return r, nil
	}
	_, _, rows := s.rows(ctx)
	for _, r := range rows {
		if r.c.ID == id {
			return r, nil
		}
	}
	// A saved conversation now running: its row is the running one.
	if tool, native, ok := strings.Cut(id, "-"); ok {
		for _, r := range rows {
			if r.c.Tool == tool && r.native == native {
				return r, nil
			}
		}
	}
	return convRow{}, fmt.Errorf("no conversation %s (ended, or cairn-desk restarted)", ui.SafeLine(id))
}

// uiChatJSON is one page of a conversation, oldest first; Approvals are
// its open permission requests, Queue the messages waiting for its turn.
type uiChatJSON struct {
	viewdoc.ChatJSON
	Approvals []uiApproval `json:"approvals"`
	Queue     []uiQueued   `json:"queue"`
	// Held says why the queue waits although the tool is idle.
	Held string `json:"held,omitempty"`
	// Draft is a prefilled first message (Start review, Start work).
	Draft string `json:"draft,omitempty"`
}

type uiApproval struct {
	ID      string          `json:"id"`
	Tool    string          `json:"tool"`
	Input   json.RawMessage `json:"input"`
	Command string          `json:"command,omitempty"`
}

type uiQueued struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	From string `json:"from"`
	At   int64  `json:"at"`
}

// uiChat answers GET /ui/chat?conv=&before=&n=.
func (s *Server) uiChat(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	n := viewdoc.DefaultChatMsgs
	if v := q.Get("n"); v != "" {
		x, err := strconv.Atoi(v)
		if err != nil || x < 1 || x > viewdoc.MaxChatMsgs {
			uiError(w, http.StatusBadRequest, fmt.Errorf("parameter n: want 1..%d", viewdoc.MaxChatMsgs))
			return
		}
		n = x
	}
	var before int64
	if v := q.Get("before"); v != "" {
		x, err := strconv.ParseInt(v, 10, 64)
		if err != nil || x < 0 {
			uiError(w, http.StatusBadRequest, errors.New("parameter before: want an offset from a previous page"))
			return
		}
		before = x
	}
	row, err := s.rowOf(r.Context(), q.Get("conv"))
	if err != nil {
		uiError(w, http.StatusNotFound, err)
		return
	}
	out := uiChatJSON{ChatJSON: viewdoc.ChatJSON{ID: row.c.ID, Name: ui.SafeLine(row.c.Label), Tool: row.c.Tool, Project: row.c.Project,
		State: row.c.State, Msgs: []viewdoc.ChatMsg{}, Full: true}, Approvals: []uiApproval{}, Queue: []uiQueued{}}
	switch {
	case row.sess != nil:
		out.Msgs, out.Prev = row.sess.chat(before, n)
		out.Approvals = row.sess.approvals()
		out.Draft = ui.SafeText(row.sess.info().Draft)
	default:
		if row.path == "" {
			break // no transcript yet: an empty page
		}
		hr, ok := index.HistoryFor(s.adapters()[row.c.Tool].History.Parser)
		if !ok {
			out.Full = false
			break
		}
		msgs, prev, err := viewdoc.ChatPage(hr, row.path, s.adapters()[row.c.Tool].History.SecretFields, before, n)
		if err != nil {
			uiError(w, http.StatusNotFound, err)
			return
		}
		out.Msgs, out.Prev = msgs, prev
	}
	if row.host != nil {
		if cl, err := s.host().Dial(*row.host); err == nil {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if as, err := cl.Approvals(ctx); err == nil {
				for _, a := range as {
					out.Approvals = append(out.Approvals, approvalOf(a.ID, a.Tool, a.Input))
				}
			}
			if st, err := cl.Status(ctx); err == nil {
				out.Held = ui.SafeLine(st.Held)
			}
			if qs, err := cl.Queue(ctx); err == nil {
				for _, it := range qs {
					out.Queue = append(out.Queue, uiQueued{ID: ui.SafeLine(it.ID), Text: ui.SafeText(it.Text), From: ui.SafeLine(it.From), At: it.At.UnixMilli()})
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// approvalOf is an approval as the page shows it: the input as the tool
// sent it (the page spells out hidden characters), its command apart.
func approvalOf(id, tool string, input json.RawMessage) uiApproval {
	if !json.Valid(input) {
		b, _ := json.Marshal(string(input))
		input = b
	}
	a := uiApproval{ID: id, Tool: tool, Input: input}
	var x struct {
		Command json.RawMessage `json:"command"`
	}
	if json.Unmarshal(input, &x) == nil && len(x.Command) > 0 {
		var c string
		var cs []string
		if json.Unmarshal(x.Command, &c) == nil {
			a.Command = c
		} else if json.Unmarshal(x.Command, &cs) == nil {
			a.Command = strings.Join(cs, " ")
		}
	}
	return a
}

// uiTail answers GET /ui/tail?conv=: the last lines, as the preview reads them.
func (s *Server) uiTail(w http.ResponseWriter, r *http.Request) {
	row, err := s.rowOf(r.Context(), r.URL.Query().Get("conv"))
	if err != nil {
		uiError(w, http.StatusNotFound, err)
		return
	}
	type line struct {
		Role string    `json:"role"`
		Text string    `json:"text"`
		At   time.Time `json:"at"`
	}
	var msgs []viewdoc.ChatMsg
	if row.sess != nil {
		msgs, _ = row.sess.chat(0, 12)
	} else if hr, ok := index.HistoryFor(s.adapters()[row.c.Tool].History.Parser); ok && row.path != "" {
		msgs, _, _ = viewdoc.ChatPage(hr, row.path, s.adapters()[row.c.Tool].History.SecretFields, 0, 12)
	}
	out := []line{}
	for _, m := range msgs {
		if m.Kind == "text" && m.Text != "" {
			out = append(out, line{m.Role, ui.SafeLine(m.Text), m.At})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": row.c.ID, "lines": out})
}

// uiSend answers POST /ui/send (conv, text): a desk session gets it at
// once; a hosted one queues it (typed when its turn ends and the terminal
// is quiet); a saved one is not running (the page offers Resume).
func (s *Server) uiSend(w http.ResponseWriter, r *http.Request) {
	f := formOf(r)
	text := strings.ReplaceAll(one(f, "text"), "\r\n", "\n")
	if strings.TrimSpace(text) == "" || len(text) > maxPrompt {
		uiError(w, http.StatusBadRequest, fmt.Errorf("parameter text: want 1..%d bytes", maxPrompt))
		return
	}
	row, err := s.rowOf(r.Context(), one(f, "conv"))
	if err != nil {
		uiError(w, http.StatusNotFound, err)
		return
	}
	cmd := "send to " + row.c.Label
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	switch {
	case row.sess != nil:
		err = s.sess.send(ctx, row.sess, text)
		if err != nil && strings.Contains(err.Error(), "ended") {
			err = errors.New("no live pane: this conversation is not running (resume it)")
		}
		writeJSON(w, http.StatusOK, s.ui.done(s.now(), cmd, err))
	case row.host != nil:
		cl, derr := s.host().Dial(*row.host)
		if derr != nil {
			writeJSON(w, http.StatusOK, s.ui.done(s.now(), cmd, fmt.Errorf("not running: %w", derr)))
			return
		}
		_, pos, serr := cl.Send(ctx, text, "ui")
		note := fmt.Sprintf("queued at %d: typed when the turn ends and the terminal is quiet", pos)
		if st, err := cl.Status(ctx); err == nil && st.Held != "" {
			note = fmt.Sprintf("queued at %d, held: %s (send or clear it there, or Type anyway)", pos, st.Held)
		}
		s.ui.changed()
		writeJSON(w, http.StatusOK, s.ui.done(s.now(), cmd, serr, note))
	default:
		writeJSON(w, http.StatusOK, s.ui.done(s.now(), cmd, errors.New("no live pane: this conversation is not running (resume it)")))
	}
}

// uiPromptDoc is what the page asks about before it answers a permission
// request (home.js confirmAnswer): Prompt is the approval id it answers.
type uiPromptDoc struct {
	Conv    string `json:"conv"`
	Verb    string `json:"verb"`
	Label   string `json:"label"`
	Tool    string `json:"tool"`
	Project string `json:"project"`
	Command string `json:"command"`
	Runs    string `json:"runs"`
	Prompt  string `json:"prompt"`
}

// approvalsOf are the row's open approvals.
func (s *Server) approvalsOf(ctx context.Context, row convRow) []uiApproval {
	if row.sess != nil {
		return row.sess.approvals()
	}
	if row.host != nil {
		if cl, err := s.host().Dial(*row.host); err == nil {
			if as, err := cl.Approvals(ctx); err == nil {
				out := []uiApproval{}
				for _, a := range as {
					out = append(out, approvalOf(a.ID, a.Tool, a.Input))
				}
				return out
			}
		}
	}
	return nil
}

// uiPrompt answers POST /ui/prompt (conv, verb): the oldest open approval.
func (s *Server) uiPrompt(w http.ResponseWriter, r *http.Request) {
	f := formOf(r)
	verb := one(f, "verb")
	if verb != "approve" && verb != "deny" {
		uiError(w, http.StatusBadRequest, errors.New("parameter verb: approve or deny"))
		return
	}
	row, err := s.rowOf(r.Context(), one(f, "conv"))
	if err != nil {
		uiError(w, http.StatusNotFound, err)
		return
	}
	as := s.approvalsOf(r.Context(), row)
	if len(as) == 0 {
		uiError(w, http.StatusConflict, errors.New("no permission request is open"))
		return
	}
	a := as[0]
	what := a.Command
	if what == "" {
		what = a.Tool + " " + string(a.Input)
	}
	writeJSON(w, http.StatusOK, uiPromptDoc{Conv: row.c.ID, Verb: verb, Label: row.c.Label, Tool: row.c.Tool, Project: row.c.Project,
		Command: shownText(shorten(what, 300)), Runs: verb + " " + shownText(a.Tool) + " (once)", Prompt: a.ID})
}

// uiAnswer answers POST /ui/answer (conv, verb, prompt=approval id): the
// first answer wins, the terminal's or the page's.
func (s *Server) uiAnswer(w http.ResponseWriter, r *http.Request) {
	f := formOf(r)
	verb, id := one(f, "verb"), one(f, "prompt")
	if (verb != "approve" && verb != "deny") || id == "" || len(id) > 200 {
		uiError(w, http.StatusBadRequest, errors.New("parameters verb (approve|deny) and prompt (the approval id)"))
		return
	}
	row, err := s.rowOf(r.Context(), one(f, "conv"))
	if err != nil {
		uiError(w, http.StatusNotFound, err)
		return
	}
	allow := verb == "approve"
	switch {
	case row.sess != nil:
		err = s.sess.approve(row.sess, id, allow)
	case row.host != nil:
		var cl hostClient
		if cl, err = s.host().Dial(*row.host); err == nil {
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			defer cancel()
			if err = cl.Answer(ctx, id, allow); errors.Is(err, host.ErrAnswered) {
				err = errors.New("already answered (in the terminal or by an earlier answer)")
			}
		}
	default:
		err = errors.New("this conversation is not running")
	}
	s.ui.changed()
	writeJSON(w, http.StatusOK, s.ui.done(s.now(), verb+" in "+row.c.Label, err))
}

// shownText spells out the control, bidi and invisible characters a
// command could hide behind (the page's shown()).
func shownText(t string) string {
	var b strings.Builder
	for _, r := range t {
		if hiddenRune(r) {
			fmt.Fprintf(&b, "\\u%04x", r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func hiddenRune(r rune) bool {
	return r < 0x20 && r != '\n' && r != '\t' || r >= 0x7f && r <= 0x9f || r >= 0x200b && r <= 0x200f ||
		r == 0x2028 || r == 0x2029 || r >= 0x202a && r <= 0x202e || r >= 0x2060 && r <= 0x2069 || r == 0xfeff
}

// hostOf is the hosted session the form's conv names, dialed.
func (s *Server) hostOf(r *http.Request, f map[string][]string) (hostClient, error) {
	row, err := s.rowOf(r.Context(), one(f, "conv"))
	if err != nil {
		return nil, err
	}
	if row.host == nil {
		return nil, errors.New("only a conversation running in a terminal has a queue")
	}
	return s.host().Dial(*row.host)
}

// uiQueueDrop answers POST /ui/queue/drop (conv, item).
func (s *Server) uiQueueDrop(w http.ResponseWriter, r *http.Request) {
	f := formOf(r)
	cl, err := s.hostOf(r, f)
	if err == nil {
		err = cl.Drop(r.Context(), one(f, "item"))
	}
	s.ui.changed()
	writeJSON(w, http.StatusOK, s.ui.done(s.now(), "drop a queued message", err))
}

// uiQueueMove answers POST /ui/queue/move (conv, item, pos).
func (s *Server) uiQueueMove(w http.ResponseWriter, r *http.Request) {
	f := formOf(r)
	pos, perr := strconv.Atoi(one(f, "pos"))
	cl, err := s.hostOf(r, f)
	switch {
	case err != nil:
	case perr != nil || pos < 0 || pos > 1000:
		err = errors.New("parameter pos: want a place in the queue (0: next)")
	default:
		err = cl.Move(r.Context(), one(f, "item"), pos)
	}
	s.ui.changed()
	writeJSON(w, http.StatusOK, s.ui.done(s.now(), "move a queued message", err))
}

// uiQueueRelease answers POST /ui/queue/release (conv): "type anyway",
// the next queued message although the terminal holds a draft.
func (s *Server) uiQueueRelease(w http.ResponseWriter, r *http.Request) {
	f := formOf(r)
	cl, err := s.hostOf(r, f)
	if err == nil {
		err = cl.Release(r.Context())
	}
	s.ui.changed()
	writeJSON(w, http.StatusOK, s.ui.done(s.now(), "type the next queued message anyway", err))
}

// uiChanges answers GET /ui/changes?project=: the project folder's git
// changes, read as cairn web reads them (viewdoc.ChangesIn).
func (s *Server) uiChanges(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("project")
	p, ok := s.projectByUI(id)
	if !ok {
		uiError(w, http.StatusNotFound, errors.New("no such project"))
		return
	}
	c, err := viewdoc.ChangesIn(r.Context(), rootFS, id, []string{filepath.Clean(p.Path)})
	if err != nil {
		uiError(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}
