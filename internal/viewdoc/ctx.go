package viewdoc

import (
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
)

// Tone is the colour of a state: ok, warn, crit, info, idle.
type Tone string

// Tones.
const (
	ToneOK   Tone = "ok"
	ToneWarn Tone = "warn"
	ToneCrit Tone = "crit"
	ToneInfo Tone = "info"
	ToneIdle Tone = "idle"
)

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
