package tui_test

import (
	"testing"

	"github.com/mrqwer/cairn/internal/modules"
	"github.com/mrqwer/cairn/internal/ui/term"
	"github.com/mrqwer/cairn/internal/ui/tui"
)

// TestPaletteHidesModulesThatAreOff: with no module on, the palette offers
// no host, notes, hub or knowledge entry (spec v3 §4.2); a module that is
// on brings its entries back.
func TestPaletteHidesModulesThatAreOff(t *testing.T) {
	c := &clock{t: t0}
	m := tui.New(dataFake(), tui.Options{Color: true, Now: c.now, Runner: newFakeRunner(&recorder{}),
		Tools: []string{"claude"}, Modules: modules.Set{}})
	run(t, m, c, m.Init())
	keys(t, m, c, key(term.KeyCtrlP))
	f := frame(m, 160, 60)
	contains(t, f, "show doctor")
	lacks(t, f, "host settings", "show host", "show knowledge", "show agent config", "agent config", "open note")

	m = tui.New(dataFake(), tui.Options{Color: true, Now: c.now, Runner: newFakeRunner(&recorder{}),
		Tools: []string{"claude"}, Modules: modules.Set{modules.Host: {On: true, How: "set"}}})
	run(t, m, c, m.Init())
	keys(t, m, c, key(term.KeyCtrlP))
	keys(t, m, c, typed("host")...)
	contains(t, frame(m, 160, 60), "host settings")
}
