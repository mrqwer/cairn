package host

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Options say what Run hosts.
type Options struct {
	State   string // cairn-desk's state dir
	Tool    string // claude or codex
	Account string // shown in the registry; the caller puts it in Env
	Bin     string // the tool's executable
	Args    []string
	Env     []string // the whole environment; nil: this process's
	Dir     string   // "": the current dir
	Self    string   // the cairn-desk executable the hooks run
	// Stdin and Stdout replace this process's terminal (tests).
	Stdin  io.Reader
	Stdout io.Writer
	// Quiet is how long the terminal must have had no keystroke before a
	// queued message is typed (default 3 s).
	Quiet time.Duration
	// Settle is the pause between a paste and its Enter (default 200 ms).
	Settle time.Duration
	// Grace: claude that reports nothing this long after the host typed
	// (or started it) counts as idle (default 15 s).
	Grace time.Duration
	// Ready, when set, is called once the host is listed.
	Ready func(Info)
}

// Limits of what a client may queue.
const (
	maxText  = 256 << 10
	maxQueue = 100
)

type approval struct {
	Approval
	touched bool // the person pressed a key in it (it is the terminal's now)
}

// host is one running session.
type host struct {
	o    Options
	dir  string
	t    *term
	wake chan struct{}

	mu        sync.Mutex
	info      Info
	queue     []Item
	state     string
	graceAt   time.Time // working set by the host: idle after this
	lastKey   time.Time
	approvals []*approval
	issued    map[string]bool // approval ids ever listed
	lastTool  struct {
		name  string
		input map[string]any
	}
	paste bool // the tool turned bracketed paste on

	parser   inputParser // terminal input
	escTimer *time.Timer // flushes a sequence cut by a read boundary
	// The terminal's input line: draft printable characters typed (or
	// pasted) since the last Enter (or ^U, ^C, Esc Esc, a submitted
	// prompt). Other keys (arrows, Tab, Shift+Tab, ^O, modifiers) do not
	// count.
	draft   int
	draftAt time.Time // when the line last went from empty to text
	// starting: claude has not said SessionStart yet (nor has the grace
	// run out): what the terminal sends is its replies to the tool's
	// startup queries, or keys pressed before there is an input line,
	// and starts no draft.
	starting bool
	prev     keyEv     // the last key the person pressed
	lastEsc  time.Time // when that was a lone Esc
	// release: the person said "type anyway": the next queued message
	// is typed despite a draft (and without the quiet wait), once.
	release bool

	dbg    *inputLog // CAIRN_DESK_DEBUG_INPUT: draft changes, or nil
	curEvs []keyEv   // the read being folded (for dbg)
}

// escWait is how long a lone Esc (or a cut sequence) waits for the rest.
const escWait = 50 * time.Millisecond

// escEscClear: claude empties its input line on two Esc within this.
const escEscClear = time.Second

// heldDraft starts Status.Held while the terminal's input line may hold
// text; heldText is all of it.
const heldDraft = "unsent text in the terminal"

func heldText(n int, at time.Time) string {
	s := "s"
	if n == 1 {
		s = ""
	}
	return fmt.Sprintf("%s (%d character%s typed at %s)", heldDraft, n, s, at.Local().Format("15:04:05"))
}

// outputQuiet: while the tool keeps drawing (claude's spinner), the
// grace fallback to idle waits.
const outputQuiet = 2 * time.Second

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported systems
	}
	return hex.EncodeToString(b)
}

// Run runs the tool until it ends and returns its exit code. Cancelling
// ctx ends the session as a closed terminal does.
func Run(ctx context.Context, o Options) (int, error) {
	if o.Tool != "claude" && o.Tool != "codex" {
		return 1, fmt.Errorf("unknown tool %q (claude or codex)", o.Tool)
	}
	if o.State == "" || o.Bin == "" || o.Self == "" {
		return 1, errors.New("host: State, Bin and Self are required")
	}
	if o.Quiet <= 0 {
		o.Quiet = 3 * time.Second
	}
	if o.Settle <= 0 {
		o.Settle = 200 * time.Millisecond
	}
	if o.Grace <= 0 {
		o.Grace = 15 * time.Second
	}
	console := o.Stdin == nil && o.Stdout == nil && isConsole()
	if o.Stdout == nil {
		o.Stdout = os.Stdout
	}
	if o.Env == nil {
		o.Env = os.Environ()
	}
	cwd := o.Dir
	if cwd == "" {
		var err error
		if cwd, err = os.Getwd(); err != nil {
			return 1, err
		}
	}
	h := &host{o: o, dir: HostsDir(o.State), wake: make(chan struct{}, 1), issued: map[string]bool{}}
	if err := os.MkdirAll(h.dir, 0o700); err != nil {
		return 1, err
	}
	if err := os.Chmod(h.dir, 0o700); err != nil {
		return 1, err
	}
	id := randHex(8)
	if lv := debugInputLevel(o.Env); lv > 0 {
		h.dbg = &inputLog{path: inputLogPath(h.dir, id), level: lv}
		defer h.dbg.close()
	}
	ln, ep, err := listen(h.dir, id)
	if err != nil {
		return 1, fmt.Errorf("host: listen: %w", err)
	}
	defer func() { _ = ln.Close() }()
	h.info = Info{ID: id, Tool: o.Tool, Account: o.Account, PID: os.Getpid(), Started: time.Now().UTC(),
		ProcStart: procStart(os.Getpid()), CWD: cwd, Endpoint: ep, Secret: randHex(32)}
	defer removeHostFiles(h.dir, h.info)
	args, err := h.hookArgs()
	if err != nil {
		return 1, err
	}
	if err := writeInfo(h.dir, h.info); err != nil {
		return 1, err
	}
	go h.serve(ln)

	now := time.Now()
	h.lastKey, h.state = now, StateIdle
	if o.Tool == "claude" { // idle once SessionStart says so
		h.state, h.graceAt, h.starting = StateWorking, now.Add(o.Grace), true
	}
	env := append(append([]string{}, o.Env...), "CAIRN_DESK_HOST="+id)
	t, err := startTerm(termOptions{Bin: o.Bin, Args: append(args, o.Args...), Env: env, Dir: o.Dir,
		Out: &outWatch{h: h, w: o.Stdout}, Console: console})
	if err != nil {
		return 1, err
	}
	h.mu.Lock()
	h.t = t
	h.info.Child = t.pid()
	info := h.info
	h.mu.Unlock()
	if err := writeInfo(h.dir, info); err != nil {
		t.hangup()
		_, _ = t.wait()
		return 1, err
	}
	if o.Ready != nil {
		o.Ready(info)
	}
	if o.Stdin != nil {
		go func() { _, _ = io.Copy(writerFunc(h.key), o.Stdin) }()
	} else {
		go consoleKeys(h.key)
	}
	done := make(chan struct{})
	defer close(done)
	go h.typer(done)
	stop := context.AfterFunc(ctx, t.hangup)
	defer stop()
	return t.wait()
}

// hookArgs are the tool arguments that make it report to this host.
func (h *host) hookArgs() ([]string, error) {
	reg := h.dir + string(os.PathSeparator) + h.info.ID + ".json"
	if h.o.Tool == "codex" {
		b, err := marshalNoEscape([]string{h.o.Self, "hook", "--registry", reg, "codex"})
		if err != nil {
			return nil, err
		}
		return []string{"-c", "notify=" + string(b)}, nil
	}
	b, err := claudeSettings(h.o.Self, reg)
	if err != nil {
		return nil, err
	}
	p := settingsPath(h.dir, h.info.ID)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		return nil, err
	}
	return []string{"--settings", p}, nil
}

func (h *host) poke() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

// key passes terminal input on, noting it.
func (h *host) key(b []byte) error {
	h.mu.Lock()
	now := time.Now()
	h.foldAll(h.parser.parse(b), now)
	switch {
	case !h.parser.waiting():
		if h.escTimer != nil {
			h.escTimer.Stop()
		}
	case h.parser.fresh || h.escTimer == nil:
		// A cut sequence waits escWait from where it started, however
		// many reads follow (a string reply that never ends cannot keep
		// keys from being counted for long).
		if h.escTimer != nil {
			h.escTimer.Stop()
		}
		h.escTimer = time.AfterFunc(escWait, h.flushKeys)
	}
	h.mu.Unlock()
	h.poke()
	return h.t.write(b)
}

// flushKeys ends a sequence the next read did not complete.
func (h *host) flushKeys() {
	h.mu.Lock()
	h.foldAll(h.parser.flush(), time.Now())
	h.escTimer = nil
	h.mu.Unlock()
	h.poke()
}

// foldAll notes the keys of one read (caller holds mu).
func (h *host) foldAll(evs []keyEv, now time.Time) {
	h.curEvs = evs
	for _, e := range evs {
		h.fold(e, now)
	}
	h.curEvs = nil
}

// setDraft sets the input line's length (caller holds mu), noting why
// in the debug log when it turns from empty to text or back.
func (h *host) setDraft(n int, why string, now time.Time) {
	was := h.draft > 0
	if n > 0 && !was {
		h.draftAt = now
	}
	h.draft = n
	if h.dbg != nil && was != (n > 0) {
		h.dbg.write(now, why, n, h.state, h.curEvs)
	}
}

// fold notes one terminal key (caller holds mu).
func (h *host) fold(e keyEv, now time.Time) {
	if e.kind == keyReport {
		return
	}
	h.lastKey = now
	if len(h.approvals) > 0 { // claude's prompt has the keys
		a := h.approvals[0]
		a.touched = true
		switch {
		case e.kind == keyEsc || e.kind == keyInterrupt:
			// No / interrupt: the turn ends and Stop does not run.
			h.state, h.graceAt, h.approvals = StateIdle, time.Time{}, nil
		case e.kind == keyEnter || (e.kind == keyText && e.r >= '1' && e.r <= '9'):
			// Answered: yes runs the tool (a hook follows), no ends the
			// turn without one; the grace fallback covers that.
			h.approvals = h.approvals[1:]
			h.state, h.graceAt = StateWorking, now.Add(h.o.Grace)
			if len(h.approvals) > 0 {
				h.state, h.graceAt = StateWaits, time.Time{}
			}
		}
		return
	}
	prev := h.prev
	h.prev = e
	switch e.kind {
	case keyText:
		if !h.starting {
			h.setDraft(h.draft+1, "typed", now)
		}
	case keyBackspace:
		if h.draft > 0 {
			h.setDraft(h.draft-1, "backspace", now)
		}
	case keyEnter:
		if prev.kind == keyText && prev.r == '\\' {
			if !h.starting {
				h.setDraft(h.draft+1, "backslash-enter", now) // claude: a newline, not a send
			}
		} else {
			h.setDraft(0, "enter", now)
		}
	case keyClear:
		h.setDraft(0, "ctrl-u", now)
	case keyInterrupt:
		h.setDraft(0, "ctrl-c", now)
		if h.state != StateIdle { // interrupts the turn; Stop does not run
			h.state, h.graceAt = StateIdle, time.Time{}
		}
	case keyEsc:
		if prev.kind == keyEsc && now.Sub(h.lastEsc) <= escEscClear {
			h.setDraft(0, "esc-esc", now) // claude: Esc Esc empties the input line
		}
		h.lastEsc = now
		if h.state != StateIdle {
			h.state, h.graceAt = StateIdle, time.Time{}
		}
	}
}

// held is why queued messages wait although the tool is idle, or "".
func (h *host) held() string {
	if h.draft > 0 {
		return heldText(h.draft, h.draftAt)
	}
	return ""
}

// typer types queued messages when the tool is idle and the terminal quiet.
func (h *host) typer(done <-chan struct{}) {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		h.mu.Lock()
		now := time.Now()
		if h.state == StateWorking && !h.graceAt.IsZero() && !now.Before(h.graceAt) {
			h.state, h.graceAt, h.starting = StateIdle, time.Time{}, false
		}
		wait := time.Hour
		var next *Item
		if len(h.queue) > 0 && h.state == StateIdle && len(h.approvals) == 0 && (h.held() == "" || h.release) {
			if q := h.lastKey.Add(h.o.Quiet); now.Before(q) && !h.release {
				wait = q.Sub(now)
			} else {
				it := h.queue[0]
				h.queue = h.queue[1:]
				next = &it
				why := "queue typed"
				if h.release {
					why = "type anyway"
				}
				h.release = false
				h.setDraft(0, why, now) // its Enter sends the line
				h.state = StateWorking
				if h.o.Tool == "claude" {
					h.graceAt = now.Add(h.o.Grace)
				}
			}
		}
		if !h.graceAt.IsZero() && h.graceAt.Sub(now) < wait {
			wait = h.graceAt.Sub(now)
		}
		paste := h.paste
		h.mu.Unlock()
		if next != nil {
			h.typeText(next.Text, paste)
			continue
		}
		timer.Reset(max(wait, time.Millisecond))
		select {
		case <-done:
			return
		case <-h.wake:
		case <-timer.C:
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}
}

// typeText types text as a paste, then Enter.
func (h *host) typeText(text string, paste bool) {
	if h.t.write([]byte(typed(text, paste))) != nil {
		return
	}
	time.Sleep(h.o.Settle)
	_ = h.t.write([]byte("\r"))
}

// typed is text as a terminal pastes it: no control characters but
// newline and tab (so it cannot end the paste or press a key), trailing
// newlines dropped; bracketed when the tool asked for it, else with each
// newline as the Enter a terminal sends.
func typed(text string, bracketed bool) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.Map(func(r rune) rune {
		if (unicode.IsControl(r) && r != '\n' && r != '\t') || r == utf8.RuneError {
			return -1
		}
		return r
	}, text)
	text = strings.TrimRight(text, "\n")
	if bracketed {
		return "\x1b[200~" + text + "\x1b[201~"
	}
	return strings.ReplaceAll(text, "\n", "\r")
}

// outWatch passes the tool's output on, noting bracketed paste mode.
type outWatch struct {
	h      *host
	w      io.Writer
	tail   []byte
	failed bool
}

var (
	pasteOn  = []byte("\x1b[?2004h")
	pasteOff = []byte("\x1b[?2004l")
)

func (o *outWatch) Write(p []byte) (int, error) {
	buf := append(o.tail, p...)
	on, off := bytes.LastIndex(buf, pasteOn), bytes.LastIndex(buf, pasteOff)
	o.h.mu.Lock()
	if on >= 0 || off >= 0 {
		o.h.paste = on > off
	}
	if g := time.Now().Add(outputQuiet); !o.h.graceAt.IsZero() && o.h.graceAt.Before(g) {
		o.h.graceAt = g // still drawing: not idle yet
	}
	o.h.mu.Unlock()
	keep := len(pasteOn) - 1
	if len(buf) < keep {
		keep = len(buf)
	}
	o.tail = append(o.tail[:0], buf[len(buf)-keep:]...)
	if !o.failed {
		if _, err := o.w.Write(p); err != nil {
			o.failed = true // never block the tool on a gone terminal
		}
	}
	return len(p), nil
}

// serve answers the channel until ln closes.
func (h *host) serve(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		go h.conn(c)
	}
}

func (h *host) conn(c net.Conn) {
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	var req request
	if err := json.NewDecoder(io.LimitReader(c, maxLine)).Decode(&req); err != nil {
		return
	}
	var r response
	if !sameSecret(req.Secret, h.info.Secret) {
		r.Error = "host: wrong secret"
	} else {
		r = h.do(req)
	}
	b, _ := json.Marshal(r)
	_, _ = c.Write(append(b, '\n'))
}

// do runs one request.
func (h *host) do(req request) response {
	var r response
	fail := func(f string, a ...any) response { return response{Error: fmt.Sprintf(f, a...)} }
	switch req.Op {
	case "send":
		text := strings.TrimRight(req.Text, "\r\n")
		switch {
		case req.From != "ui" && req.From != "cli":
			return fail("host: from must be ui or cli")
		case strings.TrimSpace(text) == "":
			return fail("host: nothing to send")
		case len(text) > maxText || !utf8.ValidString(text):
			return fail("host: the message is too long or not UTF-8")
		}
		h.mu.Lock()
		if len(h.queue) >= maxQueue {
			h.mu.Unlock()
			return fail("host: the queue is full (%d messages)", maxQueue)
		}
		it := Item{ID: randHex(4), Text: text, From: req.From, At: time.Now().UTC()}
		h.queue = append(h.queue, it)
		r.Item, r.Position = &it, len(h.queue)
		h.mu.Unlock()
		h.poke()
	case "queue":
		h.mu.Lock()
		r.Items = append([]Item{}, h.queue...)
		h.mu.Unlock()
	case "release":
		h.mu.Lock()
		n := len(h.queue)
		if n > 0 {
			h.release = true
		}
		h.mu.Unlock()
		if n == 0 {
			return fail("host: nothing queued")
		}
		h.poke()
	case "drop", "move":
		h.mu.Lock()
		defer h.mu.Unlock()
		i := h.find(req.ID)
		if i < 0 {
			return fail("host: no queued message %q", req.ID)
		}
		it := h.queue[i]
		if req.Op == "move" && (req.Pos < 1 || req.Pos > len(h.queue)) {
			return fail("host: position %d is not between 1 and %d", req.Pos, len(h.queue))
		}
		h.queue = append(h.queue[:i], h.queue[i+1:]...)
		if req.Op == "move" {
			h.queue = append(h.queue[:req.Pos-1], append([]Item{it}, h.queue[req.Pos-1:]...)...)
		}
	case "status":
		h.mu.Lock()
		r.Status = &Status{State: h.state, Conversation: h.info.Conversation, QueueLen: len(h.queue), Held: h.held()}
		h.mu.Unlock()
	case "approvals":
		h.mu.Lock()
		for _, a := range h.approvals {
			if !a.touched {
				r.Approvals = append(r.Approvals, a.Approval)
			}
		}
		h.mu.Unlock()
	case "answer":
		return h.answer(req.ID, req.Allow)
	case "hook":
		h.hook(req.Event, req.Payload)
		h.poke()
	default:
		return fail("host: unknown request %q", req.Op)
	}
	return r
}

func (h *host) find(id string) int {
	for i, it := range h.queue {
		if it.ID == id {
			return i
		}
	}
	return -1
}

// answer answers the oldest open prompt by typing claude's keys for it.
func (h *host) answer(id string, allow bool) response {
	h.mu.Lock()
	if !h.issued[id] {
		h.mu.Unlock()
		return response{Error: fmt.Sprintf("host: no permission prompt %q", id)}
	}
	if len(h.approvals) == 0 || h.approvals[0].ID != id {
		for _, a := range h.approvals {
			if a.ID == id && !a.touched {
				h.mu.Unlock()
				return response{Error: "host: answer the earlier permission prompt first"}
			}
		}
		h.mu.Unlock()
		return response{Error: ErrAnswered.Error(), Answered: true}
	}
	if h.approvals[0].touched || h.parser.waiting() { // a key (Esc?) from the terminal is on its way
		h.mu.Unlock()
		return response{Error: ErrAnswered.Error(), Answered: true}
	}
	open := h.approvals
	keys := "\x1b" // no: claude ends the turn (its other prompts go too)
	h.state, h.graceAt, h.approvals = StateIdle, time.Time{}, nil
	if allow {
		keys = "1" // the one-time yes; no Enter: the digit chooses at once
		h.approvals = open[1:]
		h.state, h.graceAt = StateWorking, time.Now().Add(h.o.Grace)
		if len(h.approvals) > 0 {
			h.state, h.graceAt = StateWaits, time.Time{}
		}
	}
	t := h.t
	h.mu.Unlock()
	if t == nil {
		return response{Error: "host: the tool is not running yet"}
	}
	if err := t.write([]byte(keys)); err != nil {
		return response{Error: "host: " + err.Error()}
	}
	h.poke()
	return response{}
}

// marshalNoEscape is JSON without HTML escapes (valid TOML too).
func marshalNoEscape(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(buf.Bytes()), nil
}
