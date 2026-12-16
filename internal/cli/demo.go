package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/agents/usage"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// The demo's fixture (spec v3 §9.4): made-up conversations in made-up
// repositories, never anything of the person running it.
const (
	demoClaude   = 120
	demoCodex    = 30
	demoSocket   = "demo"
	demoSession  = "cairn"
	demoMarker   = ".cairn-demo"
	demoInDemo   = "in-demo"
	demoTmuxWait = 10 * time.Second
)

// demoRepos are the fixture's repositories; the first two are declared
// projects, the others implicit.
var demoRepos = []string{"api", "web", "cli", "infra", "docs", "mobile"}

// demoTitles are the first prompts of the made-up conversations.
var demoTitles = []string{
	"fix flaky integration test in CI", "add rate limiter to the public API", "migrate users table to UUID keys",
	"refactor auth middleware", "speed up docker build", "write release notes for v2.3", "debug memory leak in worker",
	"add dark mode toggle", "paginate search results", "set up terraform for staging", "investigate flaky e2e on macOS",
	"upgrade to Go 1.25", "review PR: retry with backoff", "document the deploy process", "add push notifications",
	"profile slow dashboard query", "split the payments service", "add OpenAPI schema validation",
}

// demoTool is the stand-in for claude and codex in the demo: no model, no
// network. Started by cairn it reports its state with cairn's own event
// command; the first one started after approve-once shows a permission
// prompt, the first after work-once stays working; else it echoes lines.
const demoTool = `#!/bin/sh
# A stand-in for claude and codex in the cairn demo: no model, no network.
d="$HOME/.demo"
# A hangup (the pane or its server goes away), TERM or INT ends it.
trap 'exit 0' HUP TERM INT
# Usage is made up: a usage fetch (codex app-server) gets nothing.
[ "$1" = app-server ] && exit 1
ev() {
  [ -n "$CAIRN_CONVERSATION" ] || return 0
  printf '%s' "$2" | cairn system event --conversation "$CAIRN_CONVERSATION" --kind "$1" --stdin-json 2>/dev/null
}
if mv "$d/approve-once" "$d/approve-taken" 2>/dev/null; then
  cat "$d/prompt.txt"
  ev tool '{"tool_name":"Bash","tool_input":{"command":"rm -rf build"}}'
  ev waiting '{"message":"Claude needs your permission to use Bash","notification_type":"permission_prompt"}'
  stty -icanon -echo min 1 2>/dev/null
  dd bs=1 count=1 of=/dev/null 2>/dev/null
  stty sane 2>/dev/null
  printf '\n● Bash(rm -rf build)\n  ⎿  done\n\n'
  ev idle '{}'
elif mv "$d/work-once" "$d/work-taken" 2>/dev/null; then
  printf '● Running the test suite (go test ./...)\n  ⎿  Running…\n'
  ev tool '{"tool_name":"Bash","tool_input":{"command":"go test ./..."}}'
  # Stays "working" while its pane and its parent are there.
  while [ -t 0 ] && kill -0 "$PPID" 2>/dev/null; do sleep 1; done
  exit 0
fi
printf '(demo) %s — a stand-in for the real tool; type a line\n' "$(basename "$0")"
cat "$d/input.txt"
while IFS= read -r line; do printf '● (demo) noted: %s\n' "$line"; done
`

// demoPrompt is the permission prompt the stand-in shows (the shape of
// claude's, so cairn reads it as one).
const demoPrompt = `● I'll clean the build directory.

● Bash(rm -rf build)
  ⎿  Running…

────────────────────────────────────────────────────────────────────────────────
 Bash command

   rm -rf build
   Remove the build directory

 Do you want to proceed?
 ❯ 1. Yes
   2. Yes, and don't ask again for rm commands in this project
   3. No, and tell Claude what to do differently (esc)
`

const demoInput = `╭──────────────────────────────────────────────────────────────────────────────╮
│ >                                                                            │
╰──────────────────────────────────────────────────────────────────────────────╯
`

// demoPaths are the places of a demo below its directory.
type demoPaths struct{ dir, home, rt, tmux string }

func demoAt(dir string) demoPaths {
	return demoPaths{dir: dir, home: filepath.Join(dir, "home"), rt: filepath.Join(dir, "run"), tmux: filepath.Join(dir, "tmux")}
}

// inDemo is the in-demo script: it runs a command (else a shell) with the
// demo's HOME, XDG dirs, tmux server and PATH, and none of the caller's
// cairn, tmux or tool variables.
func (p demoPaths) inDemo() string {
	q := shQuoteDemo
	return "#!/bin/sh\n# Runs a command inside the cairn demo in " + p.dir + " (made by cairn system demo).\n" +
		"for v in $(env | sed -n 's/^\\(CAIRN_[A-Za-z0-9_]*\\)=.*/\\1/p'); do unset \"$v\"; done\n" +
		"unset TMUX TMUX_PANE CLAUDE_CONFIG_DIR CODEX_HOME XDG_CONFIG_DIRS XDG_DATA_DIRS\n" +
		"HOME=" + q(p.home) + "; XDG_CONFIG_HOME=" + q(filepath.Join(p.home, ".config")) +
		"; XDG_STATE_HOME=" + q(filepath.Join(p.home, ".local", "state")) + "; XDG_DATA_HOME=" + q(filepath.Join(p.home, ".local", "share")) +
		"; XDG_CACHE_HOME=" + q(filepath.Join(p.home, ".cache")) + "; XDG_RUNTIME_DIR=" + q(p.rt) +
		"; TMUX_TMPDIR=" + q(p.tmux) + "; CAIRN_TMUX_SOCKET=" + demoSocket + "; PATH=" + q(filepath.Join(p.home, "bin")) + ":$PATH\n" +
		"export HOME XDG_CONFIG_HOME XDG_STATE_HOME XDG_DATA_HOME XDG_CACHE_HOME XDG_RUNTIME_DIR TMUX_TMPDIR CAIRN_TMUX_SOCKET PATH\n" +
		"[ $# -gt 0 ] || set -- \"${SHELL:-/bin/sh}\"\nexec \"$@\"\n"
}

func shQuoteDemo(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// demoUUID is the fixture's n-th native id.
func demoUUID(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", n) }

// writeDemoFixture writes the demo below p.dir: the home with 120 claude
// and 30 codex transcripts in 6 repositories (times before now), the
// stand-in tools and cairn on its PATH (exe), and the in-demo script.
func writeDemoFixture(p demoPaths, exe string, now time.Time) error {
	for _, d := range []string{p.rt, p.tmux, filepath.Join(p.home, "bin"), filepath.Join(p.home, ".demo")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	files := map[string]string{
		filepath.Join(p.dir, demoMarker):               "made by cairn system demo; cairn system demo --clean removes this directory\n",
		filepath.Join(p.home, ".demo", "prompt.txt"):   demoPrompt,
		filepath.Join(p.home, ".demo", "input.txt"):    demoInput,
		filepath.Join(p.home, "code", "README"):        "Made-up repositories of the cairn demo.\n",
		filepath.Join(p.home, ".claude", "README"):     "Made-up transcripts of the cairn demo.\n",
		filepath.Join(p.home, ".codex", "config.toml"): "",
	}
	for f, body := range files {
		if err := writeDemoFile(f, body, 0o600); err != nil {
			return err
		}
	}
	for _, s := range []struct{ name, body string }{{"claude", demoTool}, {"codex", demoTool}} {
		if err := writeDemoFile(filepath.Join(p.home, "bin", s.name), s.body, 0o755); err != nil {
			return err
		}
	}
	if err := writeDemoFile(filepath.Join(p.dir, demoInDemo), p.inDemo(), 0o755); err != nil {
		return err
	}
	if err := os.Symlink(exe, filepath.Join(p.home, "bin", "cairn")); err != nil {
		return err
	}
	for _, r := range demoRepos {
		if err := os.MkdirAll(filepath.Join(p.home, "code", r, ".git"), 0o755); err != nil {
			return err
		}
	}
	for i := range demoClaude + demoCodex {
		repo := filepath.Join(p.home, "code", demoRepos[i%len(demoRepos)])
		cwd := repo
		if i%4 == 3 {
			cwd = filepath.Join(repo, "internal")
		}
		at := now.Add(-time.Duration(i*i/4+3) * time.Minute).UTC()
		title := demoTitles[i%len(demoTitles)]
		reply := "Done: " + title + ". Tests pass."
		var err error
		if i < demoClaude {
			err = writeDemoClaude(p.home, demoUUID(i+1), cwd, at, title, reply)
		} else {
			err = writeDemoCodex(p.home, demoUUID(i+1), cwd, at, title, reply)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func writeDemoFile(p, body string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(body), mode) //nolint:gosec // the stand-in tools must be executable
}

// writeTranscript writes a transcript last changed at last.
func writeTranscript(p, body string, last time.Time) error {
	if err := writeDemoFile(p, body, 0o600); err != nil {
		return err
	}
	return os.Chtimes(p, last, last)
}

func jsonLines(recs ...any) (string, error) {
	var b strings.Builder
	for _, r := range recs {
		j, err := json.Marshal(r)
		if err != nil {
			return "", err
		}
		b.Write(j)
		b.WriteByte('\n')
	}
	return b.String(), nil
}

// writeDemoClaude writes a claude transcript where claude keeps them.
func writeDemoClaude(home, native, cwd string, at time.Time, texts ...string) error {
	var recs []any
	for i, tx := range texts {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		recs = append(recs, map[string]any{"type": role, "sessionId": native, "cwd": cwd,
			"timestamp": at.Add(time.Duration(i) * time.Minute).Format(time.RFC3339Nano),
			"message":   map[string]any{"role": role, "content": []any{map[string]any{"type": "text", "text": tx}}}})
	}
	body, err := jsonLines(recs...)
	if err != nil {
		return err
	}
	enc := strings.ReplaceAll(cwd, string(filepath.Separator), "-")
	return writeTranscript(filepath.Join(home, ".claude", "projects", enc, native+".jsonl"), body, at.Add(time.Duration(len(texts))*time.Minute))
}

// writeDemoCodex writes a codex rollout where codex keeps them.
func writeDemoCodex(home, native, cwd string, at time.Time, texts ...string) error {
	rec := func(typ string, t time.Time, payload map[string]any) any {
		return map[string]any{"timestamp": t.Format("2006-01-02T15:04:05.000Z"), "type": typ, "payload": payload}
	}
	recs := []any{rec("session_meta", at, map[string]any{"id": native, "cwd": cwd, "timestamp": at.Format(time.RFC3339)})}
	for i, tx := range texts {
		role, part := "user", "input_text"
		if i%2 == 1 {
			role, part = "assistant", "output_text"
		}
		recs = append(recs, rec("response_item", at.Add(time.Duration(i)*time.Minute), map[string]any{"type": "message", "role": role,
			"content": []any{map[string]any{"type": part, "text": tx}}}))
	}
	body, err := jsonLines(recs...)
	if err != nil {
		return err
	}
	dir := filepath.Join(home, ".codex", "sessions", at.Format("2006"), at.Format("01"), at.Format("02"))
	return writeTranscript(filepath.Join(dir, "rollout-"+at.Format("2006-01-02T15-04-05")+"-"+native+".jsonl"), body, at.Add(time.Duration(len(texts))*time.Minute))
}

// demoUsage is the made-up plan usage: claude main near its 5-hour limit
// (so the switch hint shows), claude work low, codex main fine.
func demoUsage(home string, now time.Time) error {
	w := func(l string, pct float64, in time.Duration) usage.Window {
		return usage.Window{Label: l, Percent: pct, ResetsAt: now.Add(in)}
	}
	r := usage.Report{UpdatedAt: now, Accounts: []usage.Account{
		{Tool: "claude", Name: "main", Email: "dev@example.com", Plan: "max", State: usage.StateOK, FetchedAt: now,
			Windows: []usage.Window{w("5h", 92, 134*time.Minute), w("7d", 45, 99*time.Hour)}},
		{Tool: "claude", Name: "work", Email: "dev@example.org", Plan: "team", State: usage.StateOK, FetchedAt: now,
			Windows: []usage.Window{w("5h", 12, 134*time.Minute), w("7d", 30, 99*time.Hour)}},
		{Tool: "codex", Name: "main", Plan: "plus", State: usage.StateOK, FetchedAt: now,
			Windows: []usage.Window{w("5h", 38, 200*time.Minute), w("7d", 21, 120*time.Hour)}},
	}}
	return usage.Save(xdg.Dirs{State: filepath.Join(home, ".local", "state", "cairn")}, r)
}

// demoRun runs argv inside the demo (through in-demo), its output kept
// for an error.
func (p demoPaths) run(ctx context.Context, argv ...string) (string, error) {
	c := exec.CommandContext(ctx, filepath.Join(p.dir, demoInDemo), argv...) //nolint:gosec // the demo's own script
	c.Dir = p.home
	out, err := c.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s: %w\n%s", strings.Join(argv, " "), err, out)
	}
	return string(out), nil
}

// waitGone waits until path is gone (a stand-in took its marker).
func waitGone(ctx context.Context, path string) bool {
	for end := time.Now().Add(demoTmuxWait); time.Now().Before(end) && ctx.Err() == nil; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return true
		}
	}
	return false
}

// demoDeclared are the repositories the demo declares as projects; the
// others stay implicit.
const demoDeclared = 4

// startDemo fills the demo's cairn: the import, a second account, four
// declared projects on the demo's tmux server, made-up usage, one
// conversation asking permission and one working, and the TUI in session
// cairn.
func startDemo(ctx context.Context, p demoPaths) error {
	steps := [][]string{{"cairn", "agent", "import"}, {"cairn", "account", "add", "claude", "work", "--no-login"}}
	for _, r := range demoRepos[:demoDeclared] {
		steps = append(steps, []string{"cairn", "project", "add", r, "--root", filepath.Join(p.home, "code", r), "--template", "shell"})
	}
	steps = append(steps, []string{"cairn", "sync"})
	for _, s := range steps {
		if _, err := p.run(ctx, s...); err != nil {
			return err
		}
	}
	// Logged in, as far as cairn can tell: the login files exist, holding
	// no token (so no usage is ever fetched with them).
	for _, f := range []string{filepath.Join(p.home, ".claude", ".credentials.json"), filepath.Join(p.home, ".codex", "auth.json"),
		filepath.Join(p.home, ".local", "share", "cairn", "accounts", "claude", "work", ".credentials.json")} {
		if err := writeDemoFile(f, "{}\n", 0o600); err != nil {
			return err
		}
	}
	if err := demoUsage(p.home, time.Now()); err != nil {
		return err
	}
	for _, a := range []struct{ marker, project, name string }{
		{"approve-once", "api", "clean the build dir"},
		{"work-once", "web", "speed up docker build"},
	} {
		m := filepath.Join(p.home, ".demo", a.marker)
		if err := writeDemoFile(m, "", 0o600); err != nil {
			return err
		}
		if _, err := p.run(ctx, "cairn", "agent", "new", "claude", "--project", a.project, "--name", a.name, "--now", "--no-switch"); err != nil {
			return err
		}
		if !waitGone(ctx, m) {
			return fmt.Errorf("the demo's stand-in tool did not start (%s is still there)", m)
		}
	}
	if _, err := p.run(ctx, "tmux", "-L", demoSocket, "new-session", "-d", "-s", demoSession, "-x", "132", "-y", "38", "cairn"); err != nil {
		return err
	}
	return ctx.Err()
}

// cleanDemo stops the demo's tmux server and every process of the demo
// (demoProcs), and removes its directory. It refuses a directory the demo did not make
// (no regular marker in it) and a link to one; it runs nothing from the
// directory it removes.
func cleanDemo(dir string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s is no cairn demo (not a directory, or a link); nothing removed", dir)
	}
	if fi, err := os.Lstat(filepath.Join(dir, demoMarker)); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is no cairn demo (no %s in it); nothing removed", dir, demoMarker)
	}
	p := demoAt(dir)
	// tmux falls back to /tmp when TMUX_TMPDIR is missing: only the demo's
	// own, real directory is ever addressed.
	var panes []int
	if fi, err := os.Lstat(p.tmux); err == nil && fi.IsDir() {
		tm := func(args ...string) *exec.Cmd {
			c := exec.Command("tmux", append([]string{"-L", demoSocket}, args...)...) //nolint:gosec // fixed argv
			c.Env = []string{"PATH=" + os.Getenv("PATH"), "TMUX_TMPDIR=" + p.tmux}
			return c
		}
		out, _ := tm("list-panes", "-a", "-F", "#{pane_pid}").Output()
		for _, f := range strings.Fields(string(out)) {
			if pid, err := strconv.Atoi(f); err == nil && pid > 1 {
				panes = append(panes, pid)
			}
		}
		_ = tm("kill-server").Run()
	}
	for range 2 { // a process that wrote into the tree as it ended
		if err := killDemoProcs(dir, panes); err != nil {
			return err
		}
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	return nil
}

// demoProcs are the processes of the demo in dir, never this one or an
// ancestor of it. On Linux: those whose environment holds the entry
// HOME=<dir>/home, which every demo process inherits from in-demo or the
// demo's tmux server (a viewer of a demo file, a shell cd'd into it or a
// command line naming it is not one). Without /proc: the process groups
// of panes, the demo's tmux server's pane processes listed before it was
// stopped.
func demoProcs(dir string, panes []int) []int {
	spare := map[int]bool{os.Getpid(): true}
	for pid := os.Getppid(); pid > 1 && !spare[pid]; pid = parentOf(pid) {
		spare[pid] = true
	}
	var pids []int
	if runtime.GOOS != "linux" {
		self := syscall.Getpgrp()
		for _, pid := range panes {
			if spare[pid] || syscall.Kill(pid, 0) != nil {
				continue
			}
			if g, err := syscall.Getpgid(pid); err == nil && g != self && g > 1 {
				pids = append(pids, -g) // the pane's process group
			} else if err == nil {
				pids = append(pids, pid)
			}
		}
		return pids
	}
	entry := "HOME=" + filepath.Join(dir, "home")
	es, _ := os.ReadDir("/proc")
	for _, e := range es {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || spare[pid] {
			continue
		}
		env, _ := os.ReadFile(filepath.Join("/proc", e.Name(), "environ"))
		for _, kv := range strings.Split(string(env), "\x00") {
			if kv == entry {
				pids = append(pids, pid)
				break
			}
		}
	}
	return pids
}

// parentOf is pid's parent (0 when unknown): /proc on Linux, else ps.
func parentOf(pid int) int {
	if b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid)); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			if v, ok := strings.CutPrefix(l, "PPid:"); ok {
				n, _ := strconv.Atoi(strings.TrimSpace(v))
				return n
			}
		}
		return 0
	}
	out, _ := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output() //nolint:gosec // a number
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}

// killDemoProcs ends the demo's processes (a negative pid is a process
// group): TERM, then KILL after 2 s; an error names those still alive
// after 5 s.
func killDemoProcs(dir string, panes []int) error {
	start := time.Now()
	for sig := syscall.SIGTERM; ; time.Sleep(100 * time.Millisecond) {
		pids := demoProcs(dir, panes)
		if len(pids) == 0 {
			return nil
		}
		if time.Since(start) > 2*time.Second {
			sig = syscall.SIGKILL
		}
		if time.Since(start) > 5*time.Second {
			return fmt.Errorf("demo processes still running: %v", pids)
		}
		for _, pid := range pids {
			_ = syscall.Kill(pid, sig)
		}
	}
}

func newDemoCmd() *cobra.Command {
	var dir, clean string
	var noAttach, keep bool
	cmd := &cobra.Command{
		Use:     "demo [--dir D] [--no-attach] [--keep] | --clean D",
		Short:   "A throw-away cairn with made-up conversations, on a tmux server of its own",
		Example: "  cairn system demo\n  cairn system demo --no-attach   # then: <dir>/in-demo cairn web\n  cairn system demo --clean <dir>",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if clean != "" {
				if err := cleanDemo(clean); err != nil {
					return err
				}
				cmd.Printf("removed the demo in %s\n", clean)
				return nil
			}
			if _, err := exec.LookPath("tmux"); err != nil {
				return errors.New("the demo needs tmux (3.2 or later) on PATH")
			}
			exe, err := exePath()
			if err != nil {
				return err
			}
			if dir == "" {
				if dir, err = os.MkdirTemp("", "cairn-demo-"); err != nil {
					return err
				}
			} else if err := os.Mkdir(dir, 0o700); err != nil {
				return fmt.Errorf("--dir must name a new directory: %w", err)
			}
			if dir, err = filepath.Abs(dir); err != nil {
				return err
			}
			p := demoAt(dir)
			// A hangup, Ctrl-C or TERM, while it builds or while attached,
			// removes the demo (attached: unless --keep).
			ctx, stop := signal.NotifyContext(ctxOf(cmd), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
			defer stop()
			cmd.Printf("building the demo in %s …\n", dir)
			if err := writeDemoFixture(p, exe, time.Now()); err != nil {
				_ = os.RemoveAll(dir)
				return err
			}
			if err := startDemo(ctx, p); err != nil {
				if cerr := cleanDemo(dir); cerr != nil {
					return cerr
				}
				if ctx.Err() != nil {
					return errors.New("interrupted; the demo is removed")
				}
				return err
			}
			in := filepath.Join(dir, demoInDemo)
			cmd.Printf("cairn demo: %d made-up conversations (claude %d · codex %d) in %d repos, accounts claude main and work.\n",
				demoClaude+demoCodex, demoClaude, demoCodex, len(demoRepos))
			cmd.Printf("  attach:  %s tmux -L %s attach -t %s\n", in, demoSocket, demoSession)
			cmd.Printf("  browser: %s cairn web\n", in)
			cmd.Printf("  remove:  cairn system demo --clean %s\n", dir)
			if noAttach || !isTerminal(os.Stdin) {
				return nil
			}
			c := exec.CommandContext(ctx, in, "tmux", "-L", demoSocket, "attach", "-t", demoSession) //nolint:gosec // the demo's own script
			c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, os.Stderr
			_ = c.Run()
			if keep {
				return nil
			}
			if err := cleanDemo(dir); err != nil {
				return err
			}
			cmd.Println("demo removed")
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&dir, "dir", "", "build it in this new directory (default: in $TMPDIR)")
	f.BoolVar(&noAttach, "no-attach", false, "start it, print how to reach it, leave it running")
	f.BoolVar(&keep, "keep", false, "keep the demo after the attached session ends")
	f.StringVar(&clean, "clean", "", "stop and remove the demo in this directory")
	return cmd
}
