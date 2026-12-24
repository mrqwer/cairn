// Command cairn-desk is cairn for any OS without tmux: a local web UI that
// runs claude and codex through their JSON protocols.
//
//	cairn-desk [--port N] [--no-browser]   start the UI on 127.0.0.1
//	cairn-desk mcp                         stdio MCP server (started by claude)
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

	"github.com/mrqwer/cairn/v4/internal/desk"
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
		if len(args) > 1 {
			say(stderr, "usage: cairn-desk mcp")
			return 2
		}
		if err := desk.RunMCP(ctx, os.Stdin, stdout, stderr, os.Getenv); err != nil {
			say(stderr, "cairn-desk mcp:", err)
			return 1
		}
		return 0
	}
	fs := flag.NewFlagSet("cairn-desk", flag.ContinueOnError)
	fs.SetOutput(stderr)
	port := fs.Int("port", 0, "port on 127.0.0.1 (0: any free port)")
	noBrowser := fs.Bool("no-browser", false, "do not open the browser")
	showVersion := fs.Bool("version", false, "print the version and exit")
	fs.Usage = func() {
		say(stderr, "usage: cairn-desk [--port N] [--no-browser] | cairn-desk mcp | cairn-desk --version")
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
	state, err := desk.StateDir(runtime.GOOS, os.Getenv, home)
	if err != nil {
		say(stderr, err)
		return 1
	}
	srv, err := desk.New(desk.Options{Port: *port, State: state, Home: home, Log: stderr})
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
