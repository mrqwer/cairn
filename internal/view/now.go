package view

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// NowPart is one part of the Now line: its text, the screen it leads to
// and its tone.
type NowPart struct {
	Text   string
	Screen ScreenID
	Tone   Tone
}

// Now is the line under the nav on every screen: what needs the user.
type Now struct{ Parts []NowPart }

// String is the parts joined with " · ", or "all quiet".
func (n Now) String() string {
	if len(n.Parts) == 0 {
		return AllQuiet
	}
	ts := make([]string, len(n.Parts))
	for i, p := range n.Parts {
		ts[i] = p.Text
	}
	return strings.Join(ts, " · ")
}

// DoctorVerdict is the last doctor run of this process: its header word
// (all ok, needs attention, broken), when it ran and how many checks
// failed (Crit) or warned (Warn), when known.
type DoctorVerdict struct {
	Word       string
	At         time.Time
	Crit, Warn int
}

// DoctorCounts are the failed and warning checks of a Doctor screen.
func DoctorCounts(s Screen) (crit, warn int) {
	for _, r := range s.Rows {
		switch r.State.Tone {
		case ToneCrit:
			crit++
		case ToneWarn:
			warn++
		}
	}
	return crit, warn
}

// Text is the verdict as the strip says it: "doctor 1 crit", "doctor 2
// warn", else "doctor " and its word.
func (d DoctorVerdict) Text() string {
	switch {
	case d.Crit > 0:
		return "doctor " + itoa(d.Crit) + " crit"
	case d.Warn > 0:
		return "doctor " + itoa(d.Warn) + " warn"
	}
	return "doctor " + d.Word
}

// NowInputs are the loads the Now line is made of; each loads on its own,
// and a nil one leaves its parts out.
type NowInputs struct {
	Agents    *AgentsStatus
	Workspace *WorkspaceData
	Tasks     *TasksData
	Stale     *int
	Hub       *HubState
	Doctor    *DoctorVerdict
	// Import is a background import's progress (nil: none running).
	Import *ImportProgress
	// NoNotes leaves out the DevLog daily part (the notes module is off).
	NoNotes bool
}

// Doctor verdict words (the Doctor screen's header pill).
const (
	VerdictOK        = "all ok"
	VerdictAttention = "needs attention"
	VerdictBroken    = "broken"
)

// VerdictTone is the tone of a doctor verdict word.
func VerdictTone(word string) Tone {
	switch word {
	case VerdictOK:
		return ToneOK
	case VerdictBroken:
		return ToneCrit
	}
	return ToneWarn
}

// NowLine is the Now line of in at now. The order is: waiting, working,
// projects to apply, sessions lost, stale notes, config items needing
// attention, the doctor verdict with its age. Empty parts are left out.
func NowLine(in NowInputs, now time.Time) Now {
	var n Now
	add := func(count int, one, many string, id ScreenID, tone Tone) {
		if count > 0 {
			n.Parts = append(n.Parts, NowPart{Text: ui.Plural(count, one, many), Screen: id, Tone: tone})
		}
	}
	if a := in.Agents; a != nil {
		add(a.Counts[conv.StateWaiting], "waiting for you", "waiting for you", ScreenTasks, ToneWarn)
		add(a.Counts[conv.StateWorking], "working", "working", ScreenTasks, ToneInfo)
	}
	if w := in.Workspace; w != nil && w.WS != nil && w.SnapErr == nil {
		add(projectsToApply(*w), "project to apply", "projects to apply", ScreenWorkspaces, ToneWarn)
	}
	if t := in.Tasks; t != nil {
		lost := 0
		for _, tk := range t.Tasks {
			if TaskPillOf(*t, tk).Word == WordSessionLost {
				lost++
			}
		}
		add(lost, "session lost", "sessions lost", ScreenTasks, ToneCrit)
	}
	if in.Stale != nil {
		add(*in.Stale, "stale note", "stale notes", ScreenKnowledge, ToneWarn)
	}
	if h := in.Hub; h != nil {
		add(hubAttention(*h), "config item needs attention", "config items need attention", ScreenConfig, ToneWarn)
	}
	if d := in.Doctor; d != nil {
		n.Parts = append(n.Parts, NowPart{Text: "doctor: " + d.Word + " (" + Age(now.Sub(d.At)) + " ago)",
			Screen: ScreenDoctor, Tone: VerdictTone(d.Word)})
	}
	return n
}

// projectsToApply counts the active projects with changes to apply.
func projectsToApply(w WorkspaceData) int {
	n := 0
	for _, p := range w.WS.Projects {
		if p.Status == workspace.StatusActive && changesOf(p.ID, w.Ops) > 0 {
			n++
		}
	}
	return n
}

// hubAttention counts the config items with a rendering that is neither in
// sync, released nor unsupported by its tool.
func hubAttention(h HubState) int {
	n := 0
	for _, it := range h.Report.Items {
		for _, r := range it.Renderings {
			if !HubSame(r.State) && r.State != confighub.StateUnsupported {
				n++
				break
			}
		}
	}
	return n
}

// StartScreen is the screen cairn ui opens on: Tasks when a conversation
// waits for the user, else Workspaces. It reads the agent records only
// (Source.Agents), never tmux, so it costs nothing before the first frame.
func StartScreen(ctx context.Context, src Source) ScreenID {
	st, err := src.Agents(ctx)
	if err == nil && st.Counts[conv.StateWaiting] > 0 {
		return ScreenTasks
	}
	return ScreenWorkspaces
}

// itoa is strconv.Itoa (short for the builders).
func itoa(n int) string { return strconv.Itoa(n) }
