package approval_test

import (
	"context"
	"errors"
	"math/rand"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/agents/adapter"
	"github.com/mrqwer/cairn/internal/agents/approval"
	"github.com/mrqwer/cairn/internal/agents/index"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/xdg"
)

func builtin(t *testing.T, name string) adapter.Approval {
	t.Helper()
	as, lerrs, err := adapter.Load(fsx.Root{Dir: t.TempDir()}, xdg.Dirs{Config: "/cfg"})
	if err != nil || len(lerrs) > 0 {
		t.Fatalf("load: %v %v", err, lerrs)
	}
	for _, a := range as {
		if a.Name == name {
			return a.Approval
		}
	}
	t.Fatalf("no adapter %s", name)
	return adapter.Approval{}
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFindBuiltinPrompts(t *testing.T) {
	for _, tc := range []struct{ tool, file, cmd, option string }{
		{"claude", "claude_bash_plain.txt", "rm -rf build · Remove the build directory", "Yes"},
		{"claude", "claude_bash_boxed.txt", "rm -rf build · Remove the build directory", "Yes"},
		{"claude", "claude_edit.txt", "server.go", "Yes"},
		{"codex", "codex_exec.txt", "go test ./...", "Yes, proceed (y)"},
	} {
		ap := builtin(t, tc.tool)
		p, ok := approval.Find(ap, fixture(t, tc.file))
		if !ok {
			t.Fatalf("%s: no prompt found", tc.file)
		}
		if strings.TrimSpace(p.Command) != tc.cmd || p.Option != tc.option || len(p.FP) != 16 {
			t.Fatalf("%s: %+v", tc.file, p)
		}
		if _, err := approval.Verify(ap, fixture(t, tc.file), approval.Check{FP: p.FP}); err != nil {
			t.Fatalf("%s: verify: %v", tc.file, err)
		}
	}
	if _, ok := approval.Find(builtin(t, "claude"), fixture(t, "claude_input.txt")); ok {
		t.Fatal("input screen read as a prompt")
	}
}

// A boxed and an unboxed rendering of one prompt share the fingerprint,
// and so does a resize that only pads the borders.
func TestFingerprintIgnoresBorders(t *testing.T) {
	ap := builtin(t, "claude")
	a, _ := approval.Find(ap, fixture(t, "claude_bash_plain.txt"))
	b, _ := approval.Find(ap, fixture(t, "claude_bash_boxed.txt"))
	if a.FP != b.FP {
		t.Fatalf("fp differs: %s %s", a.FP, b.FP)
	}
	wide := strings.ReplaceAll(fixture(t, "claude_bash_boxed.txt"), " │", "      │")
	if c, _ := approval.Find(ap, wide); c.FP != a.FP {
		t.Fatal("padding changed the fp")
	}
	other := strings.Replace(fixture(t, "claude_bash_plain.txt"), "rm -rf build\n", "rm -rf /\n", 1)
	if c, _ := approval.Find(ap, other); c.FP == a.FP {
		t.Fatal("another command, same fp")
	}
}

// A prompt scrolled up above more than a few lines is history.
func TestFindIgnoresScrolledPrompt(t *testing.T) {
	s := fixture(t, "claude_bash_plain.txt") + strings.Repeat("● more output\n", 10)
	if _, ok := approval.Find(builtin(t, "claude"), s); ok {
		t.Fatal("old prompt found")
	}
}

func TestSummaryMatches(t *testing.T) {
	for _, tc := range []struct {
		screen, summary string
		want            bool
	}{
		{"rm -rf build\nRemove the build directory", "rm -rf build", true},
		{"rm -rf build\nRemove the build directory", "rm -rf", false},
		{"rm -rf build /\nRemove", "rm -rf build", false},
		{"go test ./internal/very/long/pa\nth/to/pkg\nRun the tests", "go test ./internal/very/long/path/to/pkg", true},
		{"server.go", "/home/u/src/api/internal/api/server.go", true},
		{"server.go", "/home/u/src/api/internal/api/xserver.go", false},
		{"", "rm -rf build", false},
		{"rm -rf build", "", false},
		// The hook records the summary redacted; the screen shows the secret.
		{"curl -H 'Authorization: Bearer sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789'\nCall",
			index.Redact("curl -H 'Authorization: Bearer sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789'"), true},
		{"echo " + strings.Repeat("a", 300) + "\nPrint", "echo " + strings.Repeat("a", 194) + "…", true},
	} {
		if got := approval.SummaryMatches(tc.screen, tc.summary); got != tc.want {
			t.Errorf("SummaryMatches(%q, %q) = %v", tc.screen, tc.summary, got)
		}
	}
}

func TestVerifyRefuses(t *testing.T) {
	ap := builtin(t, "claude")
	s := fixture(t, "claude_bash_plain.txt")
	p, _ := approval.Find(ap, s)
	for name, tc := range map[string]struct {
		screen string
		c      approval.Check
	}{
		"no fp":         {s, approval.Check{}},
		"wrong fp":      {s, approval.Check{FP: "0000000000000000"}},
		"no prompt":     {fixture(t, "claude_input.txt"), approval.Check{FP: p.FP}},
		"no summary":    {s, approval.Check{FP: p.FP, NeedSummary: true}},
		"other command": {s, approval.Check{FP: p.FP, NeedSummary: true, Summary: "rm -rf /"}},
	} {
		if _, err := approval.Verify(ap, tc.screen, tc.c); !errors.Is(err, approval.ErrChanged) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := approval.Verify(ap, s, approval.Check{FP: p.FP, NeedSummary: true, Summary: "rm -rf build"}); err != nil {
		t.Fatal(err)
	}
	// Option 1 swapped for a standing permission: refused even with the
	// matching fingerprint.
	sw := strings.Replace(s, "❯ 1. Yes\n", "❯ 1. Yes, and don't ask again\n", 1)
	q, ok := approval.Find(ap, sw)
	if !ok {
		t.Fatal("swapped prompt not found")
	}
	if _, err := approval.Verify(ap, sw, approval.Check{FP: q.FP}); !errors.Is(err, approval.ErrChanged) {
		t.Fatalf("always option pressed: %v", err)
	}
}

// pane is a fixture pane whose screen a test can change at any moment.
type pane struct {
	mu     sync.Mutex
	screen func(n int) string
	n      int
	sent   [][]string
	lines  []string
	shown  []string // screen of each capture
}

func (p *pane) Capture(context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.screen(p.n)
	p.n++
	p.shown = append(p.shown, s)
	return s, nil
}
func (p *pane) Keys(_ context.Context, keys ...string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = append(p.sent, keys)
	return nil
}
func (p *pane) Line(_ context.Context, text string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lines = append(p.lines, text)
	return nil
}

// TestRandomizedRaces is acceptance #8: in 200 races where the screen
// changes at a random capture to a random other screen (another command,
// a swapped option, the input line, a half-drawn prompt), keys are sent
// only when every capture checked showed the approved prompt; any
// mismatch sends 0 keys.
func TestRandomizedRaces(t *testing.T) {
	ap := builtin(t, "claude")
	good := fixture(t, "claude_bash_plain.txt")
	p0, _ := approval.Find(ap, good)
	others := []string{
		strings.Replace(good, "rm -rf build\n", "rm -rf ~\n", 1),
		strings.Replace(good, "❯ 1. Yes\n", "❯ 1. Yes, allow all edits during this session\n", 1),
		strings.Replace(good, "Remove the build directory", "Remove the home directory", 1),
		fixture(t, "claude_input.txt"),
		good[:len(good)/2],
		"",
		fixture(t, "claude_edit.txt"),
	}
	rng := rand.New(rand.NewSource(14))
	mismatches, sends := 0, 0
	for i := 0; i < 200; i++ {
		flip := rng.Intn(4) // capture index from which the screen differs (3: never within the checks)
		other := others[rng.Intn(len(others))]
		summary := "rm -rf build"
		if rng.Intn(5) == 0 {
			summary = "rm -rf ~" // the hook recorded another call
		}
		fp := p0.FP
		if rng.Intn(6) == 0 {
			fp = "ffffffffffffffff"
		}
		pn := &pane{screen: func(n int) string {
			if n >= flip {
				return other
			}
			return good
		}}
		g := approval.Guard{Dir: t.TempDir(), ID: "c1", Settle: 5 * time.Millisecond, Poll: time.Millisecond}
		_, err := approval.Approve(context.Background(), g, ap, pn, approval.Check{FP: fp, Summary: summary, NeedSummary: true})
		checked := pn.shown
		if len(checked) > 2 {
			checked = checked[:2] // the captures after the keys only wait for the prompt to leave
		}
		allGood := fp == p0.FP && summary == "rm -rf build" && len(checked) == 2
		for _, s := range checked {
			allGood = allGood && s == good
		}
		if !allGood {
			mismatches++
			if len(pn.sent) != 0 || err == nil {
				t.Fatalf("race %d: mismatch (flip %d, fp %s, summary %q) sent %v, err %v", i, flip, fp, summary, pn.sent, err)
			}
			continue
		}
		if err != nil || len(pn.sent) != 1 || strings.Join(pn.sent[0], " ") != "1" {
			t.Fatalf("race %d: good screen: sent %v err %v", i, pn.sent, err)
		}
		sends++
	}
	if mismatches < 100 || sends < 20 {
		t.Fatalf("weak sample: %d mismatches, %d sends", mismatches, sends)
	}
}

// Two approvals of one prompt racing: the second waits for the first, and
// as the prompt is still on screen after it (the tool has not redrawn
// yet), it is refused instead of pressing 1 into whatever comes next.
func TestConcurrentApproveSendsOnce(t *testing.T) {
	ap := builtin(t, "claude")
	good := fixture(t, "claude_bash_plain.txt")
	p0, _ := approval.Find(ap, good)
	pn := &pane{screen: func(int) string { return good }}
	g := approval.Guard{Dir: t.TempDir(), ID: "c1", Settle: 20 * time.Millisecond, Poll: time.Millisecond}
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = approval.Approve(context.Background(), g, ap, pn, approval.Check{FP: p0.FP})
		}(i)
	}
	wg.Wait()
	if len(pn.sent) != 1 {
		t.Fatalf("keys sent %d times: %v (errs %v)", len(pn.sent), pn.sent, errs)
	}
}

func TestSend(t *testing.T) {
	ap := builtin(t, "claude")
	g := approval.Guard{Dir: t.TempDir(), ID: "c1"}
	ok := &pane{screen: func(int) string { return fixture(t, "claude_input.txt") }}
	if err := approval.Send(context.Background(), g, ap, ok, "use the second approach"); err != nil {
		t.Fatal(err)
	}
	if len(ok.lines) != 1 || len(ok.sent) != 0 {
		t.Fatalf("lines %v keys %v", ok.lines, ok.sent)
	}
	for name, screen := range map[string]string{
		"permission prompt": fixture(t, "claude_bash_plain.txt"),
		"menu":              "Would you like to proceed?\n❯ 1. Yes, and auto-accept edits\n  2. No, keep planning\n",
		"busy":              "● Working…\n",
		"old prompt echo":   "> fix the bug\n" + strings.Repeat("● output\n", 12),
	} {
		p := &pane{screen: func(int) string { return screen }}
		if err := approval.Send(context.Background(), g, ap, p, "1"); !errors.Is(err, approval.ErrChanged) || len(p.lines) != 0 {
			t.Errorf("%s: err %v lines %v", name, err, p.lines)
		}
	}
	for _, bad := range []string{"", "  ", "a\nb", "a\x1bb", strings.Repeat("x", approval.MaxLine+1)} {
		if err := approval.Send(context.Background(), g, ap, ok, bad); err == nil {
			t.Errorf("sent %q", bad)
		}
	}
}
