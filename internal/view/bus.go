package view

import (
	"context"
	"slices"

	"github.com/mrqwer/cairn/v3/internal/events"
)

// busScreens maps a change kind on the bus (spec v3 §5) to the screens
// that show it.
var busScreens = map[string][]ScreenID{
	events.ChangeProject:  {ScreenWorkspaces, ScreenHome},
	events.ChangeWindow:   {ScreenWorkspaces, ScreenHome},
	events.ChangeTmux:     {ScreenWorkspaces, ScreenHome},
	events.ChangeConv:     {ScreenTasks, ScreenTriage, ScreenHome},
	events.ChangeAccount:  {ScreenTasks, ScreenHome},
	events.ChangeUsage:    {ScreenTasks, ScreenHome},
	events.ChangeSettings: {ScreenSettings, ScreenConfig, ScreenHome},
	events.ChangeServer:   {ScreenHome},
	events.ChangeHistory:  {ScreenHistory},
}

// BusScreens is the screens the changes touch, each once. When some
// changes were missed (!complete) it is every screen that is polled
// (Doctor never is).
func BusScreens(cs []events.Change, complete bool) []ScreenID {
	if !complete {
		out := []ScreenID{ScreenHome, ScreenTriage}
		for _, id := range Screens {
			if id != ScreenDoctor {
				out = append(out, id)
			}
		}
		return out
	}
	var out []ScreenID
	for _, c := range cs {
		for _, id := range busScreens[c.Kind] {
			if !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
	}
	return out
}

// BusUpdate is a move of the bus: its seq and the screens to refetch.
type BusUpdate struct {
	Seq     uint64
	Screens []ScreenID
}

// WatchBus sends an update each time the bus below runtime moves, until
// ctx ends (the channel then closes); a slow reader gets the updates
// merged. nil when runtime is unset or the bus cannot be watched: the
// surface's 1 s poll remains.
func WatchBus(ctx context.Context, runtime string) <-chan BusUpdate {
	if runtime == "" {
		return nil
	}
	last, _ := events.Seq(runtime)
	seqs, err := events.Watch(ctx, runtime, last)
	if err != nil {
		return nil
	}
	out := make(chan BusUpdate, 1)
	go func() {
		defer close(out)
		for seq := range seqs {
			cs, complete, err := events.Since(runtime, last)
			if seq < last { // the runtime dir was cleared (a new login)
				complete = false
			}
			u := BusUpdate{Seq: seq, Screens: BusScreens(cs, complete && err == nil)}
			last = seq
			select {
			case old := <-out: // not read yet: merged into this one
				for _, id := range old.Screens {
					if !slices.Contains(u.Screens, id) {
						u.Screens = append(u.Screens, id)
					}
				}
			default:
			}
			out <- u // the only sender: there is room
		}
	}()
	return out
}

// Bus is WatchBus on the watcher's runtime directory.
func (w *Watcher) Bus(ctx context.Context) <-chan BusUpdate { return WatchBus(ctx, w.e.Dirs.Runtime) }
