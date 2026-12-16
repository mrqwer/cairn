package view

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
)

// TaskRow is one task in task ls --json.
type TaskRow struct {
	ID            string    `json:"id"`
	Title         string    `json:"title"`
	Slug          string    `json:"slug"`
	Project       string    `json:"project"`
	Status        string    `json:"status"`
	Isolation     string    `json:"isolation"`
	Repo          string    `json:"repo"`
	Branch        string    `json:"branch"`
	Worktree      string    `json:"worktree"`
	Conversations int       `json:"conversations"`
	CreatedAt     time.Time `json:"created_at"`
}

// LoadTasks reads the task files; a broken one is reported on warn.
func LoadTasks(e Env, warn io.Writer) ([]task.Task, error) {
	ts, lerrs, err := task.Load(e.Root, e.Dirs)
	for _, le := range lerrs {
		_, _ = fmt.Fprintf(warn, "skipped %s\n", le.Error())
	}
	return ts, err
}

// TaskRows is task ls --json ([] when none): the tasks of ts in project
// and with status (each "" for any), with the number of convs per task.
func TaskRows(_ Env, ts []task.Task, convs []conv.Conversation, project, status string) []TaskRow {
	n := map[string]int{}
	for _, c := range convs {
		n[c.Task]++
	}
	rows := []TaskRow{}
	for _, t := range ts {
		if (project != "" && t.Project != project) || (status != "" && t.Status != status) {
			continue
		}
		r := t.Repos[0]
		rows = append(rows, TaskRow{ID: t.ID, Title: t.Title, Slug: t.Slug, Project: t.Project, Status: t.Status,
			Isolation: t.Isolation, Repo: r.Repo, Branch: r.Branch, Worktree: r.Worktree, Conversations: n[t.ID], CreatedAt: t.CreatedAt})
	}
	return rows
}

// QuoteArgv renders argv for display, quoting what a shell would split. It
// is the one shell-display quoting of every surface: the CLI, the footer,
// the command log and the web command blocks.
func QuoteArgv(argv []string) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		if a == "" || strings.ContainsFunc(a, func(r rune) bool { return r <= ' ' || strings.ContainsRune(`'"\$;&|<>()*?[]#~!{}`+"`", r) }) {
			a = strconv.Quote(a)
		}
		out[i] = a
	}
	return strings.Join(out, " ")
}
