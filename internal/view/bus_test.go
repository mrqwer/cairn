package view

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/events"
)

func TestBusScreens(t *testing.T) {
	got := BusScreens([]events.Change{{Kind: events.ChangeConv}, {Kind: events.ChangeHistory}, {Kind: events.ChangeConv}}, true)
	if !slices.Equal(got, []ScreenID{ScreenTasks, ScreenTriage, ScreenHome, ScreenHistory}) {
		t.Fatalf("got %v", got)
	}
	all := BusScreens(nil, false)
	if slices.Contains(all, ScreenDoctor) || !slices.Contains(all, ScreenHome) || !slices.Contains(all, ScreenKnowledge) {
		t.Fatalf("missed changes refetch %v", all)
	}
	for _, k := range events.ChangeKinds {
		if len(busScreens[k]) == 0 {
			t.Errorf("kind %s shows on no screen", k)
		}
	}
}

func TestWatchBus(t *testing.T) {
	rt := t.TempDir()
	if WatchBus(context.Background(), "") != nil {
		t.Fatal("no runtime dir: no channel")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := WatchBus(ctx, rt)
	if _, err := events.Bump(rt, events.ChangeProject, "api"); err != nil {
		t.Fatal(err)
	}
	select {
	case u := <-ch:
		if u.Seq != 1 || !slices.Equal(u.Screens, []ScreenID{ScreenWorkspaces, ScreenHome}) {
			t.Fatalf("update %+v", u)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no update")
	}
	cancel()
	for range ch {
	}
}
