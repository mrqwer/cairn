package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/account"
	"github.com/mrqwer/cairn/v4/internal/desk/host"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// hostUsage is each terminal-session command's usage (--help prints it).
var hostUsage = map[string]string{
	"run":      "usage: cairn-desk run [--account NAME] claude|codex [tool args...]",
	"send":     "usage: cairn-desk send SESSION TEXT... (TEXT - reads stdin)\nSESSION: an id prefix, the folder name, or . (this folder)",
	"queue":    "usage: cairn-desk queue SESSION [--drop ID | --move ID POS | --release]\n--move POS 1 is next; --release types the next message despite text in the terminal",
	"sessions": "usage: cairn-desk sessions",
}

// accountEnv is the variable that points each tool at an account's dir.
var accountEnv = map[string]string{"claude": "CLAUDE_CONFIG_DIR", "codex": "CODEX_HOME"}

// runRun is `cairn-desk run [--account NAME] claude|codex [args...]`: the
// tool in this terminal, shared with the desk UI and `cairn-desk send`.
func runRun(ctx context.Context, args []string, stderr io.Writer) int {
	usage := "usage: cairn-desk run [--account NAME] claude|codex [tool args...]"
	var acct string
	for len(args) > 0 && strings.HasPrefix(args[0], "--account") {
		if v, ok := strings.CutPrefix(args[0], "--account="); ok {
			acct, args = v, args[1:]
		} else if args[0] == "--account" && len(args) > 1 {
			acct, args = args[1], args[2:]
		} else {
			say(stderr, usage)
			return 2
		}
	}
	if len(args) == 0 || accountEnv[args[0]] == "" {
		say(stderr, usage)
		return 2
	}
	tool := args[0]
	env := os.Environ()
	if acct != "" && acct != "main" {
		if !account.ValidName(acct) {
			say(stderr, "cairn-desk run: bad account name", strconv.Quote(acct))
			return 2
		}
		dirs, err := xdg.Resolve(os.Getenv)
		if err != nil {
			say(stderr, "cairn-desk run:", err)
			return 1
		}
		dir := account.Dir(dirs, tool, acct)
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			say(stderr, "cairn-desk run: no", tool, "account", acct, "(add it with cairn accounts)")
			return 1
		}
		env = append(env, accountEnv[tool]+"="+dir)
	}
	bin, err := exec.LookPath(tool)
	if err != nil {
		say(stderr, "cairn-desk run:", err)
		return 1
	}
	self, err := os.Executable()
	if err != nil {
		say(stderr, "cairn-desk run:", err)
		return 1
	}
	state, err := stateDir()
	if err != nil {
		say(stderr, "cairn-desk run:", err)
		return 1
	}
	// A closed terminal sends SIGHUP: end the tool as plain claude would end.
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGHUP)
	defer stop()
	code, err := host.Run(ctx, host.Options{State: state, Tool: tool, Account: acct, Bin: bin,
		Args: args[1:], Env: env, Self: self})
	if err != nil {
		say(stderr, "cairn-desk run:", err)
	}
	return code
}

// findSession picks one running session by id prefix, cwd folder name, or
// "." for the one started in the current dir.
func findSession(state, sel string) (host.Info, error) {
	infos, err := host.List(state)
	if err != nil {
		return host.Info{}, err
	}
	cwd, _ := os.Getwd()
	var hits []host.Info
	for _, i := range infos {
		if (len(sel) >= 4 && strings.HasPrefix(i.ID, sel)) || filepath.Base(i.CWD) == sel ||
			(sel == "." && filepath.Clean(i.CWD) == filepath.Clean(cwd)) {
			hits = append(hits, i)
		}
	}
	switch {
	case len(hits) == 1:
		return hits[0], nil
	case len(infos) == 0:
		return host.Info{}, errors.New("no session runs (start one with cairn-desk run claude)")
	case len(hits) == 0:
		return host.Info{}, fmt.Errorf("no session %q (see cairn-desk sessions)", sel)
	}
	return host.Info{}, fmt.Errorf("%q matches %d sessions; use more of the id (see cairn-desk sessions)", sel, len(hits))
}

func dialSession(sel string) (*host.Client, host.Info, error) {
	state, err := stateDir()
	if err != nil {
		return nil, host.Info{}, err
	}
	info, err := findSession(state, sel)
	if err != nil {
		return nil, info, err
	}
	c, err := host.Dial(info)
	return c, info, err
}

// runSend is `cairn-desk send SESSION TEXT...` (TEXT - reads stdin).
func runSend(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) < 2 {
		say(stderr, "usage: cairn-desk send SESSION TEXT... (TEXT - reads stdin)")
		return 2
	}
	text := strings.Join(args[1:], " ")
	if text == "-" {
		b, err := io.ReadAll(io.LimitReader(stdin, 256<<10+1))
		if err != nil {
			say(stderr, "cairn-desk send:", err)
			return 1
		}
		text = string(b)
	}
	c, _, err := dialSession(args[0])
	if err != nil {
		say(stderr, "cairn-desk send:", err)
		return 1
	}
	defer c.Close()
	it, pos, err := c.Send(ctx, text, "cli")
	if err != nil {
		say(stderr, "cairn-desk send:", err)
		return 1
	}
	if st, err := c.Status(ctx); err == nil && st.Held != "" {
		printf(stdout, "queued %s at %d, held: %s; send or clear it there, or: cairn-desk queue %s --release\n", it.ID, pos, st.Held, args[0])
		return 0
	}
	printf(stdout, "queued %s at %d (typed when the turn ends and the terminal is quiet)\n", it.ID, pos)
	return 0
}

// runQueue is `cairn-desk queue SESSION [--drop ID | --move ID POS]`.
func runQueue(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	usage := "usage: cairn-desk queue SESSION [--drop ID | --move ID POS | --release]"
	drop := len(args) == 3 && args[1] == "--drop"
	move := len(args) == 4 && args[1] == "--move"
	release := len(args) == 2 && args[1] == "--release"
	if len(args) != 1 && !drop && !move && !release {
		say(stderr, usage)
		return 2
	}
	c, _, err := dialSession(args[0])
	if err != nil {
		say(stderr, "cairn-desk queue:", err)
		return 1
	}
	defer c.Close()
	switch {
	case release: // "type anyway": the next one now, despite a draft in the terminal
		err = c.Release(ctx)
	case drop:
		err = c.Drop(ctx, args[2])
	case move:
		pos, perr := strconv.Atoi(args[3])
		if perr != nil {
			say(stderr, usage)
			return 2
		}
		err = c.Move(ctx, args[2], pos)
	}
	if err != nil {
		say(stderr, "cairn-desk queue:", err)
		return 1
	}
	items, err := c.Queue(ctx)
	if err != nil {
		say(stderr, "cairn-desk queue:", err)
		return 1
	}
	if len(items) == 0 {
		say(stdout, "queue is empty")
	} else if st, err := c.Status(ctx); err == nil && st.Held != "" {
		printf(stdout, "held: %s; send or clear it there, or: cairn-desk queue %s --release\n", st.Held, args[0])
	}
	for n, it := range items {
		first, _, more := strings.Cut(it.Text, "\n")
		if more {
			first += " …"
		}
		printf(stdout, "%d. %s  %-3s %s  %s\n", n+1, it.ID, it.From, it.At.Local().Format(time.TimeOnly), first)
	}
	return 0
}

// runSessions is `cairn-desk sessions`: the running hosted sessions.
func runSessions(ctx context.Context, stdout, stderr io.Writer) int {
	state, err := stateDir()
	if err != nil {
		say(stderr, "cairn-desk sessions:", err)
		return 1
	}
	infos, err := host.List(state)
	if err != nil {
		say(stderr, "cairn-desk sessions:", err)
		return 1
	}
	if len(infos) == 0 {
		say(stdout, "no session runs (start one with cairn-desk run claude)")
	}
	for _, i := range infos {
		st := host.Status{State: "?"}
		if c, err := host.Dial(i); err == nil {
			cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			if s, err := c.Status(cctx); err == nil {
				st = s
			}
			cancel()
			c.Close()
		}
		acct := i.Account
		if acct == "" {
			acct = "-"
		}
		printf(stdout, "%s  %-6s %-8s %-8s queue %d  %s\n", i.ID[:8], i.Tool, acct, st.State, st.QueueLen, i.CWD)
	}
	return 0
}
