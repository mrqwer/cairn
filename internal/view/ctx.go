package view

import (
	"context"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents"
	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/agents/index"
)

// Context health (spec v3 §8.4) and observed state (§4.1) as every
// surface shows them.

// Context use thresholds: the CTX column is amber from CtxWarn and red
// from CtxCrit percent; a notification goes out once at CtxNotify.
const (
	CtxWarn   = 80
	CtxCrit   = 95
	CtxNotify = 90
)

// ConvCtx is a conversation's context health.
type ConvCtx struct {
	// Pct is the last input as a percentage of the model's window; it
	// means something only when Known.
	Pct    int
	Tokens int64
	Window int64
	Model  string
	// Compactions and LastCompact: how often and when last the context
	// was compacted.
	Compactions int
	LastCompact time.Time
	// Path and SummaryAt locate the last compaction summary
	// (index.CtxSummary).
	Path      string
	SummaryAt int64
}

// Known reports whether the context use is known: the last input and
// the model's window are (the zero ConvCtx is unknown).
func (c ConvCtx) Known() bool { return c.Tokens > 0 && c.Window > 0 }

// CtxCell is the CTX column: "73%", or "" when unknown.
func (c ConvCtx) CtxCell() string {
	if !c.Known() {
		return ""
	}
	return strconv.Itoa(c.Pct) + "%"
}

// CompactCell is the ⟲ column: "⟲2", or "" when never compacted.
func (c ConvCtx) CompactCell() string {
	if c.Compactions == 0 {
		return ""
	}
	return "⟲" + strconv.Itoa(c.Compactions)
}

// CtxLine is the context health in one phrase: "ctx 73% ⟲2", "⟲1" when
// the use is unknown, "" when nothing is known.
func CtxLine(c ConvCtx) string {
	var parts []string
	if c.Known() {
		parts = append(parts, "ctx "+c.CtxCell())
	}
	if c.Compactions > 0 {
		parts = append(parts, c.CompactCell())
	}
	return strings.Join(parts, " ")
}

// Tone is the CTX column's colour: crit from CtxCrit, warn from CtxWarn.
func (c ConvCtx) Tone() Tone {
	switch {
	case !c.Known():
		return ToneIdle
	case c.Pct >= CtxCrit:
		return ToneCrit
	case c.Pct >= CtxWarn:
		return ToneWarn
	}
	return ToneIdle
}

// ConvCtxs reads the context health of each conversation of cs whose
// transcript titles found (ConvTitles), with its adapter's model windows
// (a model it does not list takes the window the transcript reports, as
// codex does). The transcripts of the ids the tool gave a conversation
// before (PriorNativeIDs) add their compactions. The transcripts are
// read incrementally, cached under the cache dir.
func ConvCtxs(e Env, cs []conv.Conversation, titles map[string]index.TitleInfo) map[string]ConvCtx {
	return convCtxs(e, cs, titles, 0)
}

// RefreshCtxBudget bounds the transcript bytes one refresh of the TUI
// or web (realSource.Tasks) reads for context health: about 0.2 s. The
// first refresh after an upgrade has gigabytes of old transcripts to
// read; they are read over the next refreshes, the live and most recent
// conversations first, and blank until then.
var RefreshCtxBudget int64 = 64 << 20

// convCtxs is ConvCtxs reading at most about budget bytes (0: no bound).
func convCtxs(e Env, cs []conv.Conversation, titles map[string]index.TitleInfo, budget int64) map[string]ConvCtx {
	as, _, err := adapter.Load(e.Root, e.Dirs)
	if err != nil {
		return map[string]ConvCtx{}
	}
	byName := map[string]adapter.Adapter{}
	for _, a := range as {
		byName[a.Name] = a
	}
	// Live conversations first, then by last activity: a bounded read
	// spends its budget on what is shown first.
	order := slices.Clone(cs)
	slices.SortStableFunc(order, func(a, b conv.Conversation) int {
		if x, y := archivedConv(a), archivedConv(b); x != y {
			if x {
				return 1
			}
			return -1
		}
		return titles[b.ID].LastActive.Compare(titles[a.ID].LastActive)
	})
	var fs []index.CtxFile
	for _, c := range order {
		ti, ok := titles[c.ID]
		a, known := byName[c.Tool]
		if !ok || !known || ti.Path == "" {
			continue
		}
		fs = append(fs, index.CtxFile{Key: c.ID, Path: ti.Path, Parser: a.History.Parser, MTime: ti.LastActive})
		for _, id := range c.PriorNativeIDs {
			ps, err := agents.TranscriptPaths(e.Root, e.Dirs.Home, a, id)
			if err == nil && len(ps) == 1 && ps[0] != ti.Path {
				fs = append(fs, index.CtxFile{Key: c.ID, Path: ps[0], Parser: a.History.Parser, Prior: true})
			}
		}
	}
	cc := index.CtxCache{File: filepath.Join(e.Dirs.Cache, "agents", "ctx.json"), Root: e.Root, Budget: budget}
	read := cc.Read(fs)
	out := make(map[string]ConvCtx, len(read))
	for _, c := range cs {
		x, ok := read[c.ID]
		if !ok {
			continue
		}
		w := byName[c.Tool].ContextWindow(x.Model, x.Tokens)
		if w == 0 {
			w = x.Window
		}
		out[c.ID] = ConvCtx{Pct: index.Pct(x.Tokens, w), Tokens: x.Tokens, Window: w, Model: x.Model,
			Compactions: x.Compactions, LastCompact: x.LastCompact, Path: titles[c.ID].Path, SummaryAt: x.SummaryAt}
	}
	return out
}

// CtxOf is the context health of conversation id in m (the zero, unknown
// one when m has none).
func CtxOf(m map[string]ConvCtx, id string) ConvCtx { return m[id] }

// ScanProcs lists the tools' running processes (a test replaces it).
var ScanProcs = agents.ScanProcs

// ObservedStates is the observed state of each conversation of cs that
// runs untracked (agents.ObserveProcs): states are the states as cairn
// tracks them (convState: a live one has a live wrapper), titles give
// the transcript times.
func ObservedStates(ctx context.Context, e Env, cs []conv.Conversation, states map[string]string, titles map[string]index.TitleInfo, now time.Time) map[string]string {
	as, _, err := adapter.Load(e.Root, e.Dirs)
	if err != nil {
		return nil
	}
	procs := ScanProcs(ctx, as)
	if len(procs) == 0 {
		return nil
	}
	tracked := func(c conv.Conversation) bool {
		s := states[c.ID]
		return LiveState(s) || s == conv.StateQueued
	}
	last := func(c conv.Conversation) time.Time {
		if ti, ok := titles[c.ID]; ok {
			return ti.LastActive
		}
		return time.Time{}
	}
	return agents.ObserveProcs(cs, tracked, procs, last, now)
}

// ObservedGlyph is the lighter glyph of an observed state: working ◔,
// otherwise the state's own glyph; muted either way.
func ObservedGlyph(state string) (string, Tone) {
	if state == conv.StateWorking {
		return "◔", ToneIdle
	}
	g, _ := ConvGlyph(state)
	return g, ToneIdle
}

// Glyph is c's state glyph and tone: the lighter one when observed.
func (c HomeConv) Glyph() (string, Tone) {
	if c.Observed {
		return ObservedGlyph(c.State)
	}
	return ConvGlyph(c.State)
}

// ctxPills colour a CTX cell from CtxWarn on: a pill of its text.
func ctxPills(c ConvCtx) []Pill {
	if t := c.Tone(); t != ToneIdle {
		return []Pill{{Label: c.CtxCell(), State: State{Word: c.CtxCell(), Tone: t}}}
	}
	return nil
}

// archivedConv reports whether c is archived.
func archivedConv(c conv.Conversation) bool {
	return c.ArchivedAt != nil || c.State == conv.StateArchived
}
