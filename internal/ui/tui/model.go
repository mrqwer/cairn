// Package tui is cairn's terminal UI: a model of the home view and the
// admin screens that takes keys and loaded screens and draws frames into
// a term.Buffer. It
// holds layout only; every word it shows comes from internal/view. The
// model never reads the source itself: Key and Init return the loads to
// run (Effect.Loads), the event loop runs them beside it (Fetch) and hands
// the results back (Loaded), so a slow load never holds up a key.
package tui

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/mrqwer/cairn/internal/modules"
	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/view/run"
)

// Options are how the UI opens: on Start (empty: the home view), the Workspaces detail of Project, in colour or not, with
// Server named in the header when it is not the default tmux server, on
// the clock Now (default time.Now).
//
// Runner runs the actions (U2); nil keeps U1's behaviour, where an action
// key only shows its command. Tools are the agent tools a new task can
// start (the adapter names), the first one the default unless "claude"
// is there.
type Options struct {
	Start   view.ScreenID
	Project string
	Color   bool
	Server  string
	Now     func() time.Time
	Runner  Runner
	Tools   []string
	// Popup: the UI runs inside a tmux client (a popup or a pane), so a
	// conversation's resume or start switches the client; the UI then
	// ends once it succeeded, as Enter on a project does.
	Popup bool
	// NoTmux: the UI runs outside tmux, so Enter on a conversation ends
	// it and runs the resume in this terminal (view.ResumeHereAction).
	NoTmux bool
	// Pick opens home in filter mode (cairn ui --pick, cairn open): typed
	// letters filter until Esc.
	Pick bool
	// Edit opens path in the user's editor with the terminal handed over
	// (N: the DevLog note); nil is the $VISUAL / $EDITOR of the process.
	Edit func(path string, tty *os.File) error
	// Modules are the optional modules: the palette leaves out the
	// entries of those that are off. nil shows every module.
	Modules modules.Set
	// Import, when set, runs once in the background from the start: the
	// auto-import of transcripts not yet recorded (spec v3 §9.2). It calls
	// progress after each batch it recorded; the strip shows it and home
	// reloads.
	Import func(ctx context.Context, progress func(view.ImportProgress)) error
}

// LoadReq is one screen load the event loop runs: view.Load of Screen
// with Params (see Fetch).
//
// ListOnly is a poll's reload of Knowledge: the notes list without the
// staleness check, which runs only on entry and r; Loaded keeps the check
// pills of the last check.
type LoadReq struct {
	Screen   view.ScreenID
	Params   view.Params
	ListOnly bool
}

// Effect is what a key asks of the event loop: quit, run loads, or run an
// action. Without a Runner Run is always nil: action keys only show their
// command.
//
// Run's Mode is how the TUI runs it: run (in the background), handoff or
// exec. Cancel interrupts the running job (Ctrl-C: it stops after this
// step); StopQuit then quits once it ended (or after 30 s). Choices asks
// for the projects of the new-task form (SetProjects).
type Effect struct {
	Quit     bool
	Edit     string // a file to open in the editor (the terminal handed over)
	Loads    []LoadReq
	Run      *view.Action
	Cancel   bool
	StopQuit bool
	Choices  bool
	// Prompt asks the loop to read the permission prompt an approve or
	// deny answers (its Preview, cairn agent approve|deny <id> --json),
	// then hand it to SetPrompt with PromptSeq.
	Prompt    *view.Action
	PromptSeq int
	// Seen marks a conversation read (Needs you) off the loop.
	Seen string
}

// loadingAfter is how long a screen without data waits before it says it
// is loading (spec §5.7).
const loadingAfter = 150 * time.Millisecond

// logSize bounds the command log (spec §9).
const logSize = 200

// extrasEvery is how often the home view rereads git and the DevLog while
// it is shown (they are also read on entry and on Ctrl-L).
const extrasEvery = 15 * time.Second

// toastFor is how long a log line stays in the footer.
const toastFor = 4 * time.Second

// pane is one screen's state: what is asked (p), the last good data (s,
// for the params dataP, loaded at), whether a load is out (since when),
// the selection and scroll, the in-memory filter and the detail.
type pane struct {
	p       view.Params
	s       *view.Screen
	dataP   view.Params
	at      time.Time
	asOf    bool // a refresh failed: s is as of at
	pending bool
	since   time.Time
	sel     int
	top     int
	filter  string
	detail  bool
	dtop    int
	tabs    []string  // the screen's tabs as last loaded
	toml    bool      // a project detail shows its TOML, not its layout
	staleAt time.Time // Knowledge: pills kept from the check at this time (zero: fresh)
}

// inputMode is what keys go to: the screen, the filter line or help.
type inputMode int

const (
	modeNormal inputMode = iota
	modeFilter
	modeHelp
	modeQuit    // q while a job runs: stop it and quit?
	modeForm    // a form completes an action
	modePalette // : or Ctrl-P: the command palette
	modeConfirm // y/N before an action runs
)

// Model is the terminal UI's state. It is not safe for concurrent use: the
// event loop owns it, and only Fetch may run beside it.
type Model struct {
	src     view.Source
	o       Options
	cur     view.ScreenID
	panes   map[view.ScreenID]*pane
	nowIn   view.NowInputs
	log     *run.Log
	job     *jobRef // the run-mode job in progress
	form    *form
	logOn   bool
	mode    inputMode
	input   string
	footer  string // a message replacing the keys until the next key
	warn    bool   // footer is a reason an action cannot run
	touched bool   // a key was pressed: StartAt no longer moves
	listH   int    // rows of the list in the last frame (for paging)
	detH    int    // rows of the detail in the last frame
	htop    int    // help scroll
	split   bool   // the last frame drew the detail beside the list

	prefix     rune            // g or n typed: the next key completes it
	preview    int             // 0: by width (on from 120 columns), 1 on, -1 off
	wide       bool            // the last frame was at least 120 columns
	expanded   map[string]bool // home projects shown as a tree
	tails      map[string]*view.TailJSON
	tailErr    map[string]string
	tailStamp  map[string]string // the transcript's stamp when its tail was read
	tailBusy   map[string]bool   // a check of the transcript is out
	tailAt     time.Time         // when the selected transcript was last checked
	confirmObj string            // what the y/N question names
	confirmAt  time.Time         // when a prompt's y/N opened: keys typed ahead are dropped
	promptSeq  int               // the latest prompt read asked for
	promptConv string            // the conversation it reads
	promptBusy map[string]bool   // conversations whose prompt read is out
	keyAt      time.Time         // the last key, and the gap before it
	keyGap     time.Duration
	seenID     string // the conversation (id@At) the preview shows, since seenSince
	seenSince  time.Time
	seenDone   string     // the last one (id@At) marked read
	goQuit     bool       // the next job is a go-there: a success ends the UI (Popup)
	done       bool       // a go-there job succeeded: the loop ends
	pal        []palEntry // the palette's entries while it is open
	psel       int
	confirm    *view.Action // the action y runs
	toast      string
	toastAt    time.Time
	esc        bool                     // Esc cleared the filter: a second one closes
	extrasAt   time.Time                // when the home's extras were last read
	picked     map[string]view.HomeConv // triage: the selected conversations (Space)
	pickRun    bool                     // the next job acts on the triage selection: success clears it
	th         theme
}

// New is a model over src opening as o says.
func New(src view.Source, o Options) *Model {
	if o.Now == nil {
		o.Now = time.Now
	}
	m := &Model{src: src, o: o, panes: map[view.ScreenID]*pane{}, log: run.NewLog(logSize), listH: 10, detH: 10,
		expanded: map[string]bool{}, tails: map[string]*view.TailJSON{}, tailErr: map[string]string{},
		tailStamp: map[string]string{}, tailBusy: map[string]bool{}, promptBusy: map[string]bool{}, picked: map[string]view.HomeConv{}}
	m.th = newTheme(o.Color)
	m.cur = o.Start
	if _, err := view.ParseScreen(string(m.cur)); err != nil || m.cur == "" {
		m.cur = view.ScreenHome
	}
	for _, id := range allScreens() {
		m.panes[id] = &pane{p: entryParams(id, "")}
	}
	if o.Pick && m.cur == view.ScreenHome {
		m.mode = modeFilter
	}
	if o.Project != "" {
		p := m.panes[view.ScreenWorkspaces]
		p.p.ID, p.detail = o.Project, true
	}
	return m
}

// allScreens are the home view and the admin screens.
func allScreens() []view.ScreenID {
	return append([]view.ScreenID{view.ScreenHome, view.ScreenTriage}, view.Screens...)
}

// fetchOnEntry reports the screens whose on-demand load runs on entry:
// Doctor (the probes), Host (its plan and checks), spec §5.6, and the
// home's extras (git, DevLog).
func fetchOnEntry(id view.ScreenID) bool {
	return id == view.ScreenDoctor || id == view.ScreenHost || id == view.ScreenHome
}

// onDemand reports whether r on screen id (tab) runs an on-demand load.
func onDemand(id view.ScreenID, tab string) bool {
	return fetchOnEntry(id) || (id == view.ScreenTasks && tab == view.TabUsage)
}

// entryParams are the params of screen id when it is entered.
func entryParams(id view.ScreenID, tab string) view.Params {
	return view.Params{Tab: tab, Fetch: fetchOnEntry(id)}
}

// id is the current screen.
func (m *Model) id() view.ScreenID { return m.cur }

// pane is the current screen's state.
func (m *Model) pane() *pane { return m.panes[m.id()] }

// Init is the first load: the start screen's.
func (m *Model) Init() Effect { return m.reload(m.id()) }

// StartAt moves to id unless the user already pressed a key.
func (m *Model) StartAt(id view.ScreenID) Effect {
	if m.touched || id == m.id() {
		return Effect{}
	}
	return m.enter(id)
}

// SetInputs sets what the strip shows besides the home's own counts: the
// agents, the workspace, the doctor verdict of this process.
func (m *Model) SetInputs(in view.NowInputs) { m.nowIn = in }

// LogLines are the command log's lines, oldest first.
func (m *Model) LogLines() []string { return m.log.Lines() }

// Refresh is a poller's reload of screen id: nothing when the screen was
// never opened, a load is out, or its data came from an on-demand load
// (probes and usage never run on a timer).
func (m *Model) Refresh(id view.ScreenID) Effect {
	p, ok := m.panes[id]
	if ok && id == view.ScreenHome && !p.pending {
		p.p.Fetch = false // the extras come on their own clock (Poll)
	}
	if !ok || p.pending || p.p.Fetch || (p.s == nil && p.since.IsZero()) {
		return Effect{}
	}
	eff := m.reload(id)
	if id == view.ScreenKnowledge && p.s != nil {
		eff.Loads[0].ListOnly = true
	}
	return eff
}

// reload asks for screen id with its current params.
func (m *Model) reload(id view.ScreenID) Effect {
	p := m.panes[id]
	p.pending = true
	p.since = m.o.Now()
	return Effect{Loads: []LoadReq{{Screen: id, Params: p.p}}}
}

// Poll is the event loop's once-a-second check: on the home view it
// rereads git and the DevLog every extrasEvery and checks the previewed
// transcript every tailEvery, and it drops a toast that has been shown
// long enough.
func (m *Model) Poll() Effect {
	if m.toast != "" && m.o.Now().Sub(m.toastAt) >= toastFor {
		m.toast = ""
	}
	// A preview whose transcript was never asked for (the list loaded
	// under the cursor, no key moved it) asks now.
	eff := Effect{Loads: append(m.tailCheck(), m.tailReq()...), Seen: m.dwell()}
	p := m.panes[view.ScreenHome]
	if m.id() != view.ScreenHome || p.pending || p.s == nil || m.o.Now().Sub(m.extrasAt) < extrasEvery {
		return eff
	}
	p.p.Fetch = true
	e := m.reload(view.ScreenHome)
	e.Loads, e.Seen = append(e.Loads, eff.Loads...), eff.Seen
	return e
}

// Done reports that a go-there job succeeded in a popup: the UI ends.
func (m *Model) Done() bool { return m.done }

// enter moves to screen id and loads it (on entry the on-demand loads run).
func (m *Model) enter(id view.ScreenID) Effect {
	if _, ok := m.panes[id]; !ok {
		id = view.ScreenHome
	}
	if id == view.ScreenTriage && m.id() != id {
		// The current project (of the selection left) gets a tab of its own.
		hp, _ := m.selProject()
		if tp := m.panes[id]; tp.p.ID != hp.ID {
			tp.p.ID, tp.p.Tab, tp.s, tp.sel, tp.top = hp.ID, "", nil, 0, 0
		}
	}
	m.cur = id
	p := m.pane()
	p.p.Fetch = fetchOnEntry(m.id())
	return m.reload(m.id())
}

// Loaded hands back the result of req, finished at at. A result for params
// no longer asked is dropped. A refresh that failed (a Go error, or a
// screen that only says it could not load) keeps the data it had, marked
// as of when it was loaded, with the new problems above it.
func (m *Model) Loaded(req LoadReq, s view.Screen, err error, at time.Time) {
	p, ok := m.panes[req.Screen]
	if !ok || req.Params != p.p {
		return
	}
	p.pending = false
	if !s.LoadedAt.IsZero() {
		at = s.LoadedAt
	}
	if err != nil { // the first line: a panic's stack stays off the frame
		msg, _, _ := strings.Cut(err.Error(), "\n")
		s = view.Screen{ID: req.Screen, Title: req.Screen.Title(),
			Problems: []view.Problem{{Msg: msg, Crit: true}}}
	}
	if p.s != nil && failedLoad(s) && p.dataP.Tab == req.Params.Tab && p.dataP.Query == req.Params.Query {
		old := *p.s
		old.Problems = s.Problems
		p.s, p.asOf = &old, true
		return
	}
	if req.ListOnly {
		s = m.keepStale(p, s)
	} else if req.Screen == view.ScreenKnowledge {
		p.staleAt = time.Time{}
	}
	if s.Home != nil && req.Params.Fetch {
		m.extrasAt = at
	}
	if s.Home != nil && p.s != nil {
		h := s.Home.KeepExtras(p.s.Home)
		s.Home = &h
	}
	selID := ""
	if items := m.items(p); p.sel < len(items) {
		selID = items[p.sel].ID
	}
	var homeK *homeKey
	if req.Screen == view.ScreenHome {
		if it, ok := m.homeSel(); ok {
			k := m.keyOf(it)
			homeK = &k
		}
	}
	p.s, p.dataP, p.at, p.asOf = &s, req.Params, at, false
	if req.Screen == view.ScreenHome {
		if homeK != nil {
			m.homeSelect(*homeK)
		}
		return
	}
	if len(s.Tabs) > 0 && req.Screen != view.ScreenWorkspaces {
		p.tabs = s.Tabs
	}
	items := m.items(p)
	p.sel = min(p.sel, max(len(items)-1, 0))
	for i, r := range items {
		if r.ID == selID {
			p.sel = i
		}
	}
}

// failedLoad reports a screen that only says it could not load: a crit
// problem and nothing else.
func failedLoad(s view.Screen) bool {
	if len(s.Rows) > 0 || s.Detail != nil || len(s.Panels) > 0 {
		return false
	}
	for _, pr := range s.Problems {
		if pr.Crit {
			return true
		}
	}
	return false
}

// keepStale is s, a list-only Knowledge load, with the check pills, keys
// and count of the last check (the previous data's rows, by note); the
// pane remembers when that check ran.
func (m *Model) keepStale(p *pane, s view.Screen) view.Screen {
	if p.s == nil {
		return s
	}
	if p.staleAt.IsZero() {
		p.staleAt = p.at
	}
	prev := map[string]view.Row{}
	for _, r := range p.s.Rows {
		prev[r.ID] = r
	}
	rows := make([]view.Row, len(s.Rows))
	for i, r := range s.Rows {
		if old, ok := prev[r.ID]; ok {
			r.Pills, r.Actions = old.Pills, old.Actions
		}
		rows[i] = r
	}
	s.Rows, s.StaleCount = rows, p.s.StaleCount
	return s
}
