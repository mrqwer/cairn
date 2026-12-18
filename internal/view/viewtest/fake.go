// Package viewtest holds what screen tests are built on: a fake Source
// that counts its calls, and a temp home with the real Source over it.
package viewtest

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/knowledge"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// Fake is a view.Source returning its fields. Each method's error field,
// when set, is returned instead. Calls counts the calls per method name;
// Block, when set for a method, makes it wait until the channel closes or
// the context ends (a slow load).
type Fake struct {
	At time.Time
	// Marked are the conversations MarkSeen was called for.
	Marked []string

	WS          view.WorkspaceData
	Boards      map[string]view.BoardView // Board per key (none: an empty board)
	WSErr       error
	Files       map[string][]byte // project id → config file
	TasksData   view.TasksData
	TasksErr    error
	AgentsData  view.AgentsStatus
	AgentsErr   error
	AllData     view.AgentsStatus // AllAgents (status --json's agents)
	AllErr      error
	TaskRowList []view.TaskRow
	TaskRowErr  error
	ConvList    []view.ConvJSON
	ConvErr     error
	UsageData   view.UsageJSON
	UsageErr    error
	Tails       map[string]view.TailJSON
	Stamps      map[string]string // TranscriptStamp per conversation
	TailErr     error
	Chats       map[string]view.ChatJSON // Chat per conversation (any page)
	ChatErr     error
	Screens     map[string]view.ScreenJSON  // Screen per conversation (none: no live pane)
	Changed     map[string][]string         // task id → changed files
	ChangesOf   map[string]view.ChangesJSON // Changes per project
	ChangesErr  error
	ChangedErr  error
	Root        string // knowledge root
	RootErr     error
	NoteList    []knowledge.Summary
	NoteSkips   []knowledge.Skip
	NotesErr    error
	Stale       view.KnowledgeStatusJSON
	StaleErr    error
	Found       view.KnowledgeJSON
	FindErr     error
	NoteByRef   map[string]knowledge.Note
	HubData     view.HubState
	HubErr      error
	Host        view.HostPlanJSON
	HostErr     error
	Hist        view.HistoryJSON
	HistErr     error
	Shown       map[string]view.HistoryShowJSON
	Regrant     map[string][]string
	RegrantErr  error
	DoctorRes   []view.DoctorResult
	DoctorErr   error
	SettingList []view.SettingJSON
	SettingsErr error
	GitByDir    map[string]view.GitInfo // project root → git status
	GitErr      error
	Cockpits    map[string]view.Cockpit // project id → cockpit note
	DailyNote   view.Daily
	DailyErr    error

	Block map[string]chan struct{}

	mu    sync.Mutex
	calls map[string]int
}

var _ view.Source = (*Fake)(nil)

// Calls is how often method name was called.
func (f *Fake) Calls(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[name]
}

// enter counts a call of name and waits while it is blocked.
func (f *Fake) enter(ctx context.Context, name string) error {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[name]++
	ch := f.Block[name]
	f.mu.Unlock()
	if ch != nil {
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return ctx.Err()
}

func (f *Fake) Now() time.Time {
	if f.At.IsZero() {
		return time.Date(2026, 12, 9, 12, 4, 31, 0, time.UTC)
	}
	return f.At
}

func (f *Fake) Workspace(ctx context.Context) (view.WorkspaceData, error) {
	if err := f.enter(ctx, "Workspace"); err != nil {
		return view.WorkspaceData{}, err
	}
	return f.WS, f.WSErr
}

func (f *Fake) ProjectFile(ctx context.Context, id string) (string, []byte, error) {
	if err := f.enter(ctx, "ProjectFile"); err != nil {
		return "", nil, err
	}
	b, ok := f.Files[id]
	if !ok {
		return "", nil, errors.New("no file")
	}
	return "/home/config/cairn/projects/" + id + ".toml", b, nil
}

func (f *Fake) Tasks(ctx context.Context) (view.TasksData, error) {
	if err := f.enter(ctx, "Tasks"); err != nil {
		return view.TasksData{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.TasksData, f.TasksErr
}

// SetTasks changes TasksData while a UI may be reading it.
func (f *Fake) SetTasks(change func(*view.TasksData)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(&f.TasksData)
}

func (f *Fake) Agents(ctx context.Context) (view.AgentsStatus, error) {
	if err := f.enter(ctx, "Agents"); err != nil {
		return view.AgentsStatus{}, err
	}
	return f.AgentsData, f.AgentsErr
}

func (f *Fake) AllAgents(ctx context.Context) (view.AgentsStatus, error) {
	if err := f.enter(ctx, "AllAgents"); err != nil {
		return view.AgentsStatus{}, err
	}
	return f.AllData, f.AllErr
}

func (f *Fake) TaskList(ctx context.Context) ([]view.TaskRow, error) {
	if err := f.enter(ctx, "TaskList"); err != nil {
		return nil, err
	}
	return f.TaskRowList, f.TaskRowErr
}

func (f *Fake) ConversationList(ctx context.Context, _ bool) ([]view.ConvJSON, error) {
	if err := f.enter(ctx, "ConversationList"); err != nil {
		return nil, err
	}
	return f.ConvList, f.ConvErr
}

func (f *Fake) Usage(ctx context.Context, _ string) (view.UsageJSON, error) {
	if err := f.enter(ctx, "Usage"); err != nil {
		return view.UsageJSON{}, err
	}
	return f.UsageData, f.UsageErr
}

func (f *Fake) Transcript(ctx context.Context, id string, _ int) (view.TailJSON, error) {
	if err := f.enter(ctx, "Transcript"); err != nil {
		return view.TailJSON{}, err
	}
	return f.Tails[id], f.TailErr
}

func (f *Fake) Chat(ctx context.Context, id string, _ int64, _ int) (view.ChatJSON, error) {
	if err := f.enter(ctx, "Chat"); err != nil {
		return view.ChatJSON{}, err
	}
	return f.Chats[id], f.ChatErr
}

func (f *Fake) Screen(ctx context.Context, id string) (view.ScreenJSON, error) {
	if err := f.enter(ctx, "Screen"); err != nil {
		return view.ScreenJSON{}, err
	}
	return f.Screens[id], f.ChatErr
}

func (f *Fake) Changes(ctx context.Context, id string) (view.ChangesJSON, error) {
	if err := f.enter(ctx, "Changes"); err != nil {
		return view.ChangesJSON{}, err
	}
	return f.ChangesOf[id], f.ChangesErr
}

// MarkSeen counts the read mark; Seen records the ids marked.
func (f *Fake) MarkSeen(ctx context.Context, id string) error {
	if err := f.enter(ctx, "MarkSeen"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Marked = append(f.Marked, id)
	return nil
}

func (f *Fake) TranscriptStamp(ctx context.Context, id string) (string, error) {
	if err := f.enter(ctx, "TranscriptStamp"); err != nil {
		return "", err
	}
	return f.Stamps[id], nil
}

func (f *Fake) Notes(ctx context.Context, _ knowledge.Filter) ([]knowledge.Summary, []knowledge.Skip, error) {
	if err := f.enter(ctx, "Notes"); err != nil {
		return nil, nil, err
	}
	return f.NoteList, f.NoteSkips, f.NotesErr
}

func (f *Fake) Staleness(ctx context.Context, _ knowledge.Filter) (view.KnowledgeStatusJSON, error) {
	if err := f.enter(ctx, "Staleness"); err != nil {
		return view.KnowledgeStatusJSON{}, err
	}
	return f.Stale, f.StaleErr
}

func (f *Fake) FindNotes(ctx context.Context, _ string) (view.KnowledgeJSON, error) {
	if err := f.enter(ctx, "FindNotes"); err != nil {
		return view.KnowledgeJSON{}, err
	}
	return f.Found, f.FindErr
}

func (f *Fake) Note(ctx context.Context, ref string) (knowledge.Note, error) {
	if err := f.enter(ctx, "Note"); err != nil {
		return knowledge.Note{}, err
	}
	n, ok := f.NoteByRef[ref]
	if !ok {
		return knowledge.Note{}, knowledge.ErrNotFound
	}
	return n, nil
}

func (f *Fake) Hub(ctx context.Context, _ bool) (view.HubState, error) {
	if err := f.enter(ctx, "Hub"); err != nil {
		return view.HubState{}, err
	}
	return f.HubData, f.HubErr
}

func (f *Fake) HostPlan(ctx context.Context) (view.HostPlanJSON, error) {
	if err := f.enter(ctx, "HostPlan"); err != nil {
		return view.HostPlanJSON{}, err
	}
	return f.Host, f.HostErr
}

func (f *Fake) History(ctx context.Context, _ int) (view.HistoryJSON, error) {
	if err := f.enter(ctx, "History"); err != nil {
		return view.HistoryJSON{}, err
	}
	return f.Hist, f.HistErr
}

func (f *Fake) HistoryShow(ctx context.Context, id string) (view.HistoryShowJSON, error) {
	if err := f.enter(ctx, "HistoryShow"); err != nil {
		return view.HistoryShowJSON{}, err
	}
	s, ok := f.Shown[id]
	if !ok {
		return view.HistoryShowJSON{}, errors.New("history: event not found")
	}
	return s, nil
}

func (f *Fake) Regrants(ctx context.Context, ids []string) (map[string][]string, error) {
	if err := f.enter(ctx, "Regrants"); err != nil {
		return nil, err
	}
	if f.RegrantErr != nil {
		return nil, f.RegrantErr
	}
	out := map[string][]string{}
	for _, id := range ids {
		if r := f.Regrant[id]; len(r) > 0 {
			out[id] = r
		}
	}
	return out, nil
}

func (f *Fake) ChangedFiles(ctx context.Context, t task.Task) ([]string, error) {
	if err := f.enter(ctx, "ChangedFiles"); err != nil {
		return nil, err
	}
	return f.Changed[t.ID], f.ChangedErr
}

func (f *Fake) NotesRoot(ctx context.Context) (string, error) {
	if err := f.enter(ctx, "NotesRoot"); err != nil {
		return "", err
	}
	return f.Root, f.RootErr
}

func (f *Fake) Doctor(ctx context.Context, _ string) ([]view.DoctorResult, error) {
	if err := f.enter(ctx, "Doctor"); err != nil {
		return nil, err
	}
	return f.DoctorRes, f.DoctorErr
}

func (f *Fake) Settings(ctx context.Context) ([]view.SettingJSON, error) {
	if err := f.enter(ctx, "Settings"); err != nil {
		return nil, err
	}
	return f.SettingList, f.SettingsErr
}

func (f *Fake) GitStatus(ctx context.Context, dir string) (view.GitInfo, error) {
	if err := f.enter(ctx, "GitStatus"); err != nil {
		return view.GitInfo{}, err
	}
	return f.GitByDir[dir], f.GitErr
}

func (f *Fake) Cockpit(ctx context.Context, p workspace.Project) (view.Cockpit, error) {
	if err := f.enter(ctx, "Cockpit"); err != nil {
		return view.Cockpit{}, err
	}
	return f.Cockpits[p.ID], nil
}

func (f *Fake) Board(ctx context.Context, key string) (view.BoardView, error) {
	if err := f.enter(ctx, "Board"); err != nil {
		return view.BoardView{Key: key}, err
	}
	b, ok := f.Boards[key]
	if !ok {
		b = view.BoardView{Key: key}
	}
	return b, nil
}

func (f *Fake) Daily(ctx context.Context) (view.Daily, error) {
	if err := f.enter(ctx, "Daily"); err != nil {
		return view.Daily{}, err
	}
	return f.DailyNote, f.DailyErr
}
