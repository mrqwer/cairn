package tui

import (
	"context"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/run"
)

// Runner runs cairn as a child process (*run.Runner; tests use a fake):
// in the background (Start, followed through Subscribe and interrupted by
// Cancel), attached to the terminal (Handoff) or in place of the UI
// (Exec). SignalHandoff signals the handoff child's tree when the UI
// leaves during a handoff. It does not write the command log: the model
// does.
type Runner interface {
	Start(ctx context.Context, argv []string) (*run.Job, error)
	Cancel() error
	Subscribe() (<-chan run.JobEvent, func())
	Handoff(argv []string, tty *os.File) (int, error)
	SignalHandoff(sig syscall.Signal) error
	Exec(argv []string) error
	// Output runs a read-only command and returns its output and exit
	// code (the prompt an approve answers).
	Output(ctx context.Context, argv []string, limit int64, timeout time.Duration) ([]byte, int, error)
}

// Terminal is what the event loop needs of the terminal (*term.Terminal;
// tests use a fake): its events and size, frames, handing it over to a
// child (Suspend, TTY, ReadKey, Resume), giving it back for good (Restore)
// and Ctrl-Z (Stop).
type Terminal interface {
	Events(ctx context.Context) <-chan term.Event
	Size() (int, int, error)
	Draw(b *term.Buffer, color bool) error
	Suspend() error
	Resume() error
	Restore() error
	Stop() error
	TTY() *os.File
	ReadKey(ctx context.Context) error
}

// jobRef is the run-mode job in progress: its id and argv.
type jobRef struct {
	id     int
	argv   []string
	goQuit bool   // a go-there in a popup: success ends the UI
	picks  bool   // it acts on the triage selection: success clears it
	why    string // its last "cairn: …" line (why it refused)
}

// answers is a job answering a conversation from home (cairn agent
// approve|deny|send): a failure says the CLI's reason, not an exit word.
func (j *jobRef) answers() bool {
	return len(j.argv) > 1 && j.argv[0] == "agent" && (j.argv[1] == "approve" || j.argv[1] == "deny" || j.argv[1] == "send")
}

// commandOf is the command line of argv as the footer shows it.
func commandOf(argv []string) string { return strings.TrimPrefix(run.CommandLine(argv), "$ ") }

// terminalOnly are the commands that ask on a terminal (a finish, a
// task's setup approval): the TUI only ever hands the terminal
// to them, whatever mode a screen gave.
var terminalOnly = [][]string{{"task", "finish"}, {"task", "new"}}

func isTerminalOnly(argv []string) bool {
	for _, p := range terminalOnly {
		if len(argv) >= len(p) && slices.Equal(argv[:len(p)], p) {
			return true
		}
	}
	return false
}

// refused reports an argv a UI never runs: apply --prune, --force (work
// that would be lost) and sudo. Free text after "--" is not a flag. The
// one --force run is a project stop's, answered with Shift+Y after its
// plan named the unsaved work (setStopPrompt).
func refused(argv []string) bool {
	stop := len(argv) > 1 && argv[0] == "project" && argv[1] == "stop"
	for _, a := range argv {
		if a == "--force" && stop {
			continue
		}
		switch a {
		case "--":
			return false
		case "--prune", "--force", "sudo":
			return true
		}
	}
	return false
}

// Running reports whether a run-mode job is in progress.
func (m *Model) Running() bool { return m.job != nil }

// runAction is an enabled action key with a runner: refused while a job
// runs, completed by a form (new task, finish) or handed to the loop.
func (m *Model) runAction(a view.Action) Effect {
	if m.job != nil {
		m.footer, m.warn = view.Busy(commandOf(m.job.argv)), true
		return Effect{}
	}
	if m.boardForm(a) {
		return Effect{}
	}
	switch a.ID {
	case view.ActionNewTask:
		return m.openNewTask(a)
	case view.ActionFinish:
		m.openFinish(a)
		return Effect{}
	case view.ActionSwitch:
		m.openSwitch(a)
		return Effect{}
	case view.ActionRename:
		m.openRename(a)
		return Effect{}
	case view.ActionMove:
		if !slices.ContainsFunc(a.Argv, func(s string) bool { return strings.HasPrefix(s, "--project=") }) {
			m.openMove(a)
			return Effect{}
		}
	case view.ActionWindowAdd, view.ActionWindowRm, view.ActionWindowRename, view.ActionProjectRename:
		if needsForm(a) {
			m.openControlForm(a)
			return Effect{}
		}
	case view.ActionAddProject:
		m.form = &form{title: a.Label, act: a, arg: true, fields: []field{{label: view.FieldProjectID, text: true}}}
		m.mode = modeForm
		return Effect{}
	}
	return m.dispatch(a)
}

// dispatch is the Effect that runs a as the TUI does (spec §6): show only
// shows it; read and run run in the background, unless the command asks
// on a terminal, which always gets it (handoff); handoff and exec as they
// are. Refused argvs never run.
func (m *Model) dispatch(a view.Action) Effect {
	if refused(a.Argv) {
		m.footer, m.warn = commandOf(a.Argv)+": "+view.Refused, true
		return Effect{}
	}
	switch a.Mode {
	case view.ModeRead, view.ModeRun:
		a.Mode = view.ModeRun
		if isTerminalOnly(a.Argv) {
			a.Mode = view.ModeHandoff
		}
	case view.ModeHandoff, view.ModeExec:
	default:
		m.show(a.Command())
		return Effect{}
	}
	// What runs passes the revisions the screen showed (--expect-rev).
	a.Argv, a.Rev = a.RunArgv(), nil
	// The selection goes once the command acting on it succeeded.
	m.pickRun = m.triage() && len(m.picked) > 0 && a.ID != view.ActionResume
	return Effect{Run: &a}
}

// JobStarted is a run-mode job the loop started: the log gets its
// command and the footer says it runs.
func (m *Model) JobStarted(id int, argv []string) {
	m.job = &jobRef{id: id, argv: append([]string(nil), argv...), goQuit: m.goQuit, picks: m.pickRun}
	m.goQuit, m.pickRun = false, false
	m.note(run.CommandLine(argv))
}

// JobEvent is a line or the end of a job (from Runner.Subscribe). Events
// of another job are dropped. It reports whether the job ended: the
// screens then reload.
func (m *Model) JobEvent(ev run.JobEvent) bool {
	if m.job == nil || ev.Job != m.job.id {
		return false
	}
	if !ev.Done {
		m.note(ev.Line) // sanitised and redacted by the runner
		if strings.HasPrefix(ev.Line, "cairn:") {
			m.job.why = ev.Line
		}
		return false
	}
	switch {
	case ev.Code != 0 && m.job.answers():
		// Refused (exit 3: the prompt or state changed) or failed: why,
		// and the screens reload (true below) to show where it stands.
		m.note(run.ExitLine(ev.Code))
		m.footer, m.warn = ui.SafeLine(view.CLIReason([]byte(m.job.why), view.PromptGone)), true
	case ev.Code == run.ExitChanged && run.ExpectsRev(m.job.argv):
		// Changed elsewhere: nothing was written; the screens reload
		// (true below) so the user reviews the new state and retries.
		m.note(run.ChangedLine)
		m.footer, m.warn = view.ChangedElsewhere, true
	default:
		m.note(run.ExitLine(ev.Code))
	}
	m.done = m.done || (m.job.goQuit && ev.Code == 0)
	if m.job.picks && ev.Code == 0 {
		clear(m.picked)
	}
	m.job = nil
	if m.mode == modeQuit {
		m.mode = modeNormal
	}
	return true
}

// Started logs the command a handoff or exec is about to run.
func (m *Model) Started(argv []string) { m.note(run.CommandLine(argv)) }

// Ended logs how a handoff (or a failed exec, or a job that could not
// start) ended: the exit word, or the error, which the footer shows too.
func (m *Model) Ended(code int, err error) {
	if err != nil {
		msg := view.Safe(err.Error())
		m.note(msg)
		m.footer, m.warn = msg, true
		return
	}
	m.note(run.ExitLine(code))
}

// Failed is an action that could not start: its command and why.
func (m *Model) Failed(argv []string, err error) {
	m.goQuit, m.pickRun = false, false // a later job must not inherit them
	m.Started(argv)
	m.Ended(-1, err)
}

// quitKey answers "Stop it and quit? [y/N]": y stops the job and quits
// once it ended, anything else goes back.
func (m *Model) quitKey(k term.Key) Effect {
	m.mode = modeNormal
	if k.Code == term.KeyRune && (k.Rune == 'y' || k.Rune == 'Y') && m.job != nil {
		return Effect{Cancel: true, StopQuit: true}
	}
	return Effect{}
}

// quit is q: with a job running it asks first (spec §7).
func (m *Model) quit() Effect {
	if m.job != nil {
		m.mode = modeQuit
		return Effect{}
	}
	return Effect{Quit: true}
}

// ctrlC is Ctrl-C: it stops a running job after its step, else quits.
func (m *Model) ctrlC() Effect {
	if m.job != nil {
		if m.mode == modeQuit {
			m.mode = modeNormal
		}
		return Effect{Cancel: true}
	}
	return Effect{Quit: true}
}

// busyFooter is the footer's text while a job runs or q asks about it ("" when neither).
func (m *Model) busyFooter() (string, bool) {
	switch {
	case m.mode == modeQuit && m.job != nil:
		return view.QuitAsk(commandOf(m.job.argv)), true
	case m.job != nil:
		return view.Running(commandOf(m.job.argv)), false
	}
	return "", false
}

// NewTaskProjects are the projects a new task can be started in (the
// active ones), read for the new-task form off the loop.
func NewTaskProjects(ctx context.Context, src view.Source) ([]string, error) {
	d, err := src.Workspace(ctx)
	if err != nil {
		return nil, err
	}
	return view.NewTaskProjects(d), nil
}

// safeTitle is typed or pasted text as a title or filter piece: escapes and controls
// dropped, a space kept.
func safeTitle(s string) string {
	if s == " " {
		return s
	}
	return ui.SafeText(strings.ReplaceAll(strings.ReplaceAll(s, "\n", " "), "\t", " "))
}

// note adds a line to the command log and shows it as the toast.
func (m *Model) note(l string) {
	m.log.Add(l)
	m.toast, m.toastAt = l, m.o.Now()
}
