package tui

import (
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/ui/term"
	"github.com/mrqwer/cairn/v4/internal/view"
)

// field is one line of a form: free text (the title) or a choice.
type field struct {
	label   string
	text    bool
	value   string
	choices []string
	sel     int
}

func (f *field) choice() string {
	if f.sel < len(f.choices) {
		return f.choices[f.sel]
	}
	return ""
}

// form completes an action before it runs: the new task's title, project,
// tool and checkout, or the finish mode. Its message (msg) says why Enter
// did nothing.
type form struct {
	title   string
	act     view.Action
	fields  []field
	cur     int
	loading bool // the project choices are on their way (SetProjects)
	msg     string
	newTask bool
	arg     bool // the text field is the command's last argument (rename)
	titled  bool // the text field is a board task's title, after "--" (board.go)
	// pos: every field, in order, is an argument of the command (the
	// window to close or rename, its new name); it asks y/N after the
	// form when the action confirms.
	pos bool
	// newConv is the n a form: a tool (fields[0]) and the account
	// (fields[1]) a new conversation of project starts on; pick gives the
	// account each tool preselects (routing, spec v3 §8.6).
	newConv bool
	project string
	pick    func(tool string) string
}

const (
	fieldTitle = iota
	fieldProject
	fieldTool
	fieldCheckout
)

// openNewTask opens the new-task form (spec §5.3) and asks the loop for
// its project choices.
func (m *Model) openNewTask(a view.Action) Effect {
	tools := m.o.Tools
	sel := max(slices.Index(tools, "claude"), 0)
	m.form = &form{title: view.FormNewTask, act: a, newTask: true, loading: true, fields: []field{
		{label: view.FieldTitle, text: true},
		{label: view.FieldProject},
		{label: view.FieldTool, choices: append([]string(nil), tools...), sel: sel},
		{label: view.FieldCheckout, choices: view.Isolations},
	}}
	m.mode = modeForm
	return Effect{Choices: true}
}

// openFinish opens the finish form: the mode (view.FinishModes) the
// command needs.
func (m *Model) openFinish(a view.Action) {
	m.form = &form{title: view.FormFinish, act: a, fields: []field{
		{label: view.FieldFinishMode, choices: view.FinishModes},
	}}
	m.mode = modeForm
}

// openSwitch opens the switch form: the account a conversation moves to.
func (m *Model) openSwitch(a view.Action) {
	m.form = &form{title: view.FormSwitch, act: a, fields: []field{{label: view.FieldAccount, text: true, value: a.Value}}}
	m.mode = modeForm
}

// openNewOnAccount opens the n a form: a new conversation of hp on an
// account, preselected by routing (the project's default, or the
// suggested one when that is at 90 % of a limit).
func (m *Model) openNewOnAccount(hp view.HomeProject) Effect {
	h := m.home()
	var routes *view.Routes
	if h != nil {
		routes = h.Routes
	}
	tools := routes.Tools(m.o.Tools)
	if len(tools) == 0 {
		m.footer, m.warn = view.NoAccountTool, true
		return Effect{}
	}
	pick := func(t string) string { return routes.NewAccount(t, hp.Accounts) }
	sel := max(slices.Index(tools, "claude"), 0)
	m.form = &form{title: view.FormNewOn, act: view.NewConvAction(hp.ID, tools[sel]), newConv: true, project: hp.ID, pick: pick, fields: []field{
		{label: view.FieldTool, choices: tools, sel: sel},
		{label: view.FieldAccount, text: true, value: pick(tools[sel])},
	}}
	m.mode = modeForm
	return Effect{}
}

// openRename opens the rename form: the conversation's new name.
func (m *Model) openRename(a view.Action) {
	m.form = &form{title: view.FormRename, act: a, arg: true, fields: []field{{label: view.FieldName, text: true}}}
	m.mode = modeForm
}

// controlArgs is how many words a control action has before its form
// adds the window and the name.
var controlArgs = map[string]int{view.ActionWindowAdd: 4, view.ActionWindowRm: 4, view.ActionWindowRename: 4, view.ActionProjectRename: 3}

// needsForm reports a control action whose form has not added its
// arguments yet.
func needsForm(a view.Action) bool {
	n, ok := controlArgs[a.ID]
	return ok && len(a.Argv) <= n
}

// openControlForm opens the form of a window or project action of the
// selected project: the window (picked among its windows) and the name.
func (m *Model) openControlForm(a view.Action) {
	var windows []string
	if hp, ok := m.selProject(); ok {
		for _, w := range hp.Windows {
			windows = append(windows, w.Key)
		}
	}
	f := &form{title: a.Label, act: a, pos: true}
	switch a.ID {
	case view.ActionWindowAdd:
		f.fields = []field{{label: view.FieldName, text: true}}
	case view.ActionProjectRename:
		f.fields = []field{{label: view.FieldNewID, text: true}}
	case view.ActionWindowRm:
		f.fields = []field{{label: view.FieldWindow, choices: windows}}
	case view.ActionWindowRename:
		f.fields = []field{{label: view.FieldWindow, choices: windows}, {label: view.FieldNewName, text: true}}
	}
	if !f.fields[0].text && len(windows) == 0 {
		m.footer, m.warn = view.NoWindows, true
		return
	}
	m.form, m.mode = f, modeForm
}

// SetProjects hands the new-task form its project choices (the active
// projects; err when they could not be read).
func (m *Model) SetProjects(ids []string, err error) {
	f := m.form
	if f == nil || !f.newTask {
		return
	}
	f.loading = false
	f.fields[fieldProject].choices = append([]string(nil), ids...)
	switch {
	case err != nil:
		f.msg = view.Safe(err.Error())
	case len(ids) == 0:
		f.msg = view.NoActiveProject
	}
}

func (m *Model) closeForm() {
	m.form, m.mode = nil, modeNormal
}

// formKey edits the form: Tab and the arrows move between fields, ← → pick
// a choice, text goes into the title, Enter runs, Esc cancels.
func (m *Model) formKey(k term.Key) Effect {
	f := m.form
	if f == nil {
		m.mode = modeNormal
		return Effect{}
	}
	cur := &f.fields[f.cur]
	switch k.Code {
	case term.KeyEsc:
		m.closeForm()
	case term.KeyTab, term.KeyDown:
		f.cur = (f.cur + 1) % len(f.fields)
	case term.KeyBacktab, term.KeyUp:
		f.cur = (f.cur + len(f.fields) - 1) % len(f.fields)
	case term.KeyLeft, term.KeyRight:
		if n := len(cur.choices); !cur.text && n > 0 {
			d := 1
			if k.Code == term.KeyLeft {
				d = -1
			}
			was := cur.choice()
			cur.sel = (cur.sel + d + n) % n
			// Another tool: its preselected account, unless one was typed.
			if f.newConv && f.cur == 0 && f.fields[1].value == f.pick(was) {
				f.fields[1].value = f.pick(cur.choice())
			}
		}
	case term.KeyEnter:
		return m.submit()
	case term.KeyBackspace:
		if rs := []rune(cur.value); cur.text && len(rs) > 0 {
			cur.value = string(rs[:len(rs)-1])
		}
	case term.KeyPaste:
		m.typeText(cur, k.Paste)
	case term.KeyRune:
		if !k.Alt {
			m.typeText(cur, string(k.Rune))
		}
	}
	return Effect{}
}

// typeText adds s to a text field, refusing a title over view.MaxTitle
// runes.
func (m *Model) typeText(f *field, s string) {
	if !f.text {
		return
	}
	v := f.value + safeTitle(s)
	if utf8.RuneCountInString(v) > view.MaxTitle {
		m.footer, m.warn = view.TitleTooLong(), true
		return
	}
	f.value = v
}

// argv is the command the form runs, as it stands.
func (f *form) argv() []string {
	if f.newConv {
		a := view.NewConvAction(f.project, f.fields[0].choice())
		if acct := strings.TrimSpace(f.fields[1].value); acct != "" {
			a = a.WithFlag("--account=" + acct)
		}
		return a.Argv
	}
	if f.pos {
		a := f.act
		for _, fl := range f.fields {
			v := fl.choice()
			if fl.text {
				v = strings.TrimSpace(fl.value)
			}
			a = a.WithArg(v)
		}
		return a.Argv
	}
	if !f.newTask {
		if f.titled {
			return f.act.WithTitle(ui.SafeLine(f.fields[0].value)).Argv
		}
		if f.arg {
			return f.act.WithArg(strings.TrimSpace(f.fields[0].value)).Argv
		}
		if f.fields[0].text {
			return f.act.WithFlag("--account=" + f.fields[0].value).Argv
		}
		return f.act.WithFlag(f.fields[0].choice()).Argv
	}
	return f.act.WithNewTask(f.fields[fieldProject].choice(), f.fields[fieldTool].choice(),
		f.fields[fieldCheckout].choice(), f.fields[fieldTitle].value).Argv
}

// submit is Enter: the completed action runs, or the form says what is
// missing.
func (m *Model) submit() Effect {
	f := m.form
	if f.newConv {
		a := view.NewConvAction(f.project, f.fields[0].choice())
		a.Argv = f.argv()
		m.closeForm()
		return m.goThere(a)
	}
	if f.pos {
		for _, fl := range f.fields {
			if fl.text && strings.TrimSpace(fl.value) == "" {
				m.footer, m.warn = view.NameEmpty, true
				return Effect{}
			}
			if !fl.text && fl.choice() == "" {
				m.footer, m.warn = view.NoWindows, true
				return Effect{}
			}
		}
		if f.act.ID == view.ActionProjectRename {
			if err := view.CheckID(strings.TrimSpace(f.fields[0].value)); err != nil {
				m.footer, m.warn = view.Safe(err.Error()), true
				return Effect{}
			}
		}
		a := f.act
		a.Argv = f.argv()
		m.closeForm()
		if m.job == nil && view.Confirms(a) {
			m.confirm, m.confirmObj, m.mode, m.confirmAt = &a, m.confirmObject(a), modeConfirm, time.Time{}
			return Effect{}
		}
		return m.dispatch(a)
	}
	if !f.newTask {
		if f.fields[0].text && strings.TrimSpace(f.fields[0].value) == "" {
			m.footer, m.warn = view.AccountEmpty, true
			if f.arg {
				m.footer = view.NameEmpty
			}
			if f.titled {
				m.footer = view.TitleEmpty
			}
			if f.act.ID == view.ActionReply {
				m.footer = view.ReplyEmpty
			}
			return Effect{}
		}
		if f.act.ID == view.ActionAddProject {
			if err := view.CheckID(strings.TrimSpace(f.fields[0].value)); err != nil {
				m.footer, m.warn = view.Safe(err.Error()), true
				return Effect{}
			}
		}
		a := f.act
		a.Argv = f.argv()
		m.closeForm()
		return m.dispatch(a)
	}
	title := ui.SafeLine(f.fields[fieldTitle].value)
	switch {
	case f.loading:
		return Effect{}
	case title == "":
		m.footer, m.warn = view.TitleEmpty, true
	case utf8.RuneCountInString(title) > view.MaxTitle:
		m.footer, m.warn = view.TitleTooLong(), true
	case len(f.fields[fieldProject].choices) == 0:
		m.footer, m.warn = view.NoActiveProject, true
	case len(f.fields[fieldTool].choices) == 0:
		m.footer, m.warn = view.NoTool, true
	default:
		a := f.act
		a.Argv = f.argv()
		m.closeForm()
		return m.dispatch(a)
	}
	return Effect{}
}

// drawForm draws the form in rows y0..y1-1: its title, a line per field
// (the current one marked), the exact command it runs and its keys.
func (m *Model) drawForm(b *term.Buffer, y0, y1 int) {
	f := m.form
	if f == nil {
		return
	}
	lw := 0
	for _, fl := range f.fields {
		lw = max(lw, ui.Width(fl.label))
	}
	ls := []line{{{f.title, bold}}, {}}
	for i, fl := range f.fields {
		mark, lst := seg{" ", term.Style{}}, term.Style{}
		if i == f.cur {
			mark, lst = seg{"▌", m.tone(view.ToneInfo)}, bold
		}
		l := line{mark, {ui.Pad(fl.label, lw) + "  ", lst}}
		switch {
		case fl.text:
			l = append(l, seg{clean(fl.value), term.Style{}})
			if i == f.cur {
				l = append(l, seg{" ", term.Style{Reverse: true}})
			}
		case f.loading && i == fieldProject && f.newTask:
			l = append(l, seg{view.FormLoading, m.dim()})
		default:
			for j, c := range fl.choices {
				st := term.Style{}
				if j == fl.sel {
					st = term.Style{Reverse: true, Bold: true}
				}
				l = append(l, seg{" " + clean(c) + " ", st}, seg{" ", term.Style{}})
			}
		}
		ls = append(ls, l)
	}
	ls = append(ls, line{})
	if f.msg != "" {
		st := m.tone(view.ToneWarn)
		st.Bold = true
		ls = append(ls, line{{" " + clean(f.msg), st}})
	}
	ls = append(ls, line{{" " + clean(commandOf(f.argv())), term.Style{}}}, line{{" " + view.FormKeys, m.dim()}})
	for i, l := range ls {
		if y0+i >= y1 {
			break
		}
		putLine(b, 1, y0+i, b.W-1, l)
	}
}
