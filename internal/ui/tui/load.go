package tui

import (
	"context"
	"fmt"
	"runtime/debug"

	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/view"
)

// Fetch runs req against the model's source: it is what the event loop
// calls in a goroutine of its own, and the only method that may run beside
// the model (it reads nothing of the model's state). A panic in a loader
// becomes the returned error, so a bug in one screen cannot leave the
// terminal raw from a goroutine the terminal guard does not cover.
//
// The error of a recovered panic carries the stack (made safe) after its
// first line; a frame shows only the first line, the loop may log it all.
func (m *Model) Fetch(ctx context.Context, req LoadReq) (s view.Screen, err error) {
	defer func() {
		if r := recover(); r != nil {
			s, err = view.Screen{}, fmt.Errorf("loading %s failed: %s\n%s", req.Screen.Title(),
				ui.SafeLine(fmt.Sprint(r)), ui.SafeText(string(debug.Stack())))
		}
	}()
	return view.Load(ctx, m.src, req.Screen, req.Params)
}
