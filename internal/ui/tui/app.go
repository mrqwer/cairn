package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/run"
)

// nowKind is one input of the Now line, loaded on its own.
type nowKind int

const (
	nowAgents nowKind = iota
	nowWorkspace
	nowTasks
	nowHub
	nowKinds
)

// loadMsg is a screen load's result (partial: the list before a slower
// part, more follows; else the load is over).
type loadMsg struct {
	req     LoadReq
	s       view.Screen
	err     error
	partial bool
}

// nowMsg is a Now-line input's result: set puts it into the inputs (nil
// when the load failed: its parts are left out).
type nowMsg struct {
	kind nowKind
	set  func(*view.NowInputs)
}

// SignalError is Run's result when a terminating signal (or the terminal
// going away, as SIGHUP) ended it; the terminal is already restored. The
// cli exits 128 + the signal number.
type SignalError struct{ Signal os.Signal }

func (e *SignalError) Error() string { return "cairn ui: " + e.Signal.String() }

// firstFrameHook, when set (tests), is called on the loop right after the
// first frame is drawn, before the work deferred until then starts.
var firstFrameHook func()

// tailMsg is a conversation preview's transcript.
type tailMsg struct {
	id  string
	t   Tail
	err error
}

// tailAskMsg is a first transcript read that waited tailSettle: the loop
// starts it when the preview still shows that conversation.
type tailAskMsg struct{ req LoadReq }

// importMsg is a background import's progress (done: it ended).
type importMsg struct {
	p    view.ImportProgress
	done bool
}

// tickMsg is a poll's result: the screens whose data changed.
type tickMsg struct{ changed []view.ScreenID }

// jobMsg is a job's line or end, from the runner's subscription.
type jobMsg struct{ ev run.JobEvent }

// promptMsg is the permission prompt an approve or deny read.
type promptMsg struct {
	seq  int
	act  view.Action
	out  []byte
	code int
	err  error
}

// choicesMsg is the new-task form's project choices.
type choicesMsg struct {
	ids []string
	err error
}

// errQuit ends the loop without an error (a quit after the job stopped).
var errQuit = errors.New("quit")

// quitWait is how long q → y waits for the job to stop before quitting
// anyway. Quitting interrupts the job again (Run's context ends: SIGINT,
// then SIGKILL after the runner's grace) and its output is no longer
// read, so it does not outlive the UI for long.
const quitWait = 30 * time.Second

// handoffWait bounds the wait for the key read to stop when the loop ends
// during a handoff; childWait how long a child still running then has to
// end on the forwarded signal, and then on SIGKILL.
const (
	handoffWait = 5 * time.Second
	childWait   = time.Second
)

// app is the event loop's state. Only the loop goroutine touches it and
// the model; loaders, Now inputs and polls run in goroutines of their own
// and send their results back on msgs.
type app struct {
	ctx    context.Context
	t      Terminal
	m      *Model
	r      Runner
	events <-chan term.Event
	src    view.Source
	w      *view.Watcher
	msgs   chan any

	inflight map[view.ScreenID]bool
	queued   map[view.ScreenID]*LoadReq

	in       view.NowInputs
	nowBusy  [nowKinds]bool
	nowAgain [nowKinds]bool
	nowSeen  [nowKinds]bool

	ticking  bool
	ready    bool // the first frame may be drawn
	framed   bool // the first frame was drawn
	start    view.ScreenID
	loadingC <-chan time.Time

	quitting bool // q → y: quit once the job stopped
	quitC    <-chan time.Time
}

// Run is the TUI's event loop on t until the user quits, a terminating
// signal arrives (the terminal is then already restored) or ctx ends. It
// handles terminal events, polls w once a second (w nil: no polling),
// reloads the screens a change on the bus touches as soon as it is
// announced (view.WatchBus on w's runtime directory) and
// runs screen loads in goroutines, one in flight per screen (a newer ask
// waits for it), applying their results on the loop. The Now line's inputs
// load independently. The first frame is drawn as soon as the start
// screen's data is in or its 150 ms loading state is due; the Now line's
// parts fill in as they arrive. When m opens on no screen in particular,
// the start screen is chosen first from the agent records alone
// (view.StartScreen), which reads no tmux. Before the first frame only the
// start screen's load reads tmux: the Now inputs that read it (projects
// to apply, sessions lost) and the poll's baseline start after it. The
// Now line's stale count comes from Knowledge loads only (staleness runs
// on entering Knowledge and on r, spec §9). A terminating signal ends Run
// with a *SignalError; q, Ctrl-C and ctx ending with nil.
//
// With a Runner (m's Options) action keys run their command: a run-mode
// job in the background, its lines and end handed to the loop from the
// runner's subscription; a handoff with the terminal suspended; an exec
// with the terminal restored. Ctrl-Z stops the UI (term.Stop).
func Run(ctx context.Context, t Terminal, m *Model, src view.Source, w *view.Watcher) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // loaders still out stop
	a := &app{ctx: ctx, t: t, m: m, r: m.o.Runner, src: src, w: w, msgs: make(chan any, 64),
		inflight: map[view.ScreenID]bool{}, queued: map[view.ScreenID]*LoadReq{}}
	events := t.Events(ctx)
	a.events = events
	if a.r != nil {
		sub, stop := a.r.Subscribe()
		defer stop()
		go a.follow(sub)
	}
	a.start = m.id()
	if w, h, err := t.Size(); err == nil && w > 0 {
		m.SetSize(w, h) // a key before the first frame (Ctrl-/) knows the width
	}
	_ = a.apply(m.Init())
	a.loadNow(nowAgents) // no tmux: records and lock files
	if imp := m.o.Import; imp != nil {
		go func() {
			defer func() {
				_ = recover() // a failed import shows nothing; cairn agent import says why
				a.send(importMsg{done: true})
			}()
			_ = imp(ctx, func(p view.ImportProgress) { a.send(importMsg{p: p}) })
		}()
	}
	a.loadNow(nowHub)
	first := time.NewTimer(loadingAfter)
	defer first.Stop()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	// A change another cairn command announced reloads its screens at
	// once; the 1 s poll stays as the safety net.
	var bus <-chan view.BusUpdate
	if w != nil {
		bus = w.Bus(ctx)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-events:
			if !ok {
				return nil
			}
			if ev.Signal != nil { // a terminating signal or a lost terminal
				return &SignalError{Signal: ev.Signal}
			}
			for _, k := range ev.Keys {
				a.ready = true
				if err := a.key(k); err != nil {
					if errors.Is(err, errQuit) {
						return nil
					}
					return err
				}
			}
		case msg := <-a.msgs:
			if err := a.handle(msg); err != nil {
				if errors.Is(err, errQuit) {
					return nil
				}
				return err
			}
		case <-a.quitC:
			return nil
		case <-first.C:
			a.ready = true
		case <-a.loadingC:
			a.loadingC = nil
		case u, ok := <-bus:
			if !ok {
				bus = nil
				continue
			}
			if a.framed {
				a.changed(u.Screens)
			}
		case <-ticker.C:
			a.tick()
			_ = a.apply(a.m.Poll())
			a.setNow()
		}
		if err := a.draw(); err != nil {
			return err
		}
	}
}

// draw draws a frame once the first one is due.
func (a *app) draw() error {
	if !a.ready {
		return nil
	}
	w, h, err := a.t.Size()
	if err != nil || w <= 0 || h <= 0 {
		w, h = minW, minH
	}
	b := term.NewBuffer(w, h)
	a.m.Draw(b)
	if err := a.t.Draw(b, a.m.o.Color); err != nil {
		return err
	}
	if !a.framed {
		a.framed = true
		if firstFrameHook != nil {
			firstFrameHook()
		}
		// What reads tmux besides the start screen waits for its frame.
		a.loadNow(nowWorkspace)
		a.loadNow(nowTasks)
		a.tick() // the poll's baseline
	}
	return nil
}

// key handles one key: Ctrl-Z stops the UI; while it waits for a job to
// stop before quitting only Ctrl-C (quit now) counts; else the model's
// effect is applied. errQuit means quit.
func (a *app) key(k term.Key) error {
	if k.Code == term.KeyCtrlZ {
		_ = a.t.Stop() // the next frame is drawn in full
		return nil
	}
	if a.quitting {
		if k.Code == term.KeyCtrlC {
			return errQuit
		}
		return nil
	}
	eff := a.m.Key(k)
	if eff.Quit {
		return errQuit
	}
	return a.apply(eff)
}

// apply runs what a key or a poll asks: its loads, the new-task form's
// choices, a cancel, an action. errQuit means quit; a *SignalError that a
// signal ended a handoff.
func (a *app) apply(eff Effect) error {
	for _, req := range eff.Loads {
		a.load(req)
	}
	if len(eff.Loads) > 0 && a.loadingC == nil {
		// Redraw when a load still out would say it is loading.
		a.loadingC = time.After(loadingAfter + 10*time.Millisecond)
	}
	if eff.Choices {
		a.loadChoices()
	}
	if eff.Prompt != nil && a.r != nil {
		a.readPrompt(eff.PromptSeq, *eff.Prompt)
	}
	if eff.Seen != "" {
		go a.m.MarkSeen(a.ctx, eff.Seen)
	}
	if eff.Cancel && a.r != nil {
		_ = a.r.Cancel() // no job any more: it already ended
	}
	if eff.StopQuit {
		if !a.m.Running() {
			return errQuit
		}
		a.quitting, a.quitC = true, time.After(quitWait)
	}
	if eff.Edit != "" {
		return a.edit(eff.Edit)
	}
	if eff.Run != nil && a.r != nil {
		return a.run(*eff.Run)
	}
	return nil
}

// edit opens path in the editor with the terminal handed over (N), then
// takes the terminal back.
func (a *app) edit(path string) error {
	if err := a.t.Suspend(); err != nil {
		a.m.Ended(-1, err)
		return nil
	}
	ed := a.m.o.Edit
	if ed == nil {
		ed = runEditor
	}
	err := ed(path, a.t.TTY())
	if rerr := a.t.Resume(); rerr != nil {
		return rerr
	}
	a.m.Ended(0, err)
	return nil
}

// editorWords are $VISUAL, else $EDITOR, else vi, split on spaces.
func editorWords() []string {
	for _, k := range []string{"VISUAL", "EDITOR"} {
		if f := strings.Fields(os.Getenv(k)); len(f) > 0 {
			return f
		}
	}
	return []string{"vi"}
}

// runEditor runs $VISUAL, else $EDITOR, else vi on path, on tty.
func runEditor(path string, tty *os.File) error {
	args := append(editorWords(), path)
	cmd := exec.Command(args[0], args[1:]...)
	if tty != nil {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	}
	return cmd.Run()
}

// load starts req, or keeps it for when the screen's load in flight ends
// (a newer ask replaces a kept one).
func (a *app) load(req LoadReq) {
	if req.Screen == screenTail {
		if req.Params.More == 0 { // a first read: only where the cursor stops
			go func() {
				tm := time.NewTimer(tailSettle)
				defer tm.Stop()
				select {
				case <-tm.C:
					a.send(tailAskMsg{req: req})
				case <-a.ctx.Done():
				}
			}()
			return
		}
		a.fetchTail(req)
		return
	}
	if a.inflight[req.Screen] {
		r := req
		a.queued[req.Screen] = &r
		return
	}
	a.inflight[req.Screen] = true
	go func() {
		// Fetch recovers a loader's panic into its error; partial runs on
		// this goroutine and only hands the screen to the loop.
		s, err := a.m.Fetch(a.ctx, req, func(s view.Screen) {
			a.send(loadMsg{req: req, s: s, partial: true})
		})
		a.send(loadMsg{req: req, s: s, err: err})
	}()
}

// fetchTail reads a conversation preview's transcript beside the loop.
func (a *app) fetchTail(req LoadReq) {
	go func() {
		t, err := a.m.FetchTail(a.ctx, req)
		a.send(tailMsg{id: req.Params.ID, t: t, err: err})
	}()
}

// send hands msg to the loop, unless the loop is gone.
func (a *app) send(msg any) {
	select {
	case a.msgs <- msg:
	case <-a.ctx.Done():
	}
}

func (a *app) handle(msg any) error {
	switch msg := msg.(type) {
	case jobMsg:
		if a.m.JobEvent(msg.ev) {
			if a.quitting || a.m.Done() {
				return errQuit
			}
			a.changed(allScreens()) // what the command changed
		}
	case choicesMsg:
		a.m.SetProjects(msg.ids, msg.err)
	case promptMsg:
		a.m.SetPrompt(msg.seq, msg.act, msg.out, msg.code, msg.err)
	case loadMsg:
		a.loaded(msg)
	case tailAskMsg:
		if a.m.TailWanted(msg.req.Params.ID) {
			a.fetchTail(msg.req)
		}
	case tailMsg:
		if !errors.Is(msg.err, context.Canceled) {
			a.m.SetTail(msg.id, msg.t, msg.err)
		}
	case nowMsg:
		a.nowBusy[msg.kind] = false
		a.nowSeen[msg.kind] = true
		if msg.set != nil {
			msg.set(&a.in)
		}
		if a.nowAgain[msg.kind] {
			a.nowAgain[msg.kind] = false
			a.loadNow(msg.kind)
		}
		a.setNow()
	case tickMsg:
		a.ticking = false
		a.changed(msg.changed)
	case importMsg:
		a.in.Import = nil
		if !msg.done {
			p := msg.p
			a.in.Import = &p
			a.changed([]view.ScreenID{view.ScreenTasks}) // what the batch recorded
		}
		a.setNow()
	}
	return nil
}

func (a *app) loaded(msg loadMsg) {
	if errors.Is(msg.err, context.Canceled) && a.ctx.Err() != nil {
		return
	}
	id := msg.req.Screen
	a.m.Loaded(msg.req, msg.s, msg.err, a.m.o.Now())
	if id == a.start {
		a.ready = true
	}
	if msg.partial {
		return
	}
	a.inflight[id] = false
	if id == view.ScreenDoctor && msg.req.Params.Fetch && msg.err == nil {
		a.doctorRan(msg.s)
	}
	if id == view.ScreenKnowledge && !msg.req.ListOnly && msg.err == nil && msg.s.StaleCount != nil &&
		msg.s.Tab == view.TabAll && msg.req.Params.Query == "" && msg.req.Params.ID == "" {
		n := *msg.s.StaleCount // the whole root's count, from this load's check
		a.in.Stale = &n
		a.setNow()
	}
	if q := a.queued[id]; q != nil {
		delete(a.queued, id)
		a.load(*q)
	}
}

// doctorRan keeps the verdict of a doctor run of this process for the Now
// line (probes never run on a timer, so this is the only source).
func (a *app) doctorRan(s view.Screen) {
	if s.Header == nil {
		return
	}
	switch w := s.Header.State.Word; w {
	case view.VerdictOK, view.VerdictAttention, view.VerdictBroken:
		at := s.LoadedAt
		if at.IsZero() {
			at = a.m.o.Now()
		}
		crit, warn := view.DoctorCounts(s)
		a.in.Doctor = &view.DoctorVerdict{Word: w, At: at, Crit: crit, Warn: warn}
		a.setNow()
	}
}

// loadNow loads Now-line input k in a goroutine, one at a time per input
// (an ask while one is out runs once it ends).
func (a *app) loadNow(k nowKind) {
	if a.nowBusy[k] {
		a.nowAgain[k] = true
		return
	}
	a.nowBusy[k] = true
	go func() {
		var set func(*view.NowInputs)
		defer func() {
			if r := recover(); r != nil {
				set = nil // a bug in one input leaves its parts out
			}
			a.send(nowMsg{kind: k, set: set})
		}()
		set = nowLoad(a.ctx, a.src, k)
	}()
}

// nowLoad reads Now-line input k; nil when it could not be read.
func nowLoad(ctx context.Context, src view.Source, k nowKind) func(*view.NowInputs) {
	switch k {
	case nowAgents:
		if st, err := src.Agents(ctx); err == nil {
			return func(in *view.NowInputs) { in.Agents = &st }
		}
	case nowWorkspace:
		if d, err := src.Workspace(ctx); err == nil {
			return func(in *view.NowInputs) { in.Workspace = &d }
		}
	case nowTasks:
		if d, err := src.Tasks(ctx); err == nil {
			return func(in *view.NowInputs) { in.Tasks = &d }
		}
	case nowHub:
		if h, err := src.Hub(ctx, false); err == nil {
			return func(in *view.NowInputs) { in.Hub = &h }
		}
	default:
		panic(fmt.Sprintf("now input %d", k))
	}
	return nil
}

// setNow hands the strip the inputs in so far.
func (a *app) setNow() { a.m.SetInputs(a.in) }

// tick polls w in a goroutine (one at a time) with the screen on display,
// from the first frame on.
func (a *app) tick() {
	if a.w == nil || a.ticking || !a.framed {
		return
	}
	a.ticking = true
	active, detail := a.m.id(), a.m.detailOpen()
	go func() {
		var changed []view.ScreenID
		defer func() {
			_ = recover() // a failed poll changes nothing; the next one retries
			a.send(tickMsg{changed: changed})
		}()
		changed = a.w.Tick(a.ctx, active, detail)
	}()
}

// changed reloads the screen on display when its data changed (another
// screen reloads when it is entered) and the Now inputs that read it.
func (a *app) changed(ids []view.ScreenID) {
	home := false
	for _, id := range ids {
		if id == a.m.id() {
			_ = a.apply(a.m.Refresh(id)) // loads only
		}
		if id == view.ScreenWorkspaces || id == view.ScreenTasks || id == view.ScreenHome {
			home = true
		}
		switch id {
		case view.ScreenTasks:
			a.loadNow(nowAgents)
			a.loadNow(nowTasks)
		case view.ScreenWorkspaces:
			a.loadNow(nowWorkspace)
		case view.ScreenConfig:
			a.loadNow(nowHub)
		}
	}
	if home && a.m.id() == view.ScreenHome {
		_ = a.apply(a.m.Refresh(view.ScreenHome))
	}
}

// follow hands the runner's job events to the loop until the subscription
// ends (Run's stop) or the loop is gone.
func (a *app) follow(sub <-chan run.JobEvent) {
	defer func() { _ = recover() }() // a send on a loop that is gone
	for ev := range sub {
		a.send(jobMsg{ev: ev})
	}
}

// readPrompt reads the prompt act answers (its Preview) off the loop.
func (a *app) readPrompt(seq int, act view.Action) {
	go func() {
		msg := promptMsg{seq: seq, act: act}
		defer func() {
			if r := recover(); r != nil {
				msg.err = fmt.Errorf("reading the prompt failed: %v", r)
			}
			a.send(msg)
		}()
		msg.out, msg.code, msg.err = a.r.Output(a.ctx, act.Preview, 64<<10, 15*time.Second)
	}()
}

// loadChoices reads the new-task form's projects off the loop.
func (a *app) loadChoices() {
	go func() {
		var msg choicesMsg
		defer func() {
			if r := recover(); r != nil {
				msg = choicesMsg{err: fmt.Errorf("reading the projects failed: %v", r)}
			}
			a.send(msg)
		}()
		msg.ids, msg.err = NewTaskProjects(a.ctx, a.src)
	}()
}

// run runs action act as its Mode says: in the background (run), with the
// terminal handed over (handoff) or in place of the UI (exec).
func (a *app) run(act view.Action) error {
	switch act.Mode {
	case view.ModeRun:
		job, err := a.r.Start(a.ctx, act.Argv)
		if err != nil {
			a.m.Failed(act.Argv, err)
			return nil
		}
		a.m.JobStarted(job.ID, act.Argv)
	case view.ModeHandoff:
		return a.handoff(act.Argv)
	case view.ModeExec:
		a.exec(act.Argv)
	}
	return nil
}

// handoffResult is how a handoff ended: the child's exit code or why it
// did not run, and the key wait's error (the terminal went away).
type handoffResult struct {
	code   int
	err    error
	keyErr error
}

// handoff runs argv attached to the terminal (spec §6): the UI leaves the
// alternate screen, the child runs from a fresh line, "Press any key to
// return" waits for a key, and the UI comes back drawn in full with the
// exit word in the log.
//
// A Ctrl-C meanwhile is the child's (it shares the terminal's process
// group): the term layer drops SIGINT while suspended and the UI's context
// does not end on it (cli). The loop still watches the other signals: a
// terminal that went away (the popup closed) or a terminating signal, and
// the loop's context ending, give the terminal back and end the loop. Each
// of these first stops the key read and waits for it, so the termios it
// set is put back; a child still running gets the same signal, and
// SIGKILL if it is still there after childWait.
func (a *app) handoff(argv []string) error {
	a.m.Started(argv)
	if err := a.t.Suspend(); err != nil {
		a.m.Ended(-1, err)
		return nil
	}
	hctx, hcancel := context.WithCancel(a.ctx)
	defer hcancel()
	done := make(chan handoffResult, 1)
	childEnded := make(chan struct{})
	go func() {
		var res handoffResult
		ended := false
		defer func() {
			if r := recover(); r != nil {
				res = handoffResult{code: -1, err: fmt.Errorf("handoff failed: %v", r)}
			}
			if !ended {
				close(childEnded)
			}
			done <- res
		}()
		tty := a.t.TTY()
		if tty != nil {
			// Home and clear: the child starts on an empty screen, not
			// below what an earlier handoff left on the main screen.
			_, _ = tty.WriteString("\x1b[H\x1b[2J")
		}
		res.code, res.err = a.r.Handoff(argv, tty)
		ended = true
		close(childEnded)
		if res.err != nil || hctx.Err() != nil {
			return // the child never ran, or nobody waits for the key
		}
		if tty != nil {
			_, _ = tty.WriteString("\r\n" + view.PressAnyKey + " ")
		}
		res.keyErr = a.t.ReadKey(hctx)
	}()
	// leave ends the handoff for a loop that is going away: it stops the
	// key read and waits for it (unless its result is in: consumed), and
	// a child still running gets the signal sig that ends the UI, then
	// SIGKILL after childWait, so nothing goes on writing to a terminal
	// the shell has taken back. Then the terminal is given back.
	leave := func(sig syscall.Signal, consumed bool) {
		hcancel()
		select {
		case <-childEnded:
		default:
			if sig != 0 {
				_ = a.r.SignalHandoff(sig)
			}
			select {
			case <-childEnded:
			case <-time.After(childWait):
				_ = a.r.SignalHandoff(syscall.SIGKILL)
				select {
				case <-childEnded:
				case <-time.After(childWait):
				}
			}
		}
		if !consumed {
			select {
			case <-done:
			case <-time.After(handoffWait):
			}
		}
		_ = a.t.Restore()
	}
	for {
		select {
		case res := <-done:
			if res.keyErr != nil && !errors.Is(res.keyErr, context.Canceled) {
				leave(0, true) // the child ended; the terminal went away
				return &SignalError{Signal: syscall.SIGHUP}
			}
			if err := a.t.Resume(); err != nil {
				return err
			}
			a.m.Ended(res.code, res.err)
			a.changed(allScreens())
			return nil
		case ev, ok := <-a.events:
			if !ok {
				leave(syscall.SIGHUP, false)
				return &SignalError{Signal: syscall.SIGHUP}
			}
			if ev.Signal != nil {
				sig, _ := ev.Signal.(syscall.Signal)
				leave(sig, false)
				return &SignalError{Signal: ev.Signal}
			}
		case <-a.ctx.Done():
			leave(syscall.SIGTERM, false)
			return errQuit
		}
	}
}

// exec replaces the UI with argv (spec §6): the terminal is given back
// and the command runs in this process, so the popup closes. Exec returns
// only when it failed: the terminal is then taken again and the log says
// why. The terminal is suspended rather than restored for good, which is
// the same restore that Resume can undo.
func (a *app) exec(argv []string) {
	a.m.Started(argv)
	if err := a.t.Suspend(); err != nil {
		a.m.Ended(-1, err)
		return
	}
	err := a.r.Exec(argv)
	_ = a.t.Resume()
	if err != nil {
		a.m.Ended(-1, err)
	}
}
