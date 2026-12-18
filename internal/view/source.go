package view

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/capture"
	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/knowledge"
	"github.com/mrqwer/cairn/v3/internal/reconcile"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// Source is every read a screen makes. The real one (NewSource) is thin
// over the loaders the CLI's --json uses; tests use fakes (viewtest).
type Source interface {
	// Board is a project's board (board.go) by its key.
	Board(ctx context.Context, key string) (BoardView, error)
	Workspace(ctx context.Context) (WorkspaceData, error)
	// ProjectFile is the path and content of project id's config file.
	ProjectFile(ctx context.Context, id string) (string, []byte, error)
	Tasks(ctx context.Context) (TasksData, error)
	// Agents is the agent part of status: the live conversations counted
	// per state, from the records and lock files only (no tmux, no tool),
	// cheap enough to choose the start screen before the first frame.
	Agents(ctx context.Context) (AgentsStatus, error)
	// AllAgents is the agent part of status --json: every conversation
	// that is not archived counted per state (not only the live ones).
	AllAgents(ctx context.Context) (AgentsStatus, error)
	// TaskList is task ls --json: every task with its number of
	// conversations (archived ones left out).
	TaskList(ctx context.Context) ([]TaskRow, error)
	// ConversationList is agents ls [--archived] --json.
	ConversationList(ctx context.Context, archived bool) ([]ConvJSON, error)
	// Usage runs ccusage (up to 30 s): only when asked (Params.Fetch).
	Usage(ctx context.Context, by string) (UsageJSON, error)
	Transcript(ctx context.Context, convID string, n int) (TailJSON, error)
	// Chat is one page of up to n items of conversation convID's whole
	// history (tool calls included) before byte offset `before` (0: the
	// end), oldest first; Prev is the offset of the older page.
	Chat(ctx context.Context, convID string, before int64, n int) (ChatJSON, error)
	// Screen is the last lines of conversation convID's live pane
	// (redacted); Live false when it has none.
	Screen(ctx context.Context, convID string) (ScreenJSON, error)
	// Changes are the files project projectID's work trees changed
	// against HEAD with their diffs (read-only, hardened git; capped,
	// safe and redacted).
	Changes(ctx context.Context, projectID string) (ChangesJSON, error)
	// TranscriptStamp is the size and modification time of conversation
	// convID's transcript as one string ("" without one): a preview
	// rereads the transcript only when it changed.
	TranscriptStamp(ctx context.Context, convID string) (string, error)
	// MarkSeen records that the user saw conversation convID now (its
	// preview was shown): the read mark of Needs you (seen.go).
	MarkSeen(ctx context.Context, convID string) error
	// ChangedFiles are the files task t changed (task finish --dry-run's
	// changed_files), read with git that takes no optional lock.
	ChangedFiles(ctx context.Context, t task.Task) ([]string, error)
	Notes(ctx context.Context, f knowledge.Filter) ([]knowledge.Summary, []knowledge.Skip, error)
	Staleness(ctx context.Context, f knowledge.Filter) (KnowledgeStatusJSON, error)
	FindNotes(ctx context.Context, words string) (KnowledgeJSON, error)
	Note(ctx context.Context, ref string) (knowledge.Note, error)
	// NotesRoot is the knowledge root as configured (or the default).
	NotesRoot(ctx context.Context) (string, error)
	Hub(ctx context.Context, withDiff bool) (HubState, error)
	HostPlan(ctx context.Context) (HostPlanJSON, error)
	History(ctx context.Context, limit int) (HistoryJSON, error)
	HistoryShow(ctx context.Context, id string) (HistoryShowJSON, error)
	// Regrants are, per event of ids, the items whose approval undoing it
	// gives back (events that give none, or are not recorded, are left
	// out). One call reads the history once.
	Regrants(ctx context.Context, ids []string) (map[string][]string, error)
	// Doctor runs the probes of scope: only when asked (Params.Fetch).
	Doctor(ctx context.Context, scope string) ([]DoctorResult, error)
	Settings(ctx context.Context) ([]SettingJSON, error)
	// GitStatus is the short git status of dir (read-only git; a dir that
	// is no repository has none).
	GitStatus(ctx context.Context, dir string) (GitInfo, error)
	// Cockpit is project p's DevLog cockpit note (none: no Path).
	Cockpit(ctx context.Context, p workspace.Project) (Cockpit, error)
	// Daily is today's DevLog daily (none: not Found).
	Daily(ctx context.Context) (Daily, error)
	Now() time.Time
}

// WorkspaceData is what the Workspaces screen and the Now line read: the
// config, the tmux snapshot (SnapErr when it could not be read; the config
// is still there), the plan, the extras only --prune would remove, and the
// sessions cairn does not manage.
type WorkspaceData struct {
	WS        *Workspace
	Snap      tmux.Snapshot
	SnapErr   error
	Ops       []reconcile.Op
	Unmanaged []tmux.Session
	// Prune are the kill ops plan --prune would add (idle extras); they are
	// never offered as a key, only named as a command in the plan.
	Prune []reconcile.Op
}

// TasksData is what the Tasks screen reads: the tasks, every conversation
// (archived ones too), each conversation's state word as agents uses it
// (StateOf, stopped when its tool's lock is dead, archived when archived),
// and which project sessions run (known only when SnapErr is nil).
type TasksData struct {
	Tasks    []task.Task
	Convs    []conv.Conversation
	States   map[string]string
	Sessions map[string]bool
	SnapErr  error
	// AccountTools are the tools with accounts (the switch key).
	AccountTools map[string]bool
	// Titles are the title and transcript time of each conversation whose
	// transcript is found (ConvTitles); see Label and LastActive.
	Titles map[string]index.TitleInfo
	// Roots are the implicit project roots of the conversations with a
	// working directory (ImplicitRoots), by conversation id.
	Roots map[string]string
	// Seen are the read marks (seen.go), by conversation id.
	Seen map[string]time.Time
	// Observed are the conversations whose state in States was observed
	// from a running process (ObservedStates), not tracked by cairn.
	Observed map[string]bool
	// Ctx is the context health of each conversation with a transcript
	// (ConvCtxs).
	Ctx map[string]ConvCtx
	// Routes is what account routing reads (route.go); nil without tools
	// with accounts.
	Routes *Routes
}

// ErrTmuxUnavailable wraps a tmux client that could not be made (tmux is
// not installed).
var ErrTmuxUnavailable = errors.New(TmuxNotFound)

func isNoTmux(err error) bool { return errors.Is(err, ErrTmuxUnavailable) }

// CheckID applies the project id slug rule before any path is built from
// id.
func CheckID(id string) error {
	for _, fe := range (workspace.Project{ID: id}).Validate() {
		if fe.Key == "id" {
			return fmt.Errorf("invalid project id: %s", fe.Msg)
		}
	}
	return nil
}

// maxProjectFile bounds the project file a detail shows.
const maxProjectFile = 1 << 20

// NewSource is the real Source over e. Reads never start a tool: only
// Usage (ccusage), Doctor (the probes), ChangedFiles and Changes
// (read-only git) do,
// and only when called.
func NewSource(e Env) Source { return realSource{e: e} }

type realSource struct{ e Env }

func (s realSource) Now() time.Time {
	if s.e.Now != nil {
		return s.e.Now()
	}
	return time.Now()
}

// snapshot reads e's tmux server.
func (s realSource) snapshot(ctx context.Context) (Tmux, tmux.Snapshot, error) {
	if s.e.NewTmux == nil {
		return nil, tmux.Snapshot{}, ErrTmuxUnavailable
	}
	t, err := s.e.NewTmux(s.e.Socket)
	if err != nil {
		return nil, tmux.Snapshot{}, fmt.Errorf("%w: %v", ErrTmuxUnavailable, err)
	}
	snap, err := t.Snapshot(ctx)
	if err == nil {
		err = ctx.Err()
	}
	return t, snap, err
}

func (s realSource) Workspace(ctx context.Context) (WorkspaceData, error) {
	ws, err := LoadWorkspace(s.e)
	if err != nil {
		return WorkspaceData{}, err
	}
	d := WorkspaceData{WS: ws}
	t, snap, err := s.snapshot(ctx)
	if cancelled(err) {
		return WorkspaceData{}, err
	}
	if err != nil {
		d.SnapErr = err
		return d, nil
	}
	d.Snap = snap
	d.Ops = reconcile.Plan(ws.Projects, snap, reconcile.Options{PaneIdle: t.PaneIdle})
	for _, op := range reconcile.Plan(ws.Projects, snap, reconcile.Options{Prune: true, PaneIdle: t.PaneIdle}) {
		if op.Kind == reconcile.KindKillPane || op.Kind == reconcile.KindKillWindow {
			d.Prune = append(d.Prune, op)
		}
	}
	d.Unmanaged = capture.Unmanaged(snap)
	return d, nil
}

func (s realSource) ProjectFile(_ context.Context, id string) (string, []byte, error) {
	if err := CheckID(id); err != nil {
		return "", nil, err
	}
	path := filepath.Join(s.e.Dirs.Config, "projects", id+".toml")
	b, _, err := s.e.Root.ReadFileBeneath(filepath.Dir(path), filepath.Base(path), maxProjectFile)
	return path, b, err
}

func (s realSource) Tasks(ctx context.Context) (TasksData, error) {
	ts, err := LoadTasks(s.e, io.Discard)
	if err != nil {
		return TasksData{}, err
	}
	st := AgentStore(s.e.Dirs, s.e.Root)
	cs, err := st.List(conv.Filter{Archived: true})
	if err != nil {
		return TasksData{}, err
	}
	d := TasksData{Tasks: ts, Convs: cs, States: map[string]string{}, Sessions: map[string]bool{}, AccountTools: map[string]bool{}}
	if as, _, err := adapter.Load(s.e.Root, s.e.Dirs); err == nil {
		for _, a := range as {
			d.AccountTools[a.Name] = a.HasAccounts()
		}
	}
	for _, c := range cs {
		d.States[c.ID] = ConvState(st, c)
	}
	cfg, _ := s.config() // a broken cairn.toml: no defaults, no hints
	d.Routes = LoadRoutes(s.e, cfg, d.AccountTools, s.Now())
	d.Titles = ConvTitles(s.e, cs)
	d.Observed = map[string]bool{}
	for id, state := range ObservedStates(ctx, s.e, cs, d.States, d.Titles, s.Now()) {
		d.States[id], d.Observed[id] = state, true
	}
	d.Ctx = convCtxs(s.e, cs, d.Titles, RefreshCtxBudget)
	d.Roots = ImplicitRoots(s.e.Root, s.e.Dirs.Home, cs)
	d.Seen = ReadSeen(s.e.Root, s.e.Dirs)
	_, snap, err := s.snapshot(ctx)
	if cancelled(err) {
		return TasksData{}, err
	}
	d.SnapErr = err
	for _, ses := range snap.Sessions {
		if ses.Key != "" {
			d.Sessions[ses.Key] = true
		}
	}
	return d, nil
}

func (s realSource) Agents(ctx context.Context) (AgentsStatus, error) {
	if err := ctx.Err(); err != nil {
		return AgentsStatus{}, err
	}
	return ReadAgentsStatus(AgentStore(s.e.Dirs, s.e.Root), true)
}

func (s realSource) AllAgents(ctx context.Context) (AgentsStatus, error) {
	if err := ctx.Err(); err != nil {
		return AgentsStatus{}, err
	}
	return ReadAgentsStatus(AgentStore(s.e.Dirs, s.e.Root), false)
}

func (s realSource) TaskList(ctx context.Context) ([]TaskRow, error) {
	ts, err := LoadTasks(s.e, io.Discard)
	if err != nil {
		return nil, err
	}
	cs, err := AgentStore(s.e.Dirs, s.e.Root).List(conv.Filter{})
	if err != nil {
		return nil, err
	}
	return TaskRows(s.e, ts, cs, "", ""), ctx.Err()
}

func (s realSource) ConversationList(ctx context.Context, archived bool) ([]ConvJSON, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return Conversations(s.e, conv.Filter{Archived: archived})
}

// ConvState is c's state word as agents uses it: archived when archived,
// stopped when a live state's tool lock is dead.
func ConvState(st conv.Store, c conv.Conversation) string {
	if c.ArchivedAt != nil || c.State == conv.StateArchived {
		return conv.StateArchived
	}
	state := StateOf(c)
	if LiveState(state) && !st.LockLive(c.Tool, "cairn-"+c.ID) {
		return conv.StateStopped
	}
	return state
}

func (s realSource) Usage(ctx context.Context, by string) (UsageJSON, error) {
	return Usage(ctx, s.e, by)
}

func (s realSource) Transcript(_ context.Context, convID string, n int) (TailJSON, error) {
	c, a, err := s.convAdapter(convID)
	if err != nil {
		return TailJSON{}, err
	}
	return TranscriptTail(s.e, a, c, n)
}

func (s realSource) Chat(_ context.Context, convID string, before int64, n int) (ChatJSON, error) {
	c, a, err := s.convAdapter(convID)
	if err != nil {
		return ChatJSON{}, err
	}
	return ConvChat(s.e, a, c, before, n)
}

func (s realSource) MarkSeen(_ context.Context, convID string) error {
	return MarkSeen(s.e.Root, s.e.Dirs, convID, s.Now())
}

func (s realSource) TranscriptStamp(_ context.Context, convID string) (string, error) {
	c, a, err := s.convAdapter(convID)
	if err != nil {
		return "", err
	}
	path, err := LocateTranscript(s.e, a, c)
	if err != nil {
		return "", nil
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return "", nil
	}
	return strconv.FormatInt(fi.Size(), 10) + "@" + strconv.FormatInt(fi.ModTime().UnixNano(), 10), nil
}

// convAdapter is conversation convID and the adapter of its tool.
func (s realSource) convAdapter(convID string) (conv.Conversation, adapter.Adapter, error) {
	c, ok, err := AgentStore(s.e.Dirs, s.e.Root).Get(convID)
	if err != nil {
		return c, adapter.Adapter{}, err
	}
	if !ok {
		return c, adapter.Adapter{}, fmt.Errorf("no conversation %s", Safe(convID))
	}
	as, _, err := adapter.Load(s.e.Root, s.e.Dirs)
	if err != nil {
		return c, adapter.Adapter{}, err
	}
	var a adapter.Adapter
	for _, x := range as {
		if x.Name == c.Tool {
			a = x
		}
	}
	return c, a, nil
}

func (s realSource) ChangedFiles(ctx context.Context, t task.Task) ([]string, error) {
	if len(t.Repos) == 0 {
		return nil, nil
	}
	r := s.e.GitRunner
	if r == nil {
		r = ReadGitRunner()
	}
	files := ChangedFiles(task.Git{R: r, Dir: t.Repos[0].Repo, Ctx: ctx}, t)
	return files, ctx.Err()
}

// config is the merged configuration, as the CLI loads it.
func (s realSource) config() (*config.Config, error) {
	cfg, _, err := config.Load(fsx.Root{Dir: "/"}, s.e.Dirs, s.e.Getenv)
	return cfg, err
}

func (s realSource) knowledge() (*Knowledge, error) {
	cfg, err := s.config()
	if err != nil {
		return nil, err
	}
	return LoadKnowledge(s.e, cfg)
}

func (s realSource) Notes(ctx context.Context, f knowledge.Filter) ([]knowledge.Summary, []knowledge.Skip, error) {
	k, err := s.knowledge()
	if err != nil {
		return nil, nil, err
	}
	hits, rep, err := k.Store.Search(ctx, knowledge.Query{Filter: f})
	if err != nil {
		return nil, nil, err
	}
	out := make([]knowledge.Summary, len(hits))
	for i, h := range hits {
		out[i] = h.Summary
	}
	return out, knowledge.RedactedSkips(rep.Skipped), nil
}

func (s realSource) Staleness(ctx context.Context, f knowledge.Filter) (KnowledgeStatusJSON, error) {
	k, err := s.knowledge()
	if err != nil {
		return KnowledgeStatusJSON{}, err
	}
	sums, rep, err := k.Store.StatusReport(ctx, f)
	if err != nil {
		return KnowledgeStatusJSON{}, err
	}
	return KnowledgeStatusJSONOf(sums, rep.Skipped), nil
}

func (s realSource) FindNotes(ctx context.Context, words string) (KnowledgeJSON, error) {
	k, err := s.knowledge()
	if err != nil {
		return KnowledgeJSON{}, err
	}
	hits, rep, err := k.Store.Search(ctx, knowledge.Query{Words: words})
	if err != nil {
		return KnowledgeJSON{}, err
	}
	return KnowledgeJSONOf(hits, rep.Skipped), nil
}

func (s realSource) NotesRoot(_ context.Context) (string, error) {
	k, err := s.knowledge()
	if err != nil {
		return "", err
	}
	return k.Store.Root.Path, nil
}

// Note is the note with its body redacted, as knowledge show --json.
func (s realSource) Note(ctx context.Context, ref string) (knowledge.Note, error) {
	k, err := s.knowledge()
	if err != nil {
		return knowledge.Note{}, err
	}
	return k.Store.Get(ctx, ref)
}

// Hub is config status (user items), its diffs redacted as config diff
// --json.
func (s realSource) Hub(ctx context.Context, withDiff bool) (HubState, error) {
	cfg, err := s.config()
	if err != nil {
		return HubState{}, err
	}
	h, err := LoadHub(s.e, cfg)
	if err != nil {
		return HubState{}, err
	}
	return HubStatusOf(ctx, h, "", withDiff)
}

func (s realSource) HostPlan(ctx context.Context) (HostPlanJSON, error) {
	if s.e.HostPlan == nil {
		return HostPlanJSON{}, errors.New("host plan is not available")
	}
	return s.e.HostPlan(ctx)
}

// history is the history store for reading (no lock, no undo roots).
func (s realSource) history() history.Store {
	return history.Store{Root: s.e.Root, Path: filepath.Join(s.e.Dirs.State, "history.jsonl")}
}

func (s realSource) History(_ context.Context, limit int) (HistoryJSON, error) {
	all, err := s.history().List(0)
	if err != nil {
		return HistoryJSON{}, err
	}
	return HistoryOf(all, limit), nil
}

func (s realSource) HistoryShow(_ context.Context, id string) (HistoryShowJSON, error) {
	h := s.history()
	e, err := h.Get(id)
	if err != nil {
		return HistoryShowJSON{}, err
	}
	all, err := h.List(0)
	if err != nil {
		return HistoryShowJSON{}, err
	}
	return HistoryShowOf(e, history.UndoneIDs(all)[e.ID], LatestUndoable(all) == e.ID), nil
}

func (s realSource) Regrants(_ context.Context, ids []string) (map[string][]string, error) {
	out := map[string][]string{}
	if len(ids) == 0 {
		return out, nil
	}
	all, err := s.history().List(0)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	for _, e := range all {
		if !want[e.ID] {
			continue
		}
		if keys := confighub.RegrantedByUndo(e); len(keys) > 0 {
			out[e.ID] = SafeAll(keys)
		}
	}
	return out, nil
}

func (s realSource) Doctor(ctx context.Context, scope string) ([]DoctorResult, error) {
	if s.e.Doctor == nil {
		return nil, errors.New("doctor is not available")
	}
	rs, err := s.e.Doctor(ctx, scope)
	if err != nil {
		return nil, err
	}
	return DoctorJSON(rs), nil
}

func (s realSource) Settings(_ context.Context) ([]SettingJSON, error) {
	if s.e.Settings == nil {
		return nil, errors.New("settings are not available")
	}
	return s.e.Settings()
}
