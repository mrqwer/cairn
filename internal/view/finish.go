package view

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/agents/task"
	"github.com/mrqwer/cairn/v4/internal/execx"
	"github.com/mrqwer/cairn/v4/internal/ui"
)

// MaxChangedFiles bounds changed_files of a finish preview; the rest is
// one "… N more" entry.
const MaxChangedFiles = 200

// FinishPreviewJSON is cairn task finish --dry-run --json: every step the
// finish would run, what it would lose (needs_force), why it cannot run
// (blocked), the branch's commits and the files the task changed. Building
// it takes no lock and changes nothing.
type FinishPreviewJSON struct {
	Task         string           `json:"task"`
	Slug         string           `json:"slug"`
	Mode         string           `json:"mode"`
	Steps        []FinishStepJSON `json:"steps"`
	Loss         []string         `json:"loss"`
	Blocked      []string         `json:"blocked"`
	Unmerged     []string         `json:"unmerged"`
	Unpushed     []string         `json:"unpushed"`
	ChangedFiles []string         `json:"changed_files"`
	NeedsForce   bool             `json:"needs_force"`
}

// FinishStepJSON is one step of a finish preview.
type FinishStepJSON struct {
	Text        string `json:"text"`
	NotUndoable bool   `json:"not_undoable"`
}

// RunningBlocks is a sentence per conversation of cs whose tool runs (its
// conversation lock looks held): a finish refuses while any does.
func RunningBlocks(s conv.Store, cs []conv.Conversation) []string {
	var out []string
	for _, c := range cs {
		if s.LockLive(c.Tool, "cairn-"+c.ID) || (c.NativeID != "" && s.LockLive(c.Tool, c.NativeID)) {
			out = append(out, fmt.Sprintf("conversation %s is running", ConvTitle(c)))
		}
	}
	return out
}

// FinishPreview is the preview of finishing t with plan p (from
// task.PlanWith, or task.Plan with task.ModeCleanup for a finished task).
// blocked are the caller's refusals (running conversations, settings) put
// before the plan's own. Changed files are read with g.
func FinishPreview(g task.Git, t task.Task, p task.FinishPlan, blocked []string) FinishPreviewJSON {
	out := FinishPreviewJSON{Task: ui.SafeLine(t.ID), Slug: ui.SafeLine(t.Slug), Mode: ui.SafeLine(p.Mode),
		Steps: []FinishStepJSON{}, Loss: nonNil(SafeAll(p.Loss)), Blocked: nonNil(SafeAll(append(append([]string(nil), blocked...), p.Blocked...))),
		Unmerged: nonNil(SafeAll(p.Unmerged)), Unpushed: nonNil(SafeAll(p.Unpushed)), ChangedFiles: ChangedFiles(g, t),
		NeedsForce: len(p.Loss) > 0}
	for _, s := range p.Steps {
		out.Steps = append(out.Steps, FinishStepJSON{Text: ui.SafeLine(s.Text), NotUndoable: s.Irreversible})
	}
	return out
}

// ChangedFiles are the files task t changed: its branch since the base
// (base...branch) and what is uncommitted in its checkout (the worktree,
// else the main checkout), sorted and unique, at most MaxChangedFiles then
// "… N more". What git cannot tell (a branch already gone) is left out.
func ChangedFiles(g task.Git, t task.Task) []string {
	r := t.Repos[0]
	set := map[string]bool{}
	base := r.BaseCommit
	if base == "" {
		base = r.Base
	}
	if fs, err := g.ChangedFiles(base, r.Branch); err == nil {
		for _, f := range fs {
			set[ui.SafeLine(f)] = true
		}
	}
	dir := r.Repo
	if r.Worktree != "" {
		dir = r.Worktree
	}
	if _, err := os.Lstat(dir); err == nil {
		if fs, err := g.Dirty(dir); err == nil {
			for _, f := range fs {
				set[ui.SafeLine(f)] = true
			}
		}
	}
	all := make([]string, 0, len(set))
	for f := range set {
		all = append(all, f)
	}
	sort.Strings(all)
	if len(all) > MaxChangedFiles {
		n := len(all) - MaxChangedFiles
		all = append(all[:MaxChangedFiles], fmt.Sprintf("… %d more", n))
	}
	return all
}

func nonNil(ss []string) []string {
	if ss == nil {
		return []string{}
	}
	return ss
}

// GitReadTimeout bounds each git command a screen runs.
const GitReadTimeout = 10 * time.Second

// GitReader runs git for reading only: each command bounded by Timeout and
// stopped with SIGTERM, so git cleans up after itself.
type GitReader struct {
	OS      execx.OSRunner
	Timeout time.Duration
}

func (g GitReader) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, g.Timeout)
	defer cancel()
	return g.OS.Run(ctx, name, args...)
}

// ReadGitRunner is the git of a task detail: the caller's environment
// without the variables that point git at another repository, plus
// GIT_OPTIONAL_LOCKS=0 (git status never refreshes the index) and no
// prompt for credentials.
func ReadGitRunner() GitReader {
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY",
			"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_PREFIX", "GIT_OPTIONAL_LOCKS", "GIT_TERMINAL_PROMPT":
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	return GitReader{OS: execx.OSRunner{Env: env, Interrupt: syscall.SIGTERM}, Timeout: GitReadTimeout}
}
