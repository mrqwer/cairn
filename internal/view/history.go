package view

import (
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"github.com/mrqwer/cairn/v4/internal/history"
	"github.com/mrqwer/cairn/v4/internal/ui"
)

// OriginFromEnv is the history origin a child of the terminal UI, the web
// dashboard or a tmux hook records: $CAIRN_ORIGIN when it is exactly
// "tui", "web" or "tmux", else "" (the CLI's own events carry none).
func OriginFromEnv(getenv func(string) string) string {
	switch v := getenv("CAIRN_ORIGIN"); v {
	case "tui", "web", "tmux":
		return v
	}
	return ""
}

// HistoryJSON is the output of history --json.
type HistoryJSON struct {
	Events []HistoryEvent `json:"events"`
}

// HistoryEvent is one recorded change. Undone marks an event an undo event
// reverted; Latest marks the event a bare cairn undo would undo.
type HistoryEvent struct {
	ID      string    `json:"id"`
	TS      time.Time `json:"ts"`
	Kind    string    `json:"kind"`
	Summary string    `json:"summary"`
	Origin  string    `json:"origin"`
	Undone  bool      `json:"undone"`
	Latest  bool      `json:"latest"`
}

// HistoryShowJSON is the output of history show --json: the event and the
// redacted diff of each file. Snapshots are never part of it.
type HistoryShowJSON struct {
	HistoryEvent
	Files []HistoryFileJSON `json:"files"`
}

// HistoryFileJSON is one file of an event with its redacted diff.
type HistoryFileJSON struct {
	Path string `json:"path"`
	Diff string `json:"diff"`
}

// LatestUndoable is the id a bare cairn undo undoes among evs (newest
// first): the newest event that is neither an undo nor a restore and is not
// undone; "" when there is none.
func LatestUndoable(evs []history.Event) string {
	id, damaged := latestUndoable(evs)
	if damaged {
		return ""
	}
	return id
}

// DamagedStop is the id of the damaged event a bare undo stops at ("" when
// none stops it).
func DamagedStop(evs []history.Event) string {
	if id, damaged := latestUndoable(evs); damaged {
		return id
	}
	return ""
}

// latestUndoable is the newest event a bare undo would undo, or the damaged
// event it stops at first (damaged true): never past one to an older event.
func latestUndoable(evs []history.Event) (string, bool) {
	undone := history.UndoneIDs(evs)
	for _, e := range evs {
		if e.Kind == history.KindDamaged {
			return e.ID, true
		}
		if e.Kind != history.KindUndo && e.Kind != history.KindRestore && !history.RecordOnly(e.Kind) && !undone[e.ID] {
			return e.ID, false
		}
	}
	return "", false
}

// historyEvent is e as listed, every string Safe.
func historyEvent(e history.Event, undone, latest bool) HistoryEvent {
	return HistoryEvent{ID: Safe(e.ID), TS: e.TS, Kind: Safe(e.Kind), Summary: Safe(e.Summary),
		Origin: Safe(e.Origin), Undone: undone, Latest: latest}
}

// HistoryOf lists evs (every event, newest first) for history --json, at
// most limit of them (limit <= 0: all). Undone and Latest are judged over
// all of evs.
func HistoryOf(evs []history.Event, limit int) HistoryJSON {
	undone := history.UndoneIDs(evs)
	latest := LatestUndoable(evs)
	out := HistoryJSON{Events: []HistoryEvent{}}
	for i, e := range evs {
		if limit > 0 && i >= limit {
			break
		}
		out.Events = append(out.Events, historyEvent(e, undone[e.ID], e.ID == latest))
	}
	return out
}

// HistoryShowOf is history show --json of e. Each file's snapshots are
// shown only as their redacted diff.
func HistoryShowOf(e history.Event, undone, latest bool) HistoryShowJSON {
	out := HistoryShowJSON{HistoryEvent: historyEvent(e, undone, latest), Files: []HistoryFileJSON{}}
	for _, f := range e.Files {
		out.Files = append(out.Files, HistoryFileJSON{Path: ui.SafeLine(f.Path), Diff: ui.SafeText(history.RedactedDiff(f, index.Redact))})
	}
	return out
}
