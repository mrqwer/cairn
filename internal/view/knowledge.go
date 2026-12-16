package view

import (
	"fmt"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/knowledge"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Knowledge is what the knowledge reads run on: the workspace and the
// note store over the configured root.
type Knowledge struct {
	Dirs  xdg.Dirs
	WS    *Workspace
	Store knowledge.Store
}

// LoadKnowledge loads the workspace and opens the note store of cfg.
func LoadKnowledge(e Env, cfg *config.Config) (*Knowledge, error) {
	ws, err := LoadWorkspace(e)
	if err != nil {
		return nil, err
	}
	st, err := knowledge.NewStore(ws.Dirs, cfg.Knowledge, KnowledgeProjects(ws, e.Root))
	if err != nil {
		return nil, fmt.Errorf("knowledge.root: %w", err)
	}
	return &Knowledge{Dirs: ws.Dirs, WS: ws, Store: st}, nil
}

// KnowledgeProjects are the registered projects with the worktrees of their
// tasks, so notes of a task checkout belong to the project.
func KnowledgeProjects(w *Workspace, root fsx.Root) []knowledge.Project {
	var out []knowledge.Project
	idx := map[string]int{}
	for _, p := range w.Projects {
		idx[p.ID] = len(out)
		out = append(out, knowledge.Project{ID: p.ID, Root: p.Root, Dirs: append([]string(nil), p.Dirs...)})
	}
	if ts, _, err := task.Load(root, w.Dirs); err == nil {
		for _, t := range ts {
			i, ok := idx[t.Project]
			if !ok {
				continue
			}
			for _, r := range t.Repos {
				if r.Worktree != "" {
					out[i].Worktrees = append(out[i].Worktrees, r.Worktree)
				}
			}
		}
	}
	return out
}

// KnowledgeJSON is the output of knowledge find|ls --json.
type KnowledgeJSON struct {
	Hits    []knowledge.Hit  `json:"hits"`
	Skipped []knowledge.Skip `json:"skipped"`
}

// KnowledgeJSONOf is find|ls --json: hits ([] when none) and the skipped
// notes with their reasons redacted.
func KnowledgeJSONOf(hits []knowledge.Hit, skipped []knowledge.Skip) KnowledgeJSON {
	if hits == nil {
		hits = []knowledge.Hit{}
	}
	return KnowledgeJSON{Hits: hits, Skipped: knowledge.RedactedSkips(skipped)}
}

// StatusCounts are the totals of knowledge status.
type StatusCounts struct{ Notes, Stale, Unknown int }

// CountStatus: Notes is every evaluated note; Stale counts notes with a
// changed, moved or deleted anchor, Unknown notes with an anchor that
// cannot be checked (a note can be in both).
func CountStatus(sums []knowledge.Summary) StatusCounts {
	c := StatusCounts{Notes: len(sums)}
	for _, s := range sums {
		hard, unk := false, false
		for _, a := range s.Anchors {
			switch a.State {
			case knowledge.StateChanged, knowledge.StateMoved, knowledge.StateDeleted:
				hard = true
			case knowledge.StateUnknown:
				unk = true
			}
		}
		if hard {
			c.Stale++
		}
		if unk {
			c.Unknown++
		}
	}
	return c
}

// KnowledgeStatusJSON is the output of knowledge status --json.
type KnowledgeStatusJSON struct {
	Notes   int                 `json:"notes"`
	Stale   int                 `json:"stale"`
	Unknown int                 `json:"unknown"`
	Count   int                 `json:"skipped_count"`
	Skipped []knowledge.Skip    `json:"skipped"`
	Items   []knowledge.Summary `json:"items"`
}

// StaleItems are the notes of sums with at least one stale anchor.
func StaleItems(sums []knowledge.Summary) []knowledge.Summary {
	var items []knowledge.Summary
	for _, s := range sums {
		for _, a := range s.Anchors {
			if knowledge.IsStale(a.State) {
				items = append(items, s)
				break
			}
		}
	}
	return items
}

// KnowledgeStatusJSONOf is knowledge status --json: the counts, the
// skipped notes (reasons redacted) and the stale notes, arrays never null.
func KnowledgeStatusJSONOf(sums []knowledge.Summary, skipped []knowledge.Skip) KnowledgeStatusJSON {
	c := CountStatus(sums)
	items := StaleItems(sums)
	if items == nil {
		items = []knowledge.Summary{}
	}
	return KnowledgeStatusJSON{c.Notes, c.Stale, c.Unknown, len(skipped),
		append([]knowledge.Skip{}, knowledge.RedactedSkips(skipped)...), items}
}

// FixCommand is what repairs a stale note: confirm re-bases it, but an
// anchor cairn cannot read or place needs the note edited.
func FixCommand(s knowledge.Summary) string {
	verb := "confirm"
	for _, a := range s.Anchors {
		if knowledge.IsStale(a.State) && (a.Why == "unreadable anchor" || strings.HasPrefix(a.Why, "unknown project") || a.Why == "no project") {
			verb = "edit"
		}
	}
	return "cairn note " + verb + " " + QuoteArgv([]string{s.Ref})
}
