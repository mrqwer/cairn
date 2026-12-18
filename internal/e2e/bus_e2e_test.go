//go:build e2e

package e2e

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/events"
)

// TestBusBumpedAtExit: the built binary announces what a command wrote on
// the change bus when it exits, a read-only command announces nothing,
// and system poke bumps it by hand.
func TestBusBumpedAtExit(t *testing.T) {
	e := newEnv(t)
	rt := filepath.Join(e.home, "run", "cairn")
	kindsAfter := func(seq uint64) ([]string, uint64) {
		cs, _, err := events.Since(rt, seq)
		if err != nil {
			t.Fatal(err)
		}
		var ks []string
		for _, c := range cs {
			ks, seq = append(ks, c.Kind), c.Seq
		}
		return ks, seq
	}
	e.cairn("project", "add", "demo", "--root", e.root)
	ks, seq := kindsAfter(0)
	if !slices.Contains(ks, events.ChangeProject) || !slices.Contains(ks, events.ChangeHistory) {
		t.Fatalf("project add announced %v", ks)
	}
	e.cairn("sync", "demo")
	if ks, seq = kindsAfter(seq); !slices.Contains(ks, events.ChangeWindow) {
		t.Fatalf("sync announced %v", ks)
	}
	e.cairn("ls")
	if ks, _ = kindsAfter(seq); len(ks) != 0 {
		t.Fatalf("ls announced %v", ks)
	}
	e.cairn("system", "poke", "tmux")
	if ks, _ = kindsAfter(seq); !slices.Equal(ks, []string{events.ChangeTmux}) {
		t.Fatalf("poke announced %v", ks)
	}
}
