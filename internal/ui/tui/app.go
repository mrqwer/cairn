package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/mrqwer/cairn/internal/ui/term"
	"github.com/mrqwer/cairn/internal/view"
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

// tickMsg is a poll's result: the screens whose data changed.
type tickMsg struct{ changed []view.ScreenID }

// app is the event loop's state. Only the loop goroutine touches it and
// the model; loaders, Now inputs and polls run in goroutines of their own
// and send their results back on msgs.
type app struct {
	ctx  context.Context
	t    *term.Terminal
	m    *Model
	src  view.Source
	w    *view.Watcher
	msgs chan any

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
}

// Run is the TUI's event loop on t until the user quits, a terminating
// signal arrives (the terminal is then already restored) or ctx ends. It
// handles terminal events, polls w once a second (w nil: no polling) and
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
func Run(ctx context.Context, t *term.Terminal, m *Model, src view.Source, w *view.Watcher) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // loaders still out stop
	a := &app{ctx: ctx, t: t, m: m, src: src, w: w, msgs: make(chan any, 64),
		inflight: map[view.ScreenID]bool{}, queued: map[view.ScreenID]*LoadReq{}}
	events := t.Events(ctx)
	if m.o.Start == "" && m.o.Project == "" {
		m.cur = screenIndex(view.StartScreen(ctx, src))
	}
	a.start = m.id()
	a.apply(m.Init())
	a.loadNow(nowAgents) // no tmux: records and lock files
	a.loadNow(nowHub)
	first := time.NewTimer(loadingAfter)
	defer first.Stop()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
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
				eff := m.Key(k)
				if eff.Quit {
					return nil
				}
				a.apply(eff)
			}
		case msg := <-a.msgs:
			a.handle(msg)
		case <-first.C:
			a.ready = true
		case <-a.loadingC:
			a.loadingC = nil
		case <-ticker.C:
			a.tick()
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

// apply runs what a key or a poll asks: its loads. Actions only show their
// command in U1 (Effect.Run is always nil).
func (a *app) apply(eff Effect) {
	for _, req := range eff.Loads {
		a.load(req)
	}
	if len(eff.Loads) > 0 && a.loadingC == nil {
		// Redraw when a load still out would say it is loading.
		a.loadingC = time.After(loadingAfter + 10*time.Millisecond)
	}
}

// load starts req, or keeps it for when the screen's load in flight ends
// (a newer ask replaces a kept one).
func (a *app) load(req LoadReq) {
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

// send hands msg to the loop, unless the loop is gone.
func (a *app) send(msg any) {
	select {
	case a.msgs <- msg:
	case <-a.ctx.Done():
	}
}

func (a *app) handle(msg any) {
	switch msg := msg.(type) {
	case loadMsg:
		a.loaded(msg)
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
	}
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
		a.in.Doctor = &view.DoctorVerdict{Word: w, At: at}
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

// setNow sets the Now line from the inputs in so far: as soon as it has a
// part, or once every input answered (before, "all quiet" could be false).
func (a *app) setNow() {
	n := view.NowLine(a.in, a.m.o.Now())
	all := true
	for _, seen := range a.nowSeen {
		all = all && seen
	}
	if len(n.Parts) > 0 || all {
		a.m.SetNow(n)
	}
}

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
	for _, id := range ids {
		if id == a.m.id() {
			a.apply(a.m.Refresh(id))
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
}
