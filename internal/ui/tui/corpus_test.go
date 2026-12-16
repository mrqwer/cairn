package tui_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/ui/term"
	"github.com/mrqwer/cairn/v3/internal/view"
	viewrun "github.com/mrqwer/cairn/v3/internal/view/run"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
)

// The cairn a corpus job runs is this test binary re-run with
// CAIRN_TUI_CHILD=job: it prints the secret (whole, and split by an
// escape) and the content corpus, as a hostile tool's output would.
func TestMain(m *testing.M) {
	if os.Getenv("CAIRN_TUI_CHILD") == "job" {
		s := viewtest.Secret()
		fmt.Println("token " + s)
		fmt.Println("split " + s[:2] + "\x1b[1m" + s[2:])
		for _, h := range viewtest.HostileStrings() {
			fmt.Println(h)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// checkFrame fails when a frame shows the secret or a cell holds a
// control character, a C1 control, a bidi control or NUL.
func checkFrame(t *testing.T, what string, b *term.Buffer) {
	t.Helper()
	txt := b.Text()
	for _, leak := range viewtest.Leaks() {
		if strings.Contains(txt, leak) {
			t.Errorf("%s: %q is on screen:\n%s", what, leak, txt)
		}
	}
	for i, c := range b.Cells {
		for _, r := range string(c.Rune) + c.Comb {
			if c.Width == 0 && r == 0 {
				continue // the right half of a wide rune
			}
			if viewtest.UnsafeRune(r) {
				t.Errorf("%s: cell %d,%d holds %U", what, i%b.W, i/b.W, r)
				return
			}
		}
	}
}

// TestCorpusTUIFrames draws every screen of the corpus fixture (the real
// Source over a temp home) with each row's detail open, every tab, the
// help screen and the command log after a job that prints the secret.
func TestCorpusTUIFrames(t *testing.T) {
	fx := viewtest.NewFixture(t, viewtest.Small)
	src := fx.Source()
	var seen strings.Builder
	for _, id := range append([]view.ScreenID{view.ScreenHome}, view.Screens...) {
		for _, color := range []bool{true, false} {
			m, c := open(t, src, id, color)
			name := fmt.Sprintf("%s color=%v", id, color)
			drawAll := func(what string) {
				for _, sz := range [][2]int{{80, 24}, {120, 40}} {
					b := frame(m, sz[0], sz[1])
					checkFrame(t, fmt.Sprintf("%s %s %dx%d", name, what, sz[0], sz[1]), b)
					seen.WriteString(b.Text())
				}
			}
			drawAll("list")
			press(t, m, c, key(term.KeyCtrlL))
			drawAll("refreshed")
			press(t, m, c, term.Key{Code: term.KeyRune, Rune: 'l'})
			for i := range 16 {
				drawAll(fmt.Sprintf("detail %d", i))
				if id == view.ScreenWorkspaces {
					press(t, m, c, term.Key{Code: term.KeyRune, Rune: 't'})
					drawAll(fmt.Sprintf("detail %d toml", i))
					press(t, m, c, term.Key{Code: term.KeyRune, Rune: 't'})
				}
				press(t, m, c, term.Key{Code: term.KeyRune, Rune: 'J'})
				drawAll(fmt.Sprintf("detail %d scrolled", i))
				press(t, m, c, key(term.KeyDown))
			}
			press(t, m, c, term.Key{Code: term.KeyRune, Rune: 'h'})
			for i := range 4 {
				press(t, m, c, key(term.KeyTab), key(term.KeyCtrlL))
				drawAll(fmt.Sprintf("tab %d", i))
				press(t, m, c, term.Key{Code: term.KeyRune, Rune: 'l'})
				drawAll(fmt.Sprintf("tab %d detail", i))
				press(t, m, c, term.Key{Code: term.KeyRune, Rune: 'h'})
			}
			press(t, m, c, term.Key{Code: term.KeyRune, Rune: '?'})
			drawAll("help")
			press(t, m, c, key(term.KeyEsc))
		}
	}

	// The fixture reached the frames: its rows, the corpus as text, and
	// the masks where the secret was.
	for _, want := range []string{"project-01", "conversation 1", "Note about part 3", "mcp.corpus", "alert(1)", "[redacted]", "use token [redacted] please", `"--password",`} {
		if !strings.Contains(seen.String(), want) {
			t.Errorf("no frame shows %q", want)
		}
	}

	// The command log after a job whose output holds the secret and the
	// corpus: the runner redacts and sanitises each line.
	t.Setenv("CAIRN_TUI_CHILD", "job")
	bin, err := viewrun.ResolveBinary()
	if err != nil {
		t.Fatal(err)
	}
	r := viewrun.NewRunner(bin, "ui", "tui", "", os.Environ())
	m, c := open(t, src, view.ScreenWorkspaces, true)
	sub, stop := r.Subscribe()
	defer stop()
	argv := []string{"plan"}
	job, err := r.Start(context.Background(), argv)
	if err != nil {
		t.Fatal(err)
	}
	m.JobStarted(job.ID, argv)
	timeout := time.After(30 * time.Second)
	for done := false; !done; {
		select {
		case ev := <-sub:
			done = m.JobEvent(ev)
		case <-timeout:
			t.Fatal("the job never ended")
		}
	}
	lines := strings.Join(m.LogLines(), "\n")
	if !strings.Contains(lines, "token "+"[redacted]") {
		t.Fatalf("the job output is not in the log:\n%s", lines)
	}
	press(t, m, c, term.Key{Code: term.KeyRune, Rune: 'L'})
	for _, sz := range [][2]int{{80, 24}, {120, 40}, {200, 50}} {
		checkFrame(t, fmt.Sprintf("command log %dx%d", sz[0], sz[1]), frame(m, sz[0], sz[1]))
	}
	for _, leak := range viewtest.Leaks() {
		if strings.Contains(lines, leak) {
			t.Errorf("the log holds %q:\n%s", leak, lines)
		}
	}
}
