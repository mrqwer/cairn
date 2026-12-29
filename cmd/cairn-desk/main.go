// Command cairn-desk is cairn for any OS without tmux: a local web UI that
// runs claude and codex through their JSON protocols.
//
//	cairn-desk [--port N] [--no-browser]   start the UI on 127.0.0.1
//	cairn-desk mcp [--state DIR] [--no-approve]
//	                                       stdio MCP server (started by claude/codex)
//	cairn-desk hub …, cairn-desk handoff …  the team hub (same as cairn's commands)
//	cairn-desk run [--account NAME] claude|codex [args…]
//	                                       the tool in this terminal, shared with the UI and send
//	cairn-desk send SESSION TEXT…          queue a message for a running session
//	cairn-desk queue SESSION [--drop ID | --move ID POS | --release]
//	cairn-desk sessions                    the running sessions
//	cairn-desk hook …                      (internal: the tool's hooks report here)
//	cairn-desk --version
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/desk"
	"github.com/mrqwer/cairn/v4/internal/desk/host"
	"github.com/mrqwer/cairn/v4/internal/hub/hubcli"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// version is set at release time (-ldflags "-X main.version=...").
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func say(w io.Writer, a ...any) { _, _ = fmt.Fprintln(w, a...) }

func printf(w io.Writer, f string, a ...any) { _, _ = fmt.Fprintf(w, f, a...) }

func run(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if len(args) > 0 && args[0] == "mcp" {
		return runMCP(ctx, args[1:], stderr)
	}
	if len(args) > 0 && (args[0] == "hub" || args[0] == "handoff") {
		return runHub(ctx, args, stdout, stderr)
	}
	if len(args) > 1 && hostUsage[args[0]] != "" && (args[1] == "-h" || args[1] == "--help" || args[1] == "help") {
		say(stdout, hostUsage[args[0]])
		return 0
	}
	if len(args) > 0 {
		switch args[0] {
		case "run":
			return runRun(ctx, args[1:], stderr)
		case "send":
			return runSend(ctx, args[1:], os.Stdin, stdout, stderr)
		case "queue":
			return runQueue(ctx, args[1:], stdout, stderr)
		case "sessions":
			return runSessions(ctx, stdout, stderr)
		case "hook":
			return host.RunHook(args[1:], os.Stdin, stdout, stderr)
		}
	}
	fs := flag.NewFlagSet("cairn-desk", flag.ContinueOnError)
	fs.SetOutput(stderr)
	port := fs.Int("port", 0, "port on 127.0.0.1 (0: any free port)")
	noBrowser := fs.Bool("no-browser", false, "do not open the browser")
	showVersion := fs.Bool("version", false, "print the version and exit")
	fs.Usage = func() {
		say(stderr, "usage: cairn-desk [--port N] [--no-browser] | cairn-desk run|send|queue|sessions … | cairn-desk hub|handoff … | cairn-desk mcp | cairn-desk --version")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fs.Usage()
		return 2
	}
	if *showVersion {
		say(stdout, "cairn-desk", version)
		return 0
	}
	home, _ := os.UserHomeDir()
	state, err := stateDir()
	if err != nil {
		say(stderr, err)
		return 1
	}
	// cairn's folders: its accounts (cairn account add) run here too. On a
	// system where they cannot be told, only the tools' own folders.
	dirs, _ := xdg.Resolve(os.Getenv)
	srv, err := desk.New(desk.Options{Port: *port, State: state, Home: home, Dirs: dirs, Log: stderr})
	if err != nil {
		say(stderr, err)
		return 1
	}
	printf(stdout, "cairn-desk %s: open %s\n(press Ctrl-C to stop; this address is your password, keep it private)\n", version, srv.URL())
	if !*noBrowser {
		if err := desk.OpenBrowser(srv.LaunchURL()); err != nil {
			say(stderr, "cairn-desk: could not open a browser:", err)
		}
	}
	if err := srv.Serve(ctx); err != nil {
		say(stderr, "cairn-desk:", err)
		return 1
	}
	return 0
}

func stateDir() (string, error) {
	home, _ := os.UserHomeDir()
	return desk.StateDir(runtime.GOOS, os.Getenv, home)
}

// runMCP is `cairn-desk mcp`: the desk passes --state (its state dir, for
// the handoff tools) and, for codex, --no-approve (codex asks itself).
func runMCP(ctx context.Context, args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("cairn-desk mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	state := fs.String("state", "", "cairn-desk's state dir (default: the usual one)")
	noApprove := fs.Bool("no-approve", false, "serve no approve tool")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		say(stderr, "usage: cairn-desk mcp [--state DIR] [--no-approve]")
		return 2
	}
	if *state == "" {
		// Without a state dir there are no handoff tools; approve still works.
		*state, _ = stateDir()
	}
	if err := desk.RunMCP(ctx, os.Stdin, os.Stdout, stderr, os.Getenv, *state, !*noApprove); err != nil {
		say(stderr, "cairn-desk mcp:", err)
		return 1
	}
	return 0
}

// runHub runs `cairn-desk hub …` / `cairn-desk handoff …`: the shared
// commands with cairn-desk's own state dir (tokens and drafts there).
func runHub(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	state, err := stateDir()
	if err != nil {
		say(stderr, "cairn-desk:", err)
		return 1
	}
	root := &cobra.Command{Use: "cairn-desk", SilenceUsage: true, SilenceErrors: true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true}}
	root.AddCommand(hubcli.NewCmds(desk.HubEnv(state))...)
	root.SetArgs(args)
	root.SetIn(os.Stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if err := root.ExecuteContext(ctx); err != nil {
		say(stderr, "cairn-desk:", err)
		return 1
	}
	return 0
}
