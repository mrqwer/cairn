package view

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/workspace/layout"
)

// Tone is the colour class of a state: the prototype's pill classes.
type Tone string

// Tones.
const (
	ToneOK   Tone = "ok"
	ToneWarn Tone = "warn"
	ToneCrit Tone = "crit"
	ToneInfo Tone = "info"
	ToneIdle Tone = "idle"
)

// State is a state word as the CLI prints it, with its tone.
type State struct {
	Word string
	Tone Tone
}

// Pill is a small labelled state next to a row (a tool, a risk mark).
type Pill struct {
	Label string
	State State
}

// Mode is how a surface runs an action (spec §6).
type Mode string

// Modes.
const (
	ModeRead    Mode = "read"
	ModeRun     Mode = "run"
	ModeHandoff Mode = "handoff"
	ModeExec    Mode = "exec"
	ModeConfirm Mode = "confirm"
	ModeShow    Mode = "show"
)

// Action is one cairn command a screen offers. Argv is the cairn arguments
// (["apply","api"]); Mode is how the TUI runs it and Web how the web does;
// Preview is the argv of the read command whose JSON a web confirmation
// shows (nil = none); Disabled, when set, is the reason shown instead of
// running (on every surface), WebDisabled the same on the web only (what
// the CLI reserves for a terminal). Yes marks a command that takes --yes,
// which a web confirmation adds (WebArgv).
type Action struct {
	ID, Label, Key string
	Argv           []string
	Mode           Mode
	Web            Mode
	Preview        []string
	NotUndoable    bool
	Disabled       string
	WebDisabled    string
	Yes            bool
	// Rev holds the revisions of the items the action changes, as the
	// screen showed them (one per item, in argv order): RunArgv passes
	// them with --expect-rev, so a change made elsewhere since is a
	// conflict (exit 3), not a lost write (spec §5). Command, the line a
	// UI shows, leaves them out.
	Rev []string
	// Value is what the action's form starts with (switch account: the
	// account routing suggests, spec v3 §8.6); never part of Argv.
	Value string
}

// Command is the exact command line the action runs, as every surface
// shows it.
func (a Action) Command() string { return "cairn " + QuoteArgv(a.Argv) }

// WebArgv is the argv the web runs after its confirmation: RunArgv, with
// --yes when the command takes it (before a "--" that ends the flags). It
// is nil when the web does not run the action (its mode is not confirm, or
// it is disabled).
func (a Action) WebArgv() []string {
	if a.Web != ModeConfirm || a.Disabled != "" || a.WebDisabled != "" {
		return nil
	}
	if !a.Yes {
		return a.RunArgv()
	}
	return beforeDashes(a.RunArgv(), "--yes")
}

// RunArgv is the argv a UI runs: Argv with --expect-rev=<Rev> (when it
// has revisions) right after the command's first two words, or before
// a "--" that comes sooner: before the ids and a mark's marker, which
// come after the flags (agent mark takes no flag after its ids).
func (a Action) RunArgv() []string {
	argv := append([]string(nil), a.Argv...)
	if len(a.Rev) == 0 {
		return argv
	}
	at := min(2, len(argv))
	if i := slices.Index(argv, "--"); i >= 0 && i < at {
		at = i
	}
	return slices.Insert(argv, at, "--expect-rev="+strings.Join(a.Rev, ","))
}

// withRev is a with the revisions revs of its items; none when one is
// unknown ("").
func withRev(a Action, revs ...string) Action {
	if len(revs) == 0 || slices.Contains(revs, "") {
		return a
	}
	a.Rev = revs
	return a
}

// beforeDashes is argv with flag added at the end, or before a "--" that
// ends the flags.
func beforeDashes(argv []string, flag string) []string {
	for i, arg := range argv {
		if arg == "--" {
			return append(append(append([]string(nil), argv[:i]...), flag), argv[i:]...)
		}
	}
	return append(append([]string(nil), argv...), flag)
}

// withArg is words followed by arg, which can never be read as a flag: an
// arg starting with "-" comes after "--" (cobra ends the flags there).
func withArg(words []string, arg string) []string {
	out := append([]string(nil), words...)
	if strings.HasPrefix(arg, "-") {
		out = append(out, "--")
	}
	return append(out, arg)
}

// argThen is words, arg and flags, with arg never read as a flag: one
// starting with "-" goes last, after the flags and "--".
func argThen(words []string, arg string, flags ...string) []string {
	if strings.HasPrefix(arg, "-") {
		return withArg(append(append([]string(nil), words...), flags...), arg)
	}
	return append(append(append([]string(nil), words...), arg), flags...)
}

// WithArg is a with the value a form asked for (a new name) as its last
// argument; a value starting with "-" goes after "--" (moved before the
// last word of the argv when there is none yet), so it is never a flag.
func (a Action) WithArg(v string) Action {
	argv := append([]string(nil), a.Argv...)
	if strings.HasPrefix(v, "-") && !slices.Contains(argv, "--") && len(argv) > 0 {
		argv = append(append(argv[:len(argv)-1:len(argv)-1], "--"), a.Argv[len(a.Argv)-1])
	}
	a.Argv = append(argv, v)
	return a
}

// WithFlag is a with flag (a choice made in a form, such as the finish
// mode --merge) added to its argv and, before the preview's own flags, to
// its preview.
func (a Action) WithFlag(flag string) Action {
	a.Argv = beforeDashes(a.Argv, flag)
	if slices.Contains(a.Preview, "--") {
		a.Preview = beforeDashes(a.Preview, flag)
	} else if a.Preview != nil {
		n := len(a.Preview)
		for n > 0 && strings.HasPrefix(a.Preview[n-1], "--") {
			n--
		}
		p := append(append([]string(nil), a.Preview[:n]...), flag)
		a.Preview = append(p, a.Preview[n:]...)
	}
	return a
}

// ScreenID names a screen.
type ScreenID string

// Screens, in nav order.
const (
	ScreenWorkspaces ScreenID = "workspaces"
	ScreenTasks      ScreenID = "tasks"
	ScreenKnowledge  ScreenID = "knowledge"
	ScreenConfig     ScreenID = "config"
	ScreenHost       ScreenID = "host"
	ScreenHistory    ScreenID = "history"
	ScreenDoctor     ScreenID = "doctor"
	ScreenSettings   ScreenID = "settings"
)

// Screens is every screen in nav order (the TUI keys 1–8).
var Screens = []ScreenID{ScreenWorkspaces, ScreenTasks, ScreenKnowledge, ScreenConfig,
	ScreenHost, ScreenHistory, ScreenDoctor, ScreenSettings}

// Module is the optional module a screen belongs to ("" core).
func (id ScreenID) Module() string {
	switch id {
	case ScreenHost:
		return "host"
	case ScreenKnowledge:
		return "knowledge"
	case ScreenConfig:
		return "hub"
	}
	return ""
}

// Title is the screen's name in the nav.
func (id ScreenID) Title() string {
	switch id {
	case ScreenHome:
		return "Home"
	case ScreenTriage:
		return "Triage"
	case ScreenWorkspaces:
		return "Workspaces"
	case ScreenTasks:
		return "Tasks"
	case ScreenKnowledge:
		return "Knowledge"
	case ScreenConfig:
		return "Agent config"
	case ScreenHost:
		return "Host"
	case ScreenHistory:
		return "History"
	case ScreenDoctor:
		return "Doctor"
	case ScreenSettings:
		return "Settings"
	}
	return ui.SafeLine(string(id))
}

// ParseScreen is the screen named s (its id, any case).
func ParseScreen(s string) (ScreenID, error) {
	for _, id := range append([]ScreenID{ScreenHome, ScreenTriage}, Screens...) {
		if strings.EqualFold(s, string(id)) {
			return id, nil
		}
	}
	names := make([]string, len(Screens))
	for i, id := range Screens {
		names[i] = string(id)
	}
	return "", fmt.Errorf("unknown screen %q; one of: %s", ui.SafeLine(s), strings.Join(names, ", "))
}

// Params select what a screen shows: a tab, a detail (ID), an in-memory
// filter, a search query, how many pages (More) and whether to run the
// on-demand loads (Fetch: usage, doctor).
type Params struct {
	Tab, ID, Filter, Query string
	More                   int
	Fetch                  bool
}

// Row is one line of a list.
type Row struct {
	// Glyph, when set, marks the state cell in place of the dot (the
	// conversation glyphs of home: ● waiting, ◐ working, ○ stopped …).
	Glyph   string
	ID      string
	Cells   []string
	State   State
	Pills   []Pill
	Sub     string
	Actions []Action
}

// Field is one label and value of a detail.
type Field struct{ Label, Value string }

// Section is a block of a detail: lines of text (Code: shown as a code
// block), pills, and an optional banner state above it. Layout, when set,
// is a window's split tree that a surface may draw as boxes in place of
// the lines.
type Section struct {
	Title  string
	Lines  []string
	Code   bool
	Pills  []Pill
	Banner *State
	Layout *PaneLayout
}

// PaneBox is one pane of a window: its title, command, live state and
// restart policy.
type PaneBox struct {
	Title, Run string
	State      State
	Restart    string
}

// Line is the pane as one line of text.
func (b PaneBox) Line() string {
	return b.Title + "  " + b.Run + "  " + b.State.Word + " · " + b.RestartText()
}

// RestartText is the pane's restart policy as a box shows it.
func (b PaneBox) RestartText() string { return "restart " + b.Restart }

// PaneLayout is a window's split tree (leaf n is Panes[n-1]).
type PaneLayout struct {
	Tree  *layout.Node
	Panes []PaneBox
}

// Detail is the selected item of a screen.
type Detail struct {
	Title    string
	Fields   []Field
	Sections []Section
	Actions  []Action
}

// Panel is a secondary list under the main one.
type Panel struct {
	Title string
	Rows  []Row
}

// Problem is a load error or warning, with the command that fixes it.
// Crit problems show the error pill.
type Problem struct {
	Msg, Fix string
	Crit     bool
}

// Screen is everything a surface draws for one screen: it computes no
// state, count or sentence of its own. Actions are the screen's own (not a
// row's): cairn up, a new task.
type Screen struct {
	ID       ScreenID
	Title    string
	Subtitle string
	Tabs     []string
	Tab      string
	Columns  []string
	Rows     []Row
	Panels   []Panel
	Detail   *Detail
	Problems []Problem
	Empty    string
	Header   *Pill
	More     bool
	Actions  []Action
	LoadedAt time.Time
	// StaleCount is, on Knowledge, how many notes of the tab the staleness
	// check found stale; nil when the check did not run. The Now line
	// takes it from here, so staleness runs only when Knowledge loads.
	StaleCount *int
	// Home is the home view's data (ScreenHome only).
	Home *Home
	// Triage is the triage view's data (ScreenTriage only).
	Triage *Triage
}

// Load builds screen id from src. A source error becomes a screen with a
// crit problem, never a Go error, except for context cancellation (and an
// unknown screen).
func Load(ctx context.Context, src Source, id ScreenID, p Params) (Screen, error) {
	if err := ctx.Err(); err != nil {
		return Screen{}, err
	}
	var (
		s   Screen
		err error
	)
	switch id {
	case ScreenHome:
		s, err = homeScreen(ctx, src, p)
	case ScreenTriage:
		s, err = triageScreen(ctx, src, p)
	case ScreenWorkspaces:
		s, err = workspacesScreen(ctx, src, p)
	case ScreenTasks:
		s, err = tasksScreen(ctx, src, p)
	case ScreenKnowledge:
		s, err = knowledgeScreen(ctx, src, p)
	case ScreenConfig:
		s, err = configScreen(ctx, src, p)
	case ScreenHost:
		s, err = hostScreen(ctx, src, p)
	case ScreenHistory:
		s, err = historyScreen(ctx, src, p)
	case ScreenDoctor:
		s, err = doctorScreen(ctx, src, p)
	case ScreenSettings:
		s, err = settingsScreen(ctx, src, p)
	default:
		return Screen{}, fmt.Errorf("screen %s has no builder", ui.SafeLine(string(id)))
	}
	if err != nil {
		return Screen{}, err
	}
	s.Rows = filterRows(s.Rows, p.Filter)
	return s, nil
}

// cancelled reports a context error: the one kind of error Load returns.
func cancelled(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// failed is s with the load error err as its crit problem (fix: fix), or
// err itself when the context ended.
func failed(s Screen, err error, fix string) (Screen, error) {
	if cancelled(err) {
		return Screen{}, err
	}
	s.Problems = append(s.Problems, Problem{Msg: Safe(err.Error()), Fix: fix, Crit: true})
	return s, nil
}

// filterRows keeps the rows whose id, cells or sub line contain f (any
// case); "" keeps all.
func filterRows(rows []Row, f string) []Row {
	f = strings.ToLower(strings.TrimSpace(f))
	if f == "" {
		return rows
	}
	var out []Row
	for _, r := range rows {
		hay := strings.ToLower(r.ID + "\x00" + strings.Join(r.Cells, "\x00") + "\x00" + r.Sub)
		if strings.Contains(hay, f) {
			out = append(out, r)
		}
	}
	return out
}
