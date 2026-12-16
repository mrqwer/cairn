package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// initEnv is a temp home for cairn init where stdin counts as a terminal
// and the first-run rule picks socket.
func initEnv(t *testing.T, socket string) string {
	t.Helper()
	dir, _ := wsTestEnv(t)
	oldTTY, oldRule := initTTY, outsideTmuxSocket
	t.Cleanup(func() { initTTY, outsideTmuxSocket = oldTTY, oldRule })
	initTTY = func(*cobra.Command) bool { return true }
	outsideTmuxSocket = func() string { return socket }
	return dir
}

func userConfig(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "config", "cairn", "cairn.toml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func loadedConfig(t *testing.T, dir string) *config.Config {
	t.Helper()
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := config.Load(fsx.Root{Dir: "/"}, dirs, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// TestInitRefusesASetUpHome: cairn.toml in any form (a file, a dangling
// link) or a project file means the home is set up: init fails, writes
// nothing, records nothing, and its help leaves init out.
func TestInitRefusesASetUpHome(t *testing.T) {
	for _, tc := range []struct {
		name string
		prep func(t *testing.T, dir string)
	}{
		{"cairn.toml", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "config", "cairn", "cairn.toml"), "# mine\n[ui.web]\nport = 7000\n")
		}},
		{"dangling link", func(t *testing.T, dir string) {
			if err := os.MkdirAll(filepath.Join(dir, "config", "cairn"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(dir, "dotfiles", "cairn.toml"), filepath.Join(dir, "config", "cairn", "cairn.toml")); err != nil {
				t.Fatal(err)
			}
		}},
		{"projects", func(t *testing.T, dir string) { addProject(t, "api", dir) }},
		// An upgraded home with no config file and no project: its
		// sessions live on the default server, init must not move them.
		{"v2 history and stamp", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "state", "cairn", "history.jsonl"), "")
			writeFile(t, filepath.Join(dir, "state", "cairn", "modules-baseline.json"), `{"from":"v2"}`+"\n")
		}},
		{"v2 stamp only", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "state", "cairn", "modules-baseline.json"), `{"from":"v2"}`+"\n")
		}},
		{"history, no stamp", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "state", "cairn", "history.jsonl"), "")
		}},
		{"cairn units", func(t *testing.T, dir string) {
			writeFile(t, filepath.Join(dir, "config", "systemd", "user", "cairn-up.service"), "[Unit]\n")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := initEnv(t, "")
			tc.prep(t, dir)
			before := snapshotTree(t, dir)
			for _, args := range [][]string{{"init"}, {"init", "--yes"}} {
				out, err := runHost(t, "1\nown\ny\nhttps://ntfy.sh/x\n", args...)
				if err == nil || !strings.Contains(err.Error(), "already set up here") {
					t.Fatalf("%v: %v\n%s", args, err, out)
				}
			}
			if after := snapshotTree(t, dir); after != before {
				t.Fatalf("init changed the home:\nbefore %s\nafter  %s", before, after)
			}
			if out := mustRun(t, "", "--help"); strings.Contains(out, "\n  init ") {
				t.Fatalf("help lists init on a set-up home:\n%s", out)
			}
		})
	}
}

// snapshotTree lists every path below dir with its size and content
// (small files only).
func snapshotTree(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(p, filepath.Join(dir, "run")) || strings.HasSuffix(p, ".lock") {
			return nil // the runtime dir and locks are no change of the home
		}
		b.WriteString(p + " " + fi.Mode().String())
		if fi.Mode().IsRegular() && !strings.HasSuffix(p, ".json") {
			c, _ := os.ReadFile(p)
			b.WriteString(" " + string(c))
		}
		b.WriteString("\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// TestInitYes: every default without a question; the file is short and
// loads, nothing is pinned, no tmux server is written (the home keeps the
// one it uses, named in the question), help stops listing init and undo
// removes the file.
func TestInitYes(t *testing.T) {
	for _, tc := range []struct{ rule, says string }{{"", "keep your default server"}, {"cairn", "keep the separate `cairn` socket"}} {
		dir := initEnv(t, tc.rule)
		if out := mustRun(t, "", "--help"); !strings.Contains(out, "\n  init ") {
			t.Fatalf("a fresh home's help lacks init:\n%s", out)
		}
		out := mustRun(t, "", "init", "--yes")
		for _, w := range []string{"wrote ", "cairn undo ", "`cairn` home · `cairn web` browser · `:` everything else", tc.says, "1. tmux", "2. Phone"} {
			if !strings.Contains(out, w) {
				t.Fatalf("output lacks %q:\n%s", w, out)
			}
		}
		body := userConfig(t, dir)
		if n := strings.Count(body, "\n"); n > 30 {
			t.Fatalf("cairn.toml has %d lines:\n%s", n, body)
		}
		if got := loadedConfig(t, dir).Tmux.Socket; got != "" || !strings.Contains(body, "# socket = ") {
			t.Fatalf("--yes wrote socket %q:\n%s", got, body)
		}
		if ps, _ := filepath.Glob(filepath.Join(dir, "config", "cairn", "projects", "*.toml")); len(ps) != 0 {
			t.Fatalf("--yes pinned %v", ps)
		}
		if fi, err := os.Stat(filepath.Join(dir, "config", "cairn", "cairn.toml")); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v %v", fi, err)
		}
		if out := mustRun(t, "", "--help"); strings.Contains(out, "\n  init ") {
			t.Fatalf("help lists init after it ran:\n%s", out)
		}
		mustRun(t, "", "undo")
		if _, err := os.Lstat(filepath.Join(dir, "config", "cairn", "cairn.toml")); !os.IsNotExist(err) {
			t.Fatalf("undo left cairn.toml: %v", err)
		}
	}
}

// TestInitNeedsATerminalOrYes: without a terminal and without --yes it
// asks nothing and writes nothing.
func TestInitNeedsATerminalOrYes(t *testing.T) {
	dir := initEnv(t, "")
	initTTY = func(*cobra.Command) bool { return false }
	if out, err := runHost(t, "", "init"); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := os.Lstat(filepath.Join(dir, "config", "cairn", "cairn.toml")); !os.IsNotExist(err) {
		t.Fatal("cairn.toml written")
	}
}

// TestInitAsks: the repositories with conversations are offered (imported
// on the first run), the picked one becomes a project with the command
// shown, a bad answer is asked again, the socket answer is written and
// the hooks question only shows when ~/.claude exists.
func TestInitAsks(t *testing.T) {
	dir := initEnv(t, "")
	repos := []string{filepath.Join(dir, "src", "api"), filepath.Join(dir, "src", "web")}
	for i, r := range repos {
		if err := os.MkdirAll(filepath.Join(r, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeClaudeTranscript(t, dir, nativeUUID(i+1), r, findT0.Add(time.Duration(i)*time.Hour), "fix the flaky test", "done")
	}
	out := mustRun(t, "9\n1\nnope\nseparate\n\n", "init")
	for _, w := range []string{"imported 2 conversations", "1  web", "2  api", "type numbers from the list", "own, separate, or Enter",
		"→ cairn project add web --root=" + repos[1] + " --template=shell", "3. Exact live state"} {
		if !strings.Contains(out, w) {
			t.Fatalf("output lacks %q:\n%s", w, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "config", "cairn", "projects", "web.toml")); err != nil {
		t.Fatalf("web not pinned: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "config", "cairn", "projects", "api.toml")); err == nil {
		t.Fatal("api pinned")
	}
	if got := loadedConfig(t, dir).Tmux.Socket; got != "cairn" {
		t.Fatalf("socket %q", got)
	}

	// No ~/.claude: no hooks question; a push URL notify.url refuses is
	// asked again.
	dir = initEnv(t, "")
	out = mustRun(t, "own\nhttp://example.com/topic\nhttps://ntfy.sh/made-up-topic\n", "init")
	if strings.Contains(out, "Exact live state") || !strings.Contains(out, "must be https://") || !strings.Contains(out, "2. Phone") {
		t.Fatalf("without ~/.claude:\n%s", out)
	}
	if cfg := loadedConfig(t, dir); cfg.Tmux.Socket != "default" || cfg.Notify.URL != "https://ntfy.sh/made-up-topic" {
		t.Fatalf("config %+v %+v\n%s", cfg.Tmux, cfg.Notify, out)
	}
}

// TestInitPickRepos: the pin answer.
func TestInitPickRepos(t *testing.T) {
	repos := []view.HomeProject{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	for in, want := range map[string]string{"": "", "a": "abc", "ALL": "abc", "3 1": "ca", "2,2": "b", " 1  2 ": "ab"} {
		got, ok := pickRepos(in, repos)
		ids := ""
		for _, p := range got {
			ids += p.ID
		}
		if !ok || ids != want {
			t.Errorf("%q: %q %v, want %q", in, ids, ok, want)
		}
	}
	for _, in := range []string{"0", "4", "x", "1 x", "-1"} {
		if _, ok := pickRepos(in, repos); ok {
			t.Errorf("%q accepted", in)
		}
	}
}

// TestInitInstallsHooks: yes to question 3 runs agent hooks install for
// claude, which shows its diff and asks before it writes.
func TestInitInstallsHooks(t *testing.T) {
	dir := initEnv(t, "")
	old := hubStdinTTY
	t.Cleanup(func() { hubStdinTTY = old })
	hubStdinTTY = func(*cobra.Command) bool { return true }
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	out := mustRun(t, "\ny\n\ny\n", "init")
	if !strings.Contains(out, "→ cairn agent hooks install --tool claude") || !strings.Contains(out, "Write this?") {
		t.Fatalf("output:\n%s", out)
	}
	b, err := os.ReadFile(filepath.Join(dir, ".claude", "settings.json"))
	if err != nil || !strings.Contains(string(b), "hooks") {
		t.Fatalf("settings.json: %v\n%s\n%s", err, b, out)
	}
}

// TestInitTOMLShape: the file init writes lists every module commented
// out with the guide, holds notify.url and stays within 30 lines.
func TestInitTOMLShape(t *testing.T) {
	for _, url := range []string{"", "https://ntfy.sh/topic"} {
		body := initTOML(initAnswers{socket: "cairn", url: url})
		if n := strings.Count(body, "\n"); n > 30 {
			t.Fatalf("%d lines:\n%s", n, body)
		}
		if !strings.Contains(body, "[notify]\n") || !strings.Contains(body, `url = "`+url+`"`) {
			t.Fatalf("notify (%q):\n%s", url, body)
		}
		for _, m := range config.ModuleNames {
			if !regexp.MustCompile(`(?m)^# ` + m + ` +=`).MatchString(body) {
				t.Errorf("module %s not listed:\n%s", m, body)
			}
		}
		if !strings.Contains(body, modulesGuide) || strings.Contains(strings.ToLower(body), "devlog") {
			t.Fatalf("guide link / owner words:\n%s", body)
		}
	}
}

// TestDefaultSurfaceAfterInit is spec v3 acceptance #3 on a fresh home
// after cairn init --yes: cairn.toml ≤ 30 lines, the main help ≤ 12
// entries, no module on, and no help that a newcomer meets names host,
// DevLog, nvim or servers (the TUI palette and the web rail have their
// own tests: TestPaletteHidesModulesThatAreOff, TestJSScreensNav).
func TestDefaultSurfaceAfterInit(t *testing.T) {
	dir := realModules(t)
	oldRule := outsideTmuxSocket
	t.Cleanup(func() { outsideTmuxSocket = oldRule })
	outsideTmuxSocket = func() string { return "" }
	mustRun(t, "", "init", "--yes")
	if n := strings.Count(userConfig(t, dir), "\n"); n > 30 {
		t.Fatalf("cairn.toml: %d lines", n)
	}
	for _, m := range config.ModuleNames {
		if moduleSet().On(m) {
			t.Errorf("module %s on after init", m)
		}
	}
	bad := regexp.MustCompile(`(?i)\b(host|devlog|nvim|neovim|servers)\b`)
	main, _ := runDoctor(t, "--help")
	entries := 0
	for _, l := range strings.Split(main, "\n") {
		if strings.HasPrefix(l, "  ") && !strings.HasPrefix(strings.TrimSpace(l), "-") && !strings.HasPrefix(l, "  cairn") {
			entries++
		}
	}
	if entries == 0 || entries > 12 {
		t.Errorf("main help has %d entries:\n%s", entries, main)
	}
	for _, args := range [][]string{{"--help"}, {"system", "--help"}, {"init", "--help"}, {"doctor", "--help"}, {"agent", "--help"},
		{"account", "--help"}, {"web", "--help"}, {"status", "--help"}} {
		out, err := runDoctor(t, args...)
		if err != nil {
			t.Fatal(err)
		}
		if m := bad.FindAllString(out, -1); len(m) > 0 {
			t.Errorf("%q names %q:\n%s", args, m, out)
		}
	}
}
