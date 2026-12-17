package agents

import (
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	"github.com/mrqwer/cairn/v3/internal/agents/conv"
)

// Observed state (spec v3 §4.1, §14): a conversation cairn did not start
// (or whose cairn wrapper is gone) can still run, started by hand in a
// terminal. A process scan finds the tools' running processes, each is
// matched to one conversation, and the transcript's modification time
// says whether it works or idles. It is a heuristic, shown with a
// lighter glyph, never written to a record and never approvable: no hook
// reports a permission prompt of such a conversation.

// ToolProc is one running process of a tool, of this user.
type ToolProc struct {
	PID, PPID int
	// Tool is the adapter whose binary the process runs.
	Tool string
	// Cwd is its working directory ("" unknown).
	Cwd string
	// Args are its arguments after the program.
	Args []string
	// Conv is CAIRN_CONVERSATION of its environment ("" none or unknown):
	// the conversation cairn started it for.
	Conv string
	// Start is when it started (zero: unknown).
	Start time.Time
}

// ObservedWorkingFor is how recent a transcript write must be for an
// observed conversation to count as working; older, it idles.
const ObservedWorkingFor = time.Minute

// interpreters run a script named by their first non-option argument:
// such a process is the tool the script is named after (a tool installed
// with npm runs as node <dir>/codex.js).
var interpreters = map[string]bool{"node": true, "nodejs": true, "bun": true, "deno": true, "python": true, "python3": true}

// ToolOf is the tool a process runs, by its argv: the adapter whose
// binary's base name is the program's (or the script's an interpreter
// runs), with or without its extension; "" for none.
func ToolOf(as []adapter.Adapter, argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	name := filepath.Base(argv[0])
	if interpreters[strings.TrimRight(name, "0123456789.")] {
		name = ""
		for _, a := range argv[1:] {
			if !strings.HasPrefix(a, "-") {
				name = filepath.Base(a)
				break
			}
		}
	}
	bare := strings.TrimSuffix(name, filepath.Ext(name))
	for _, a := range as {
		if b := filepath.Base(a.Binary); a.Binary != "" && (name == b || bare == b) {
			return a.Name
		}
	}
	return ""
}

// dedupeProcs drops a process whose parent is a process of the same tool (a
// launcher script and the binary it runs are one tool).
func dedupeProcs(ps []ToolProc) []ToolProc {
	tool := map[int]string{}
	for _, p := range ps {
		tool[p.PID] = p.Tool
	}
	out := ps[:0:0]
	for _, p := range ps {
		if tool[p.PPID] != p.Tool {
			out = append(out, p)
		}
	}
	return out
}

// startSlack allows for a transcript written in the second before the
// process start was taken.
const startSlack = 2 * time.Second

// ObserveProcs matches procs to the conversations cs and returns the observed
// state (working or idle) of each conversation that runs but that cairn
// does not track (tracked false: no live cairn wrapper). A process is
// matched to the conversation named by its CAIRN_CONVERSATION, else by
// a native id among its arguments (a resume; the conversation's current
// id or one the tool gave it before), else to the conversation of
// its tool in its directory most recently active since the process
// started (several match: the newest; none active since: no match, as a
// fresh one not imported yet must not claim an old one). Each process and
// each conversation is matched once; archived conversations never.
// lastActive is a conversation's transcript time.
func ObserveProcs(cs []conv.Conversation, tracked func(conv.Conversation) bool, procs []ToolProc,
	lastActive func(conv.Conversation) time.Time, now time.Time) map[string]string {
	out := map[string]string{}
	var live []conv.Conversation
	for _, c := range cs {
		if !archived(c) {
			live = append(live, c)
		}
	}
	used := map[string]bool{}
	match := func(c conv.Conversation) {
		used[c.ID] = true
		if tracked(c) {
			return
		}
		out[c.ID] = conv.StateIdle
		if now.Sub(lastActive(c)) < ObservedWorkingFor {
			out[c.ID] = conv.StateWorking
		}
	}
	ps := slices.Clone(dedupeProcs(procs))
	slices.SortStableFunc(ps, func(a, b ToolProc) int { return a.PID - b.PID })
	rest := ps[:0:0]
	// The sure matches first, so a directory match never takes theirs.
	for _, p := range ps {
		i := slices.IndexFunc(live, func(c conv.Conversation) bool {
			if used[c.ID] || c.Tool != p.Tool {
				return false
			}
			return p.Conv != "" && c.ID == p.Conv || p.Conv == "" && resumes(p, c)
		})
		switch {
		case i >= 0:
			match(live[i])
		case p.Conv == "":
			rest = append(rest, p)
		}
	}
	for _, p := range rest {
		if p.Cwd == "" {
			continue
		}
		best := -1
		for i, c := range live {
			if used[c.ID] || c.Tool != p.Tool || filepath.Clean(c.Cwd) != filepath.Clean(p.Cwd) {
				continue
			}
			at := lastActive(c)
			if !p.Start.IsZero() && at.Before(p.Start.Add(-startSlack)) {
				continue
			}
			if best < 0 || at.After(lastActive(live[best])) {
				best = i
			}
		}
		if best >= 0 {
			match(live[best])
		}
	}
	return out
}

// resumes reports whether p's arguments name one of c's native ids: the
// current one or an earlier one (a process started with --resume <old>
// keeps that argument after the tool moved the record to a new id).
func resumes(p ToolProc, c conv.Conversation) bool {
	if c.NativeID != "" && slices.Contains(p.Args, c.NativeID) {
		return true
	}
	return slices.ContainsFunc(c.PriorNativeIDs, func(id string) bool { return id != "" && slices.Contains(p.Args, id) })
}
