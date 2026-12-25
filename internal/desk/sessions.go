package desk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"github.com/mrqwer/cairn/v4/internal/hub/hubcli"
	"github.com/mrqwer/cairn/v4/internal/runner"
	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/viewdoc"
)

// entry is one line of a session's chat log: a runner event, or one of the
// desk's own kinds: "user" (a prompt sent) and "approval-done" (Text is
// allowed|denied|expired).
type entry struct {
	Seq        int             `json:"seq"`
	Kind       string          `json:"kind"`
	Text       string          `json:"text,omitempty"`
	Tool       string          `json:"tool,omitempty"`
	Input      json.RawMessage `json:"input,omitempty"`
	ApprovalID string          `json:"approval_id,omitempty"`
	SessionID  string          `json:"session_id,omitempty"`
}

// maxLog and maxLogBytes bound a session's kept log: past either, the
// oldest entries are dropped and the log starts with a "dropped" marker (a
// page opened later starts there). maxEntry bounds one entry's text and
// input. Vars for tests.
var (
	maxLog      = 5000
	maxLogBytes = 32 << 20
)

const maxEntry = 1 << 20

func (e entry) size() int { return len(e.Text) + len(e.Input) + len(e.Tool) + 64 }

// clip keeps one entry within maxEntry: text cut with a note, an input
// replaced by a JSON string of its start and a note.
func clip(e entry) entry {
	if len(e.Text) > maxEntry {
		e.Text = strings.ToValidUTF8(e.Text[:maxEntry], "") + "… (truncated)"
	}
	if len(e.Input) > maxEntry {
		b, _ := json.Marshal(strings.ToValidUTF8(string(e.Input[:maxEntry]), "") +
			fmt.Sprintf("… (input of %d bytes, truncated)", len(e.Input)))
		e.Input = b
	}
	return e
}

// session is one running (or ended) conversation.
type session struct {
	Key     string `json:"key"`
	Project string `json:"project"`
	Tool    string `json:"tool"`
	// Account is the cairn account it runs on ("": main).
	Account string `json:"account,omitempty"`

	rs      runner.Session
	feed    *uiState // told of every change (the page's /events)
	mcpFile string
	secret  string // this session's approve-channel bearer (in its MCP config only)
	started time.Time
	pumped  chan struct{} // closed when pump has finished (log final, mcpFile gone)

	// gate is held by approve while it forwards an answer and logs it, so
	// what the tool does in response is never logged before the answer.
	gate sync.Mutex

	mu      sync.Mutex
	log     []entry
	seq     int
	bytes   int           // sum of size() over log
	dropped int           // entries dropped so far
	wake    chan struct{} // closed and replaced on every append
	ended   bool
	id      string
	title   string
	pending map[string]entry // open approvals by id
	working bool             // a prompt was sent and its turn has not ended
	draft   string           // a prefilled first prompt (Start review); cleared by the first send
}

// sessionInfo is what the conversation list shows.
type sessionInfo struct {
	Key     string    `json:"key"`
	Project string    `json:"project"`
	Tool    string    `json:"tool"`
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Running bool      `json:"running"`
	Pending int       `json:"pending"`
	Started time.Time `json:"started"`
	Draft   string    `json:"draft,omitempty"`
}

func (s *session) info() sessionInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return sessionInfo{Key: s.Key, Project: s.Project, Tool: s.Tool, ID: s.id, Title: s.title,
		Running: !s.ended, Pending: len(s.pending), Started: s.started, Draft: s.draft}
}

func (s *session) appendLocked(e entry) {
	s.seq++
	e = clip(e)
	e.Seq = s.seq
	s.log = append(s.log, e)
	s.bytes += e.size()
	if len(s.log) > maxLog || s.bytes > maxLogBytes {
		s.trimLocked()
	}
	close(s.wake)
	s.wake = make(chan struct{})
	switch e.Kind {
	case "user":
		s.working = true
	case "turn-end", "exit":
		s.working = false
	}
	s.feed.changed()
}

// trimLocked drops the oldest entries (and any old marker) until the log
// with a fresh marker fits, keeping at least the newest entry.
func (s *session) trimLocked() {
	if len(s.log) > 0 && s.log[0].Kind == "dropped" {
		s.bytes -= s.log[0].size()
		s.log = s.log[1:]
	}
	const markerSize = 128
	i := 0
	for i < len(s.log)-1 && (len(s.log)-i+1 > maxLog || s.bytes+markerSize > maxLogBytes) {
		s.bytes -= s.log[i].size()
		i++
	}
	s.dropped += i
	if s.dropped == 0 {
		return
	}
	// The marker takes the seq of the last dropped entry, so seqs stay
	// increasing and a reader resuming before it sees it.
	m := entry{Kind: "dropped", Seq: s.log[i].Seq - 1, Text: fmt.Sprintf("%d earlier events dropped", s.dropped)}
	s.log = append([]entry{m}, s.log[i:]...)
	s.bytes += m.size()
}

func (s *session) add(e entry) {
	s.mu.Lock()
	s.appendLocked(e)
	s.mu.Unlock()
}

// since returns the entries after seq, the channel closed on the next
// append, and whether the session has ended.
func (s *session) since(seq int) ([]entry, <-chan struct{}, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, _ := slices.BinarySearchFunc(s.log, seq+1, func(e entry, t int) int { return e.Seq - t })
	return slices.Clone(s.log[i:]), s.wake, s.ended
}

// expire marks every open approval as no longer answerable.
func (s *session) expireLocked() {
	for id := range s.pending {
		s.appendLocked(entry{Kind: "approval-done", ApprovalID: id, Text: "expired"})
	}
	clear(s.pending)
}

// pump moves runner events into the log until the session ends.
func (m *sessions) pump(s *session) {
	for ev := range s.rs.Events() {
		s.gate.Lock() // after an approve in flight has logged its answer
		e := entry{Kind: ev.Kind, Text: ev.Text, Tool: ev.Tool, Input: ev.Input, ApprovalID: ev.ApprovalID, SessionID: ev.SessionID}
		s.mu.Lock()
		learned := ev.SessionID != "" && ev.SessionID != s.id
		if learned {
			s.id = ev.SessionID
		}
		switch ev.Kind {
		case "approval":
			s.pending[ev.ApprovalID] = e
		case "turn-end", "exit":
			// codex drops a turn's open approvals at turn end; claude's
			// end with the process.
			if ev.Kind == "exit" || s.Tool == "codex" {
				s.expireLocked()
			}
		}
		if ev.Kind == "exit" {
			s.ended = true
		}
		s.appendLocked(e)
		id, title := s.id, s.title
		s.mu.Unlock()
		s.gate.Unlock()
		if learned {
			m.remember(s, id, title)
		}
	}
	s.mu.Lock()
	if !s.ended { // channel closed without an exit event
		s.ended = true
		s.appendLocked(entry{Kind: "exit"})
	}
	s.mu.Unlock()
	if s.mcpFile != "" {
		_ = os.Remove(s.mcpFile)
	}
	m.pruneEnded()
	close(s.pumped)
}

// maxEnded is how many ended conversations stay listed (their log readable,
// resumable from the list) before the oldest are forgotten.
var maxEnded = 16

// pruneEnded forgets the oldest ended sessions beyond maxEnded.
func (m *sessions) pruneEnded() {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ended []*session
	for _, s := range m.m {
		if !s.info().Running {
			ended = append(ended, s)
		}
	}
	if len(ended) <= maxEnded {
		return
	}
	slices.SortFunc(ended, func(a, b *session) int { return a.started.Compare(b.started) })
	for _, s := range ended[:len(ended)-maxEnded] {
		delete(m.m, s.Key)
	}
}

// sessions holds the conversations of this desk run.
type sessions struct {
	srv      *Server
	mu       sync.Mutex
	m        map[string]*session
	starting int // starts past the limit check, not yet in m
}

func (m *sessions) get(key string) (*session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.m[key]
	return s, ok
}

// all are the sessions of project ("": every one), newest first.
func (m *sessions) all(project string) []*session {
	m.mu.Lock()
	out := make([]*session, 0, len(m.m))
	for _, s := range m.m {
		if project == "" || s.Project == project {
			out = append(out, s)
		}
	}
	m.mu.Unlock()
	slices.SortFunc(out, func(a, b *session) int { return b.started.Compare(a.started) })
	return out
}

func (m *sessions) list(project string) []sessionInfo {
	all := m.all(project)
	out := make([]sessionInfo, 0, len(all))
	for _, s := range all {
		out = append(out, s.info())
	}
	slices.SortFunc(out, func(a, b sessionInfo) int { return b.Started.Compare(a.Started) })
	return out
}

func (m *sessions) remember(s *session, id, title string) {
	if err := m.srv.store.remember(s.Project, Recent{ID: id, Tool: s.Tool, Title: title, At: m.srv.now().UTC()}); err != nil {
		m.srv.logf("cairn-desk: save recent conversation: %v", err)
	}
}

var maxRunning = 32 // a var for tests

var errTooMany = errors.New("too many conversations")

// start launches tool in project p (resuming resume when set) on cairn
// account acct ("": main).
func (m *sessions) start(p Project, tool, resume, model, acct string) (*session, error) {
	if tool != "claude" && tool != "codex" {
		return nil, fmt.Errorf("unknown tool %q (claude or codex)", tool)
	}
	accEnv, ok := m.srv.accountEnv(tool, acct)
	if !ok {
		return nil, fmt.Errorf("no %s account %q (cairn account ls lists them)", tool, acct)
	}
	if acct == "main" {
		acct = ""
	}
	if len(resume) > 200 || len(model) > 100 {
		return nil, errors.New("resume id or model too long")
	}
	// Check and reserve under one lock so concurrent starts cannot pass
	// the limit together.
	m.mu.Lock()
	running := m.starting
	for _, s := range m.m {
		if s.info().Running {
			running++
		}
	}
	if running >= maxRunning {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: at most %d conversations run at once; stop one first", errTooMany, maxRunning)
	}
	m.starting++
	m.mu.Unlock()
	added := false
	defer func() {
		if !added {
			m.mu.Lock()
			m.starting--
			m.mu.Unlock()
		}
	}()
	o := m.srv.o
	key := "s" + randHex(8)
	sp := runner.Spec{Tool: tool, Dir: p.Path, Resume: resume, Model: model, Env: append(slices.Clone(o.ChildEnv), accEnv...)}
	s := &session{Key: key, Project: p.ID, Tool: tool, Account: acct, feed: m.srv.ui, started: m.srv.now(), wake: make(chan struct{}),
		pending: map[string]entry{}, id: resume, pumped: make(chan struct{}), secret: randHex(32)}
	switch tool {
	case "claude":
		sp.Binary = o.Claude
		f, err := m.srv.writeMCPConfig(key, s.secret, true)
		if err != nil {
			return nil, err
		}
		sp.MCPConfig, s.mcpFile = f, f
	case "codex":
		sp.Binary = o.Codex
		sp.ApprovalPolicy = "on-request"
		// codex asks for approvals itself; it gets our MCP server only for
		// the handoff tools, so only once this desk has joined a hub.
		if _, err := hubcli.LoadToken(o.State); err == nil {
			f, err := m.srv.writeMCPConfig(key, "", false)
			if err != nil {
				return nil, err
			}
			sp.MCPConfig, s.mcpFile = f, f
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	rs, err := runner.Start(ctx, sp)
	if err != nil {
		if s.mcpFile != "" {
			_ = os.Remove(s.mcpFile)
		}
		return nil, err
	}
	s.rs = rs
	if id := rs.ID(); id != "" {
		s.id = id
	}
	m.mu.Lock()
	m.m[key] = s
	m.starting--
	added = true
	m.mu.Unlock()
	go m.pump(s)
	m.srv.ui.changed()
	if s.id != "" {
		m.remember(s, s.id, "")
	}
	return s, nil
}

// maxPrompt is the desk's prompt cap (the runner's own is 1 MiB; the
// request body cap is 1 MiB too, so 256 KiB leaves room for JSON escaping).
const maxPrompt = 256 << 10

func (m *sessions) send(ctx context.Context, s *session, prompt string) error {
	if prompt == "" || len(prompt) > maxPrompt || !utf8.ValidString(prompt) {
		return fmt.Errorf("prompt must be 1..%d bytes of UTF-8", maxPrompt)
	}
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return errors.New("this conversation has ended; resume it to continue")
	}
	s.draft = ""
	first := s.title == ""
	if first {
		s.title = shorten(prompt, 80)
	}
	id, title := s.id, s.title
	s.appendLocked(entry{Kind: "user", Text: prompt})
	s.mu.Unlock()
	if first && id != "" {
		m.remember(s, id, title)
	}
	if err := s.rs.Send(ctx, prompt); err != nil {
		s.add(entry{Kind: "error", Text: "send: " + err.Error()})
		return err
	}
	return nil
}

func (m *sessions) approve(s *session, id string, allow bool) error {
	s.mu.Lock()
	_, open := s.pending[id]
	s.mu.Unlock()
	if !open {
		return errors.New("this approval is no longer open")
	}
	s.gate.Lock()
	defer s.gate.Unlock()
	if err := s.rs.Approve(id, allow); err != nil {
		// Gone on the tool's side (timed out, turn over): close the card.
		s.mu.Lock()
		if _, ok := s.pending[id]; ok {
			delete(s.pending, id)
			s.appendLocked(entry{Kind: "approval-done", ApprovalID: id, Text: "expired"})
		}
		s.mu.Unlock()
		return errors.New("this approval is no longer open")
	}
	text := "denied"
	if allow {
		text = "allowed"
	}
	s.mu.Lock()
	if _, ok := s.pending[id]; ok {
		delete(s.pending, id)
		s.appendLocked(entry{Kind: "approval-done", ApprovalID: id, Text: text})
	}
	s.mu.Unlock()
	return nil
}

// end ends the session's process and keeps it listed, ended (its log
// readable, resumable), as when the tool exits by itself.
func (m *sessions) end(s *session) error {
	err := s.rs.Stop()
	<-s.pumped
	m.srv.ui.changed()
	return err
}

// stop ends the session's process and forgets it. It returns once pump
// has drained the events and removed the MCP config.
func (m *sessions) stop(s *session) error {
	err := s.rs.Stop()
	<-s.pumped
	m.mu.Lock()
	delete(m.m, s.Key)
	m.mu.Unlock()
	m.srv.ui.changed()
	return err
}

func (m *sessions) stopAll() {
	m.mu.Lock()
	all := make([]*session, 0, len(m.m))
	for _, s := range m.m {
		all = append(all, s)
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, s := range all {
		wg.Go(func() { _ = m.stop(s) })
	}
	wg.Wait()
}

func shorten(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// writeMCPConfig writes the --mcp-config file of one session: our own
// binary as the "cairn" MCP server with this desk's state dir (for the
// handoff tools, when joined) and, with approve, told through env how to
// reach this desk (its URL, the session's own secret and key). codex
// gets the same file through the runner, as -c flags without env, so the
// state dir is an argument. 0600, removed when the session ends and when
// the desk exits.
func (srv *Server) writeMCPConfig(key, secret string, approve bool) (string, error) {
	dir := filepath.Join(srv.o.State, "run")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	cmd := srv.o.MCPCommand
	if len(cmd) == 0 {
		exe, err := os.Executable()
		if err != nil {
			return "", err
		}
		cmd = []string{exe, "mcp"}
	}
	args := append(slices.Clone(cmd[1:]), "--state", srv.o.State)
	server := map[string]any{"command": cmd[0], "args": args}
	if approve {
		server["env"] = map[string]string{envURL: srv.baseURL(), envSecret: secret, envSession: key}
	} else {
		server["args"] = append(args, "--no-approve")
	}
	cfg := map[string]any{"mcpServers": map[string]any{"cairn": server}}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", err
	}
	p := filepath.Join(dir, key+".mcp.json")
	if err := writeAtomic(p, b); err != nil {
		return "", err
	}
	return p, nil
}

func (s *session) busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.working && !s.ended
}

// approvals are the open permission requests, oldest first.
func (s *session) approvals() []uiApproval {
	s.mu.Lock()
	defer s.mu.Unlock()
	es := make([]entry, 0, len(s.pending))
	for _, e := range s.pending {
		es = append(es, e)
	}
	slices.SortFunc(es, func(a, b entry) int { return a.Seq - b.Seq })
	out := make([]uiApproval, 0, len(es))
	for _, e := range es {
		out = append(out, approvalOf(e.ApprovalID, e.Tool, e.Input))
	}
	return out
}

// chat is one page of the session's log as chat messages: up to n of
// them from entries before seq before (0: the end), oldest first, and the
// seq to pass as before for the older page (0: none).
func (s *session) chat(before int64, n int) ([]viewdoc.ChatMsg, int64) {
	s.mu.Lock()
	log := s.log
	end := len(log)
	if before > 0 {
		end, _ = slices.BinarySearchFunc(log, int(before), func(e entry, t int) int { return e.Seq - t })
	}
	var picked []viewdoc.ChatMsg
	first := 0
	i := end - 1
	for ; i >= 0 && len(picked) < n; i-- {
		if m, ok := chatMsg(log[i], s.started); ok {
			picked = append(picked, m)
			first = log[i].Seq
		}
	}
	s.mu.Unlock()
	slices.Reverse(picked)
	var prev int64
	if i >= 0 && len(picked) > 0 {
		prev = int64(first)
	}
	if picked == nil {
		picked = []viewdoc.ChatMsg{}
	}
	return picked, prev
}

// chatMsg is a log entry as a chat message (false: not shown).
func chatMsg(e entry, at time.Time) (viewdoc.ChatMsg, bool) {
	m := viewdoc.ChatMsg{At: at, Kind: "text"}
	switch e.Kind {
	case "user":
		m.Role, m.Text = "user", e.Text
	case "text":
		m.Role, m.Text = "assistant", e.Text
	case "tool":
		m.Role, m.Kind, m.Summary, m.Text = "assistant", "tool_use", ui.SafeLine(e.Tool), string(e.Input)
	case "approval":
		m.Role, m.Text = "assistant", "asks to run "+e.Tool
	case "approval-done":
		m.Role, m.Text = "user", "permission "+e.Text
	case "error":
		m.Role, m.Text = "assistant", "error: "+e.Text
	case "dropped", "exit":
		m.Role, m.Text = "assistant", strings.TrimSpace("— "+e.Kind+" "+e.Text)
	default:
		return m, false
	}
	m.Text = index.CapText(index.Redact(ui.SafeText(m.Text)))
	return m, true
}
