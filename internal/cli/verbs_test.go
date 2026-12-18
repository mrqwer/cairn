package cli

import (
	"io"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// listed is the command names of the "Available Commands:" block of help.
func listed(help string) []string {
	_, rest, _ := strings.Cut(help, "Available Commands:\n")
	var names []string
	for _, l := range strings.Split(rest, "\n") {
		if !strings.HasPrefix(l, "  ") {
			break
		}
		names = append(names, strings.Fields(l)[0])
	}
	slices.Sort(names)
	return names
}

func TestAgentHelpShowsOnlyDailyVerbs(t *testing.T) {
	out, _, err := runSplit(t, "agent", "--help")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"archive", "clean", "ls", "mark", "move", "name", "new", "open", "restart"}
	if got := listed(out); !slices.Equal(got, want) {
		t.Fatalf("agent help lists %v, want %v\n%s", got, want, out)
	}
	if !strings.Contains(out, "More: cairn agent more --help") {
		t.Fatalf("no pointer to the other verbs:\n%s", out)
	}
	more, _, err := runSplit(t, "agent", "more", "--help")
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"find", "show", "fork", "switch", "profile", "quota", "usage", "watch", "import", "index",
		"migrate-windows", "unarchive", "rm", "doctor", "tag"} {
		if !regexp.MustCompile(`(?m)^  ` + regexp.QuoteMeta(v) + ` +\S`).MatchString(more) {
			t.Errorf("agent more lacks %s:\n%s", v, more)
		}
	}
	for _, v := range []string{"resume", "jump", "pane", "more", "ls"} {
		if regexp.MustCompile(`(?m)^  ` + v + ` `).MatchString(more) {
			t.Errorf("agent more lists %s:\n%s", v, more)
		}
	}
}

func TestSystemHelpListsTheRest(t *testing.T) {
	out, _, err := runSplit(t, "system", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := listed(out), []string{"completion", "demo", "event", "init", "nvim", "poke", "tmux", "trash"}; !slices.Equal(got, want) {
		t.Fatalf("system lists %v, want %v", got, want)
	}
	_, more, ok := strings.Cut(out, "More commands")
	if !ok {
		t.Fatalf("no other commands:\n%s", out)
	}
	for _, c := range []string{"find", "history", "host", "ls", "new", "note", "project", "sync", "task", "config", "wip"} {
		if !regexp.MustCompile(`(?m)^  ` + c + ` +\S`).MatchString(more) {
			t.Errorf("system help lacks %s:\n%s", c, more)
		}
	}
	for _, c := range []string{"agents", "accounts", "knowledge", "adopt", "capture", "up", "plan", "apply", "version", "help", "system"} {
		if regexp.MustCompile(`(?m)^  ` + c + ` `).MatchString(more) {
			t.Errorf("system help lists old or listed %s:\n%s", c, more)
		}
	}
}

// TestOldSpellingsResolve: every old spelling is hidden and names a
// current command that exists.
func TestOldSpellingsResolve(t *testing.T) {
	root := NewRootCmd()
	var olds []string
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, s := range c.Commands() {
			if _, ok := s.Annotations[annNow]; ok {
				olds = append(olds, s.CommandPath())
				if !s.Hidden {
					t.Errorf("%s is listed", s.CommandPath())
				}
				now, _ := currentSpelling(s)
				words := strings.Fields(strings.TrimPrefix(now, "cairn "))
				if strings.HasPrefix(words[0], "-") {
					continue // a flag of the root (--version)
				}
				var args []string
				for _, w := range words {
					if !strings.HasPrefix(w, "-") {
						args = append(args, w)
					}
				}
				got, _, err := root.Find(args)
				if _, old := got.Annotations[annNow]; err != nil || old || got.CommandPath() != "cairn "+strings.Join(args, " ") {
					t.Errorf("%s: now %q finds %v (%v)", s.CommandPath(), now, got.CommandPath(), err)
				}
			}
			walk(s)
		}
	}
	walk(root)
	for _, want := range []string{"cairn agents", "cairn accounts", "cairn knowledge", "cairn adopt", "cairn capture", "cairn up",
		"cairn plan", "cairn apply", "cairn version", "cairn event", "cairn nvim", "cairn tmux",
		"cairn agent resume", "cairn agent jump", "cairn project resume", "cairn wip list"} {
		if !slices.Contains(olds, want) {
			t.Errorf("no old spelling %s (have %v)", want, olds)
		}
	}
	for _, alias := range [][]string{{"kb", "ls"}, {"agents", "resume"}, {"agents", "jump"}, {"accounts", "ls"}} {
		if c, _, err := root.Find(alias); err != nil || c == root {
			t.Errorf("%v does not resolve: %v", alias, err)
		}
	}
}

func TestOldSpellingRunsWithOneNote(t *testing.T) {
	wsTestEnv(t)
	// Scripts and tmux bindings (stderr not a terminal) get no note.
	if _, errOut, err := runSplit(t, "version"); err != nil || errOut != "" {
		t.Fatalf("version without a terminal: %q %v", errOut, err)
	}
	saved := noteTerminal
	t.Cleanup(func() { noteTerminal = saved })
	noteTerminal = func(io.Writer) bool { return true }
	out, errOut, err := runSplit(t, "--version")
	if err != nil || out != "cairn "+Version+"\n" || errOut != "" {
		t.Fatalf("--version: %q %q %v", out, errOut, err)
	}
	old, oldErr, err := runSplit(t, "version")
	if err != nil || old != out || oldErr != "note: \"cairn version\" is now \"cairn --version\" (the old spelling keeps working)\n" {
		t.Fatalf("version: %q %q %v", old, oldErr, err)
	}
	now, nowErr, err := runSplit(t, "wip", "ls", "--all")
	if err != nil || nowErr != "" {
		t.Fatalf("wip ls: %q %v", nowErr, err)
	}
	old, oldErr, err = runSplit(t, "wip", "list", "--all")
	if err != nil || old != now || strings.Count(oldErr, "\n") != 1 || !strings.Contains(oldErr, `"cairn wip ls"`) {
		t.Fatalf("wip list: %q %q %v", old, oldErr, err)
	}
	// Machine output stays clean.
	if _, oldErr, err = runSplit(t, "wip", "list", "--all", "--json"); err != nil || oldErr != "" {
		t.Fatalf("wip list --json: %q %v", oldErr, err)
	}
	// So do commands machines run (the login unit runs cairn up, hooks
	// cairn event).
	root := NewRootCmd()
	for _, args := range [][]string{{"up"}, {"event"}, {"agents", "pane"}, {"plan"}} {
		c, _, err := root.Find(args)
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		c.SetErr(&b)
		noteDeprecated(c)
		if machine := args[0] != "plan"; machine != (b.Len() == 0) {
			t.Errorf("%v: note %q", args, b.String())
		}
	}
	// capture --write is now project import --keep, capture alone --print.
	for flags, want := range map[string]string{"": `"cairn project import --print"`, "--write": `"cairn project import --keep"`} {
		c, _, _ := NewRootCmd().Find([]string{"capture"})
		if flags != "" {
			if err := c.ParseFlags([]string{flags}); err != nil {
				t.Fatal(err)
			}
		}
		var b strings.Builder
		c.SetErr(&b)
		noteDeprecated(c)
		if !strings.Contains(b.String(), want) {
			t.Errorf("capture %s: note %q", flags, b.String())
		}
	}
}

// TestHelpIsShort: every command's help is a one-line summary, usage,
// flags and at most three examples (how it works is in docs/guide).
func TestHelpIsShort(t *testing.T) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if c.Name() != "help" && (c.Long != "" || strings.Contains(c.Short, "\n")) {
			t.Errorf("%s: help has more than a one-line summary", c.CommandPath())
		}
		if n := strings.Count(strings.TrimSpace(c.Example), "\n") + 1; c.Example != "" && n > 3 {
			t.Errorf("%s: %d example lines", c.CommandPath(), n)
		}
		for _, s := range c.Commands() {
			walk(s)
		}
	}
	walk(NewRootCmd())
}
