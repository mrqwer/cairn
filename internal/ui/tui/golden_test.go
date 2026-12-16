package tui_test

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/modules"
	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/ui/tui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
)

var update = flag.Bool("update", false, "rewrite golden files")

type size struct{ w, h int }

// goldenFrame is one frame of the corpus: a model and how to bring it to
// the state drawn.
type goldenFrame struct {
	screen view.ScreenID
	state  string
	sz     size
	color  bool
}

func (g goldenFrame) name() string {
	n := fmt.Sprintf("%s-%s-%dx%d", g.screen, g.state, g.sz.w, g.sz.h)
	if !g.color {
		n += "-nocolor"
	}
	return n + ".txt"
}

// model builds the model of g's state.
func (g goldenFrame) model(t *testing.T) *tui.Model {
	t.Helper()
	var src *viewtest.Fake
	switch g.state {
	case "data", "detail", "loading", "help", "log", "asof", "toml", "palette", "filter", "preview", "nopreview", "unassigned":
		src = dataFake()
	case "pick":
		src = pickFake()
	case "empty":
		src = emptyFake()
	case "error":
		src = errorFake()
	case "partial":
		src = partialFake()
	}
	if g.state == "loading" {
		c := &clock{t: t0}
		m := newModel(src, c, g.screen, g.color)
		m.Init() // asked, never answered
		c.add(200 * time.Millisecond)
		return m
	}
	if g.state == "partial" && g.screen == view.ScreenHome {
		src.DailyErr, src.GitErr = errDenied, errDenied
	}
	if g.state == "partial" && (g.screen == view.ScreenDoctor || g.screen == view.ScreenSettings) {
		c := &clock{t: t0}
		m := newModel(src, c, g.screen, g.color)
		for _, req := range m.Init().Loads {
			s, err := m.Fetch(t.Context(), req, nil)
			s.Problems = append(s.Problems, partialExtra)
			m.Loaded(req, s, err, c.now())
		}
		return m
	}
	if g.state == "pick" { // cairn ui --pick: the first frame, filtering
		c := &clock{t: t0}
		m := tui.New(src, tui.Options{Modules: modules.All(), Start: g.screen, Color: g.color, Now: c.now, Pick: true})
		run(t, m, c, m.Init())
		return m
	}
	if g.state == "unassigned" {
		src.TasksData.Convs = append(src.TasksData.Convs,
			conv.Conversation{ID: "01C8", Name: "draft the cover letter for the gateway role", Tool: "claude", LastActivityAt: t0},
			conv.Conversation{ID: "01C9", Name: "refactor nvim config", Tool: "codex", LastActivityAt: t0.Add(-time.Hour)})
		src.TasksData.States["01C8"], src.TasksData.States["01C9"] = conv.StateIdle, conv.StateStopped
	}
	m, c := open(t, src, g.screen, g.color)
	if g.state == "empty" && g.screen == view.ScreenHome {
		// no conversations at all: the strip counts none either
		m.SetInputs(view.NowInputs{Doctor: &view.DoctorVerdict{Word: view.VerdictAttention, At: t0}})
	}
	if g.screen == view.ScreenHome && (g.state == "detail" || g.state == "preview") {
		onProject(t, m, c, "api") // below the Needs you and Working sections
	}
	switch g.state {
	case "unassigned": // the last row expanded
		press(t, m, c, typed("Gl")...)
	case "detail": // home: the first project's tree
		press(t, m, c, typed("l")...)
	case "preview": // home: a conversation's transcript below the list
		press(t, m, c, typed("ljjj")...)
		frame(m, g.sz.w, g.sz.h)
		press(t, m, c, key(term.KeyCtrlSlash), key(term.KeyCtrlSlash))
	case "nopreview": // from 120 columns the preview is on: Ctrl-/ hides it
		m.SetSize(g.sz.w, g.sz.h)
		press(t, m, c, key(term.KeyCtrlSlash))
	case "toml":
		press(t, m, c, typed("l")...)
		press(t, m, c, typed("t")...)
	case "help":
		press(t, m, c, typed("?")...)
	case "palette":
		press(t, m, c, typed(":")...)
	case "filter":
		press(t, m, c, typed("/we")...)
	case "log":
		press(t, m, c, palette("plan api", false)...)
		press(t, m, c, typed("L")...)
	case "asof":
		c.add(10 * time.Second)
		src.WSErr = errDenied
		press(t, m, c, key(term.KeyCtrlL))
	}
	return m
}

// extraStates are frames of one screen only: help, a filled command log
// with the show: footer, as of after a failed refresh, the project's TOML
// and the stacked detail.
var extraStates = []goldenFrame{
	{view.ScreenHome, "preview", size{120, 40}, true},
	{view.ScreenHome, "nopreview", size{120, 40}, true},
	{view.ScreenHome, "palette", size{120, 40}, true},
	{view.ScreenHome, "filter", size{80, 24}, true},
	{view.ScreenHome, "help", size{120, 40}, true},
	{view.ScreenHome, "detail", size{80, 24}, true},
	{view.ScreenHome, "detail", size{200, 50}, true},
	{view.ScreenHome, "data", size{160, 45}, true},
	{view.ScreenHome, "unassigned", size{120, 40}, true},
	{view.ScreenHome, "pick", size{80, 24}, true},
	{view.ScreenHome, "preview", size{160, 45}, true},
	{view.ScreenWorkspaces, "help", size{120, 40}, true},
	{view.ScreenWorkspaces, "log", size{120, 40}, true},
	{view.ScreenWorkspaces, "asof", size{120, 40}, true},
	{view.ScreenWorkspaces, "toml", size{120, 40}, true},
	{view.ScreenWorkspaces, "detail", size{80, 24}, true},
	{view.ScreenWorkspaces, "detail", size{200, 50}, true},
}

func goldenFrames() []goldenFrame {
	var out []goldenFrame
	for _, g := range extraStates {
		out = append(out, g)
		g.color = false
		out = append(out, g)
	}
	for _, id := range append([]view.ScreenID{view.ScreenHome}, view.Screens...) {
		for _, color := range []bool{true, false} {
			for _, st := range []string{"data", "empty", "error", "partial", "loading", "detail"} {
				out = append(out, goldenFrame{id, st, size{120, 40}, color})
			}
			out = append(out, goldenFrame{id, "data", size{80, 24}, color}, goldenFrame{id, "data", size{200, 50}, color})
		}
	}
	return out
}

func TestFrameGoldens(t *testing.T) {
	for _, g := range goldenFrames() {
		t.Run(strings.TrimSuffix(g.name(), ".txt"), func(t *testing.T) {
			b := frame(g.model(t), g.sz.w, g.sz.h)
			got := b.Text() + "\n---\n" + b.StyleLayer() + "\n"
			path := filepath.Join("testdata", "frames", g.name())
			if *update {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with -update)", err)
			}
			if got != string(want) {
				t.Errorf("frame differs from %s (run with -update and review):\n%s", path, got)
			}
		})
	}
}

// TestFrameGoldensComplete fails on a golden file no frame writes, so a
// renamed state cannot leave a stale file behind.
func TestFrameGoldensComplete(t *testing.T) {
	want := map[string]bool{}
	for _, g := range goldenFrames() {
		want[g.name()] = true
	}
	entries, err := os.ReadDir(filepath.Join("testdata", "frames"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if !want[e.Name()] {
			t.Errorf("stale golden %s", e.Name())
		}
	}
}

// TestNoColorKeepsWordsAndBar: without colour the frame has the same words
// and the selection bar, and its style layer has only bold, reverse and
// plain cells.
func TestNoColorKeepsWordsAndBar(t *testing.T) {
	for _, id := range append([]view.ScreenID{view.ScreenHome}, view.Screens...) {
		mc, _ := open(t, dataFake(), id, true)
		mn, _ := open(t, dataFake(), id, false)
		bc, bn := frame(mc, 120, 40), frame(mn, 120, 40)
		if bc.Text() != bn.Text() {
			t.Errorf("%s: words differ without colour:\n%s\n---\n%s", id, bc.Text(), bn.Text())
		}
		for _, r := range bn.StyleLayer() {
			if !strings.ContainsRune("rb.\n", r) {
				t.Fatalf("%s: style %q without colour:\n%s", id, r, bn.StyleLayer())
			}
		}
		if !strings.Contains(bn.Text(), "▌") {
			t.Errorf("%s: no selection bar without colour:\n%s", id, bn.Text())
		}
	}
}
