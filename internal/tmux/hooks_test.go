package tmux

import (
	"testing"
)

// The hooks live at index 77 only: the user's own hook at another index
// of the same name stays when cairn's are set and removed.
func TestHooksAtFixedIndex(t *testing.T) {
	c := testServer(t, true)
	ctx := ctxT(t)
	if err := c.run(ctx, "set-hook", "-g", "window-renamed[3]", "display-message mine"); err != nil {
		t.Fatal(err)
	}
	if hs, err := c.Hooks(ctx); err != nil || len(hs) != 0 {
		t.Fatalf("before: %v %v", hs, err)
	}
	if err := c.SetHook(ctx, "window-renamed", `run-shell -b "true poke"`); err != nil {
		t.Fatal(err)
	}
	if err := c.SetHook(ctx, "window-renamed", `run-shell -b "true poke"`); err != nil { // idempotent
		t.Fatal(err)
	}
	hs, err := c.Hooks(ctx)
	if err != nil || len(hs) != 1 || hs["window-renamed"] != `run-shell -b "true poke"` {
		t.Fatalf("set: %q %v", hs, err)
	}
	for range 2 { // removing one that is gone is no error
		if err := c.UnsetHook(ctx, "window-renamed"); err != nil {
			t.Fatal(err)
		}
	}
	if hs, err := c.Hooks(ctx); err != nil || len(hs) != 0 {
		t.Fatalf("after: %v %v", hs, err)
	}
	out, err := c.output(ctx, "show-hooks", "-g", "window-renamed")
	if err != nil || out != "window-renamed[3] display-message mine\n" && out != "window-renamed[3] display-message mine" {
		t.Fatalf("own hook: %q %v", out, err)
	}
}

func TestHooksWithoutServer(t *testing.T) {
	c := testServer(t, false)
	if hs, err := c.Hooks(ctxT(t)); err != nil || len(hs) != 0 {
		t.Fatalf("%v %v", hs, err)
	}
}

func TestRenameSessionAndMoveWindow(t *testing.T) {
	c := testServer(t, true)
	ctx := ctxT(t)
	sid, w1, _, err := c.NewSession(ctx, "p", 80, 24, WindowSpec{Key: "p/a", Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	w2, _, err := c.NewWindow(ctx, sid, WindowSpec{Key: "p/b", Name: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.RenameSession(ctx, sid, "p#{x}2"); err != nil {
		t.Fatal(err)
	}
	w3, _, err := c.NewWindow(ctx, sid, WindowSpec{Key: "p/c", Name: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.MoveWindow(ctx, w3, w1, true); err != nil {
		t.Fatal(err)
	}
	for _, s := range snap(t, c).Sessions {
		if s.ID != sid {
			continue
		}
		if s.Name != "p#{x}2" || len(s.Windows) != 3 || s.Windows[0].ID != w3 || s.Windows[1].ID != w1 || s.Windows[2].ID != w2 {
			t.Fatalf("session %+v", s)
		}
		return
	}
	t.Fatal("session gone")
}
