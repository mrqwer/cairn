package tui

import (
	"context"
	"fmt"
	"runtime/debug"

	"github.com/mrqwer/cairn/v3/internal/knowledge"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
)

// Fetch runs req against the model's source: it is what the event loop
// calls in a goroutine of its own, and the only method that may run beside
// the model (it reads nothing of the model's state). A panic in a loader
// becomes the returned error, so a bug in one screen cannot leave the
// terminal raw from a goroutine the terminal guard does not cover.
//
// The error of a recovered panic carries the stack (made safe) after its
// first line; a frame shows only the first line, the loop may log it all.
//
// The Knowledge list is handed to partial (when not nil) before its
// staleness load ends, and the check pills follow with the result
// (view.WithStaleness): the list never waits for git. partial is called on
// the goroutine that runs Fetch, not the loop's: the loop must hand its
// screen back to the model (Loaded) from its own goroutine.
func (m *Model) Fetch(ctx context.Context, req LoadReq, partial func(view.Screen)) (s view.Screen, err error) {
	defer func() {
		if r := recover(); r != nil {
			s, err = view.Screen{}, fmt.Errorf("loading %s failed: %s\n%s", req.Screen.Title(),
				ui.SafeLine(fmt.Sprint(r)), ui.SafeText(string(debug.Stack())))
		}
	}()
	if req.Screen == view.ScreenKnowledge && req.ListOnly {
		return view.Load(ctx, noStaleness{m.src}, req.Screen, req.Params)
	}
	if req.Screen == view.ScreenKnowledge && req.Params.ID == "" {
		return fetchKnowledge(ctx, m.src, req.Params, partial)
	}
	return view.Load(ctx, m.src, req.Screen, req.Params)
}

// fetchKnowledge loads the list without staleness, hands it to partial,
// then adds the pills from one staleness load. When that load fails the
// full load runs instead, so the screen says why as view words it.
func fetchKnowledge(ctx context.Context, src view.Source, p view.Params, partial func(view.Screen)) (view.Screen, error) {
	s, err := view.Load(ctx, noStaleness{src}, view.ScreenKnowledge, p)
	if err != nil {
		return s, err
	}
	if len(s.Rows) == 0 {
		return s, nil // nothing a pill could go on
	}
	if partial != nil {
		partial(s)
	}
	var f knowledge.Filter
	if s.Tab != view.TabAll {
		f.Type = s.Tab
	}
	st, err := src.Staleness(ctx, f)
	if err != nil {
		if ctx.Err() != nil {
			return view.Screen{}, ctx.Err()
		}
		return view.Load(ctx, src, view.ScreenKnowledge, p)
	}
	return view.WithStaleness(s, st), nil
}

// noStaleness is a source whose staleness load finds nothing stale at
// once: the Knowledge list without its pills.
type noStaleness struct{ view.Source }

func (noStaleness) Staleness(context.Context, knowledge.Filter) (view.KnowledgeStatusJSON, error) {
	return view.KnowledgeStatusJSON{}, nil
}
