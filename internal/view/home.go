package view

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// ScreenHome is the home view (spec ux-v2 §3): one row per project with
// its live conversations, opened by plain cairn. It is a TUI screen; the
// admin screens (Screens) stay as they are.
const ScreenHome ScreenID = "home"

// GitInfo is the short status of a project's root: the branch, how many
// files changed, and the first changed paths (porcelain lines).
type GitInfo struct {
	Branch  string
	Changed int
	Lines   []string
}

// Dirty reports changed files.
func (g GitInfo) Dirty() bool { return g.Changed > 0 }

// Cockpit is a project's DevLog cockpit note, read only: its path, its
// name (the file's base name) and the lines of its "Сейчас" and "Следующий
// шаг" callouts.
type Cockpit struct {
	Path, Name string
	Now, Next  []string
}

// Daily is today's DevLog daily note: whether it exists and how many of
// the items under its MUST heading are done.
type Daily struct {
	Found       bool
	Done, Total int
}

// HomeConv is one conversation of a home row: never its id on screen,
// only its label (ConvLabel: name, title, purpose, tool) and age (its
// transcript's last activity). Project is "" for an unassigned one.
type HomeConv struct {
	ID, Label, Tool, State, Project string
	At                              time.Time
	Live, Bound                     bool
	Accounts                        bool // its tool has accounts (a switches)
	// Title is the first prompt (the preview shows it when the label is
	// a name); Open and Important are its marks (agents mark).
	Title           string
	Open, Important bool
	Archived        bool
	Task            string // the task it belongs to (its project follows the task)
	Account         string // the account it runs on ("" is main)
	Rev             string // its revision (conv.Rev), passed back by its actions
	// Waiting is what a waiting conversation waits for (WaitingPermission
	// or WaitingInput), Reason the tool's words for it and Pending the
	// call it asks permission for; Unread: its last activity is newer than
	// its read mark (seen.go). Cwd is its working directory, raw (a resume
	// outside tmux runs there; sanitise it to show it).
	Waiting, Reason, Pending string
	Unread                   bool
	Cwd                      string
	// Observed: State was observed from a running process the conversation
	// was started by hand in (never approvable); Ctx is its context health.
	Observed bool
	Ctx      ConvCtx
	// Route is the account to move to when its own is at 90 % of a limit
	// (agents.route = "suggest", spec v3 §8.6); nil when none.
	Route *RouteHint
}

// HomeWindow is one window of a project: its key and whether it runs.
type HomeWindow struct {
	Key  string
	Live bool
}

// HomeProject is one row of the home view.
type HomeProject struct {
	ID, Root    string
	Rev         string // the project file's revision, passed back by its actions
	Running     bool
	Live, Total int
	State       State
	Changes     int // what apply would change (cairn sync --plan)
	Windows     []HomeWindow
	Convs       []HomeConv // by relevance: waiting, working, then the most recent
	Git         *GitInfo
	Note        *Cockpit
	Implicit    bool // a repository of conversations without a project file (implicit.go)
	// Accounts is the project's [agents.account] (tool → account), which
	// the n a form preselects from (Routes.NewAccount).
	Accounts map[string]string
	// Board is the project board (board.go); nil when it cannot be read,
	// BoardErr then says why.
	Board    *BoardView
	BoardErr string
	// rawRoot is an implicit project's root as found (Root is printable).
	rawRoot string
}

// Home is the home view's data. Extras (git, the cockpit notes, the
// daily) are loaded only when asked (Params.Fetch); a surface keeps the
// last ones in between (KeepExtras).
type Home struct {
	Projects   []HomeProject
	Implicit   []HomeProject // the implicit projects, newest first (implicit.go)
	Unassigned []HomeConv    // conversations of no project and no working directory, sorted like a row's
	// NeedsYou and WorkingNow are home's two sections above the projects
	// (needs.go): conversations waiting for the user or just finished,
	// and those at work.
	NeedsYou   []HomeConv
	WorkingNow []HomeConv
	Daily      *Daily
	Waiting    int
	Working    int
	Drift      int
	Extras     bool
	// Routes is account routing's input (nil without tools with accounts).
	Routes *Routes
}

// KeepExtras is h with the extras of old (by project) when h has none.
func (h Home) KeepExtras(old *Home) Home {
	if h.Extras || old == nil {
		return h
	}
	prev := map[string]HomeProject{}
	for _, p := range old.Projects {
		prev[p.ID] = p
	}
	ps := slices.Clone(h.Projects)
	for i, p := range ps {
		if o, ok := prev[p.ID]; ok {
			ps[i].Git, ps[i].Note = o.Git, o.Note
		}
	}
	h.Projects, h.Daily, h.Extras = ps, old.Daily, old.Extras
	return h
}

// ShortAge is an age as a list column shows it: "10s", "2m", "3h", "4d".
func ShortAge(d time.Duration) string {
	switch {
	case d < time.Minute:
		return strconv.Itoa(int(max(d, 0)/time.Second)) + "s"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h"
	}
	return strconv.Itoa(int(d/(24*time.Hour))) + "d"
}

// ConvGlyph is the state mark of a conversation and its tone: ● waiting,
// ◐ working, ◌ starting, · idle, ○ stopped.
func ConvGlyph(state string) (string, Tone) {
	switch state {
	case conv.StateWaiting:
		return "●", ToneWarn
	case conv.StateWorking:
		return "◐", ToneInfo
	case conv.StateStarting:
		return "◌", ToneInfo
	case conv.StateIdle:
		return "·", ToneOK
	}
	return "○", ToneIdle
}

// convRank orders conversations on a home row: waiting, working, those
// marked important or open, then the rest.
func convRank(c HomeConv) int {
	switch {
	case c.State == conv.StateWaiting:
		return 0
	case c.State == conv.StateWorking:
		return 1
	case c.Important || c.Open:
		return 2
	}
	return 3
}

// BuildHome is the home view of the workspace w and the tasks t (either
// may be missing: its parts are then left out). Archived conversations
// are left out; those without a project (or of a project not shown) go
// to the shown project holding their cwd (shownProjectOf), else to their
// implicit project (t.Roots), else to Unassigned.
func BuildHome(w *WorkspaceData, t *TasksData) Home {
	var h Home
	if w == nil || w.WS == nil {
		return h
	}
	known := w.SnapErr == nil
	sessions := map[string]tmux.Session{}
	for _, s := range w.Snap.Sessions {
		if s.Key != "" {
			sessions[s.Key] = s
		}
	}
	convs := map[string][]HomeConv{}
	if t != nil {
		for _, c := range t.Convs {
			state := t.States[c.ID]
			if state == "" {
				state = StateOf(c)
			}
			if c.ArchivedAt != nil || state == conv.StateArchived {
				continue
			}
			_, _, bound := BindingOf(w.WS, c.ID)
			project := shownProjectOf(w.WS.Projects, c)
			waiting, at := waitingFor(c, state), t.LastActive(c)
			convs[project] = append(convs[project], HomeConv{ID: c.ID, Label: t.Label(c), Tool: ui.SafeLine(c.Tool), Project: ui.SafeLine(project),
				State: state, At: at, Live: LiveState(state), Bound: bound, Accounts: t.AccountTools[c.Tool],
				Title: t.Titles[c.ID].Title, Open: conv.Open(c), Important: conv.Important(c), Rev: conv.Rev(c),
				Account: ui.SafeLine(c.Account), Waiting: waiting, Reason: ui.SafeLine(index.Redact(c.WaitingReason)),
				Pending: ui.SafeLine(index.Redact(pendingOf(c, waiting))), Unread: at.After(t.Seen[c.ID]), Cwd: c.Cwd,
				Observed: t.Observed[c.ID], Ctx: CtxOf(t.Ctx, c.ID),
				Route: t.Routes.Hint(c.Tool, c.Account)})
			switch state {
			case conv.StateWaiting:
				h.Waiting++
			case conv.StateWorking:
				h.Working++
			}
		}
	}
	for _, p := range w.WS.Projects {
		if p.Status != workspace.StatusActive {
			continue
		}
		s, running := sessions[p.ID]
		hp := HomeProject{ID: ui.SafeLine(p.ID), Root: ui.SafeLine(p.Root), Rev: p.Rev, Running: running, Accounts: p.Agents.Account}
		live := map[string]bool{}
		for _, win := range s.Windows {
			// The window marker is "<project>/<window>"; the config's key
			// is the window part.
			live[strings.TrimPrefix(win.Key, p.ID+"/")] = true
		}
		for _, win := range p.Windows {
			if strings.HasPrefix(win.Key, workspace.ConvWindowPrefix) {
				continue // a conversation's own window: shown as the conversation
			}
			hp.Total++
			hp.Windows = append(hp.Windows, HomeWindow{Key: ui.SafeLine(win.Key), Live: live[win.Key]})
			if live[win.Key] {
				hp.Live++
			}
		}
		hp.State = ProjectState(p, w.Ops, running)
		if !known {
			hp.State = State{WordUnknown, ToneIdle}
		} else {
			hp.Changes = changesOf(p.ID, w.Ops)
			if hp.Changes > 0 || len(driftOf(p.ID, w.Ops)) > 0 {
				h.Drift++
			}
		}
		hp.Convs = sortConvs(convs[p.ID])
		delete(convs, p.ID)
		h.Projects = append(h.Projects, hp)
	}
	// No project, or one that is not shown.
	taken := map[string]bool{}
	for _, p := range w.WS.Projects {
		taken[p.ID] = true
	}
	var roots map[string]string
	if t != nil {
		roots, h.Routes = t.Roots, t.Routes
	}
	h.Implicit, h.Unassigned = implicitProjects(convs, roots, w.WS.Dirs.Home, taken)
	return h
}

// sortConvs orders the conversations of a row: waiting, working, marked,
// then the most recent; ties by id, so a refresh keeps the order.
func sortConvs(cs []HomeConv) []HomeConv {
	slices.SortStableFunc(cs, func(a, b HomeConv) int {
		if ra, rb := convRank(a), convRank(b); ra != rb {
			return ra - rb
		}
		if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return cs
}

// homeScreen loads the home view: the workspace and the tasks always, the
// extras (git status, cockpit notes, today's daily) with p.Fetch.
func homeScreen(ctx context.Context, src Source, p Params) (Screen, error) {
	s, _, err := loadHome(ctx, src, p.Fetch)
	return s, err
}

// LoadHome is the home view with its extras, as the web's app shows it,
// and every conversation (archived ones too, newest first: AllConvs);
// the conversations are nil when the agent records cannot be read (the
// screen's problems say so).
func LoadHome(ctx context.Context, src Source) (Screen, []HomeConv, error) {
	return loadHome(ctx, src, true)
}

func loadHome(ctx context.Context, src Source, fetch bool) (Screen, []HomeConv, error) {
	s := Screen{ID: ScreenHome, Title: ScreenHome.Title(), LoadedAt: src.Now()}
	var (
		wd *WorkspaceData
		td *TasksData
	)
	var wg sync.WaitGroup
	var werr, terr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		d, err := src.Workspace(ctx)
		wd, werr = &d, err
	}()
	go func() {
		defer wg.Done()
		d, err := src.Tasks(ctx)
		td, terr = &d, err
	}()
	wg.Wait()
	if cancelled(werr) || cancelled(terr) || ctx.Err() != nil {
		return Screen{}, nil, ctx.Err()
	}
	if werr != nil {
		s, err := failed(s, werr, FixWorkspace)
		return s, nil, err
	}
	if terr != nil {
		s.Problems = append(s.Problems, Problem{Msg: Safe(terr.Error()), Fix: "cairn agent ls"})
		td = nil
	}
	if wd.SnapErr != nil {
		s.Problems = append(s.Problems, tmuxProblem(wd.SnapErr))
	}
	var all []HomeConv
	if td != nil {
		all = AllConvs(*td)
	}
	h := BuildHome(wd, td)
	h.sections(src.Now())
	loadBoards(ctx, src, &h)
	if fetch {
		loadExtras(ctx, src, wd.WS, &h)
		if err := ctx.Err(); err != nil {
			return Screen{}, nil, err
		}
	}
	if len(h.Projects) == 0 && len(h.Implicit) == 0 {
		s.Empty = HomeEmpty
	}
	s.Home = &h
	return s, all, nil
}

// gitAtOnce bounds the git statuses one home load runs side by side.
const gitAtOnce = 4

// loadExtras reads git, the cockpit notes and the daily into h, the git
// statuses side by side (gitAtOnce at a time). A failed read leaves its part out.
func loadExtras(ctx context.Context, src Source, ws *Workspace, h *Home) {
	h.Extras = true
	if d, err := src.Daily(ctx); err == nil {
		h.Daily = &d
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, gitAtOnce)
	for i := range h.Projects {
		hp := &h.Projects[i]
		p, ok := ws.Project(hp.ID)
		if !ok {
			continue
		}
		if c, err := src.Cockpit(ctx, p); err == nil && c.Path != "" {
			hp.Note = &c
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if g, err := src.GitStatus(ctx, p.Root); err == nil && g.Branch != "" {
				hp.Git = &g
			}
		}()
	}
	wg.Wait()
}

// StripLine is the top strip of every view: waiting and working
// conversations, drift, the doctor verdict, today's MUST progress. Empty
// parts are left out; with no daily it says how to make one.
func StripLine(h *Home, in NowInputs, now time.Time) Now {
	var n Now
	waiting, working, drift := 0, 0, -1
	if h != nil {
		waiting, working, drift = h.Waiting, h.Working, h.Drift
	}
	if a := in.Agents; a != nil {
		waiting, working = a.Counts[conv.StateWaiting], a.Counts[conv.StateWorking]
	}
	if drift < 0 && in.Workspace != nil && in.Workspace.WS != nil && in.Workspace.SnapErr == nil {
		drift = projectsToApply(*in.Workspace)
	}
	if p := in.Import; p != nil && p.Done < p.Total {
		n.Parts = append(n.Parts, NowPart{Text: ImportingLine(*p), Tone: ToneInfo})
	}
	if waiting > 0 {
		n.Parts = append(n.Parts, NowPart{Text: "● " + itoa(waiting) + " waiting", Screen: ScreenHome, Tone: ToneWarn})
	}
	if working > 0 {
		n.Parts = append(n.Parts, NowPart{Text: "◐ " + itoa(working) + " working", Screen: ScreenHome, Tone: ToneInfo})
	}
	if drift > 0 {
		n.Parts = append(n.Parts, NowPart{Text: "drift " + itoa(drift), Screen: ScreenWorkspaces, Tone: ToneWarn})
	}
	if d := in.Doctor; d != nil && d.Word != VerdictOK {
		n.Parts = append(n.Parts, NowPart{Text: d.Text(), Screen: ScreenDoctor, Tone: VerdictTone(d.Word)})
	}
	if h != nil && h.Extras && !in.NoNotes {
		switch d := h.Daily; {
		case d == nil || !d.Found:
			n.Parts = append(n.Parts, NowPart{Text: NoDaily, Tone: ToneIdle})
		case d.Total > 0:
			tone := ToneInfo
			if d.Done == d.Total {
				tone = ToneOK
			}
			n.Parts = append(n.Parts, NowPart{Text: "today " + itoa(d.Done) + "/" + itoa(d.Total) + " MUST", Tone: tone})
		}
	}
	return n
}

// DevLogDir is the DevLog vault the home reads (never writes): e.DevLog,
// else ~/DevLog.
func (e Env) DevLogDir() string {
	if e.DevLog != "" {
		return e.DevLog
	}
	return filepath.Join(e.Dirs.Home, "DevLog")
}

// maxNote bounds a DevLog file the home reads.
const maxNote = 1 << 20

// registryPath is the DevLog project registry, relative to the vault.
var registryPath = filepath.Join("99_System", "system", "project_registry.json")

// RegistryNote is the cockpit note of project p in the DevLog registry
// (JSON with projects[].{id, tmux_session, devlog_note}): matched by
// tmux_session against p's session or id, else by id. "" when none.
func RegistryNote(registry []byte, p workspace.Project) string {
	var r struct {
		Projects []struct {
			ID      string `json:"id"`
			Session string `json:"tmux_session"`
			Note    string `json:"devlog_note"`
		} `json:"projects"`
	}
	if json.Unmarshal(registry, &r) != nil {
		return ""
	}
	sess := p.Session
	if sess == "" {
		sess = p.ID
	}
	for _, e := range r.Projects {
		if e.Note != "" && e.Session != "" && (e.Session == sess || e.Session == p.ID) {
			return e.Note
		}
	}
	for _, e := range r.Projects {
		if e.Note != "" && e.ID == p.ID {
			return e.Note
		}
	}
	return ""
}

// Callout titles of a cockpit note (spec ux-v2 §3).
const (
	CalloutNow  = "Сейчас"
	CalloutNext = "Следующий шаг"
)

// ParseCockpit reads the "> [!todo] Сейчас" and "> [!tip] Следующий шаг"
// callouts of a note: the quoted lines after each heading, without the
// "> " (at most 4 each).
func ParseCockpit(note []byte) (now, next []string) {
	var cur *[]string
	sc := bufio.NewScanner(bytes.NewReader(note))
	sc.Buffer(make([]byte, 0, 64*1024), maxNote)
	for sc.Scan() {
		l := strings.TrimRight(sc.Text(), " \r")
		if !strings.HasPrefix(l, ">") {
			cur = nil
			continue
		}
		body := strings.TrimSpace(strings.TrimPrefix(l, ">"))
		if kind, title, ok := calloutHead(body); ok {
			cur = nil
			switch {
			case kind == "todo" && title == CalloutNow:
				cur = &now
			case kind == "tip" && title == CalloutNext:
				cur = &next
			}
			continue
		}
		if cur != nil && body != "" && len(*cur) < 4 {
			*cur = append(*cur, ui.SafeLine(body))
		}
	}
	return now, next
}

// calloutHead parses "[!kind]± Title".
func calloutHead(s string) (kind, title string, ok bool) {
	if !strings.HasPrefix(s, "[!") {
		return "", "", false
	}
	k, rest, ok := strings.Cut(s[2:], "]")
	if !ok {
		return "", "", false
	}
	rest = strings.TrimLeft(rest, "+-")
	return strings.ToLower(k), strings.TrimSpace(rest), true
}

// ParseDaily counts the "- [ ]" and "- [x]" items under the daily's MUST
// heading (any heading level whose text starts with MUST), up to the next
// heading.
func ParseDaily(note []byte) Daily {
	d := Daily{Found: true}
	in := false
	for _, l := range strings.Split(string(note), "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "#") {
			in = strings.HasPrefix(strings.TrimSpace(strings.TrimLeft(t, "#")), "MUST")
			continue
		}
		if !in {
			continue
		}
		switch {
		case strings.HasPrefix(t, "- [ ]"):
			d.Total++
		case strings.HasPrefix(t, "- [x]"), strings.HasPrefix(t, "- [X]"):
			d.Total++
			d.Done++
		}
	}
	return d
}

// ParseGitStatus reads git status --porcelain=v1 --branch: the branch from
// the "## " line, the changed files from the rest (first 5 kept).
func ParseGitStatus(out []byte) GitInfo {
	var g GitInfo
	for _, l := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if b, ok := strings.CutPrefix(l, "## "); ok {
			b, _, _ = strings.Cut(b, "...")
			b = strings.TrimPrefix(b, "No commits yet on ")
			b, _, _ = strings.Cut(b, " ")
			g.Branch = ui.SafeLine(b)
			continue
		}
		if strings.TrimSpace(l) == "" {
			continue
		}
		g.Changed++
		if len(g.Lines) < 5 {
			g.Lines = append(g.Lines, ui.SafeLine(l))
		}
	}
	return g
}

func (s realSource) GitStatus(ctx context.Context, dir string) (GitInfo, error) {
	if dir == "" {
		return GitInfo{}, nil
	}
	if _, err := s.e.Root.Stat(filepath.Join(dir, ".git")); err != nil {
		return GitInfo{}, nil // not a repository: nothing to show
	}
	r := s.e.GitRunner
	if r == nil {
		r = ReadGitRunner()
	}
	out, err := r.Run(ctx, "git", "-C", dir, "status", "--porcelain=v1", "--branch")
	if err != nil {
		return GitInfo{}, err
	}
	return ParseGitStatus(out), nil
}

// NotePath is project p's DevLog note: its config key note, else the
// registry's devlog_note for it ("~/" is home); "" when neither names one.
func (e Env) NotePath(p workspace.Project) string {
	path := p.Note
	if path == "" {
		reg, _, err := e.Root.ReadFileBeneath(e.DevLogDir(), registryPath, maxNote)
		if err != nil {
			return "" // no registry: no note
		}
		path = RegistryNote(reg, p)
	}
	if strings.HasPrefix(path, "~/") {
		path = filepath.Join(e.Dirs.Home, path[2:])
	}
	return path
}

func (s realSource) Cockpit(_ context.Context, p workspace.Project) (Cockpit, error) {
	path := s.e.NotePath(p)
	if path == "" {
		return Cockpit{}, nil
	}
	c := Cockpit{Path: path, Name: strings.TrimSuffix(filepath.Base(path), ".md")}
	b, _, err := s.e.Root.ReadFileBeneath(filepath.Dir(path), filepath.Base(path), maxNote)
	if err == nil {
		c.Now, c.Next = ParseCockpit(b)
	}
	return c, nil
}

func (s realSource) Daily(_ context.Context) (Daily, error) {
	rel := filepath.Join("40_Journal", "Dailies", s.Now().Format("2006-01-02")+".md")
	b, _, err := s.e.Root.ReadFileBeneath(s.e.DevLogDir(), rel, maxNote)
	if err != nil {
		return Daily{}, nil
	}
	return ParseDaily(b), nil
}
