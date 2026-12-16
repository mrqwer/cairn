package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/cli"
)

func main() {
	os.Exit(run())
}

// run executes cairn with a context cancelled by SIGINT or SIGTERM, so
// commands stop between steps and undo partial work (adopt's rollback,
// apply's cleanup) instead of dying in the middle. After the first signal
// the default handling is restored: a second Ctrl-C quits at once (also
// while a prompt waits for input).
func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	finished := make(chan struct{})
	go func() {
		<-ctx.Done()
		stop()
		select {
		case <-finished:
		default:
			// Only a command that can be in the middle of applying has a
			// step to finish; a read-only command or a prompt just ends.
			if !cli.MayBeMidApply() {
				return
			}
			fmt.Fprintln(os.Stderr, "cairn: interrupted; finishing the current step, the remaining steps are not run (press Ctrl-C again to quit at once)")
		}
	}()
	cmd := cli.NewRootCmd()
	cmd.SetOut(os.Stdout)
	err := execute(ctx, cmd)
	cli.FlushChanges() // what the command wrote, announced once at exit
	close(finished)
	stop()
	if err != nil {
		var ee *cli.ExitError
		if errors.As(err, &ee) {
			return ee.Code
		}
		var ce *cli.ChangedError
		if errors.As(err, &ce) {
			fmt.Fprintln(os.Stderr, "cairn:", ce)
			return ce.ExitCode()
		}
		fmt.Fprintln(os.Stderr, "cairn:", cli.Explain(err))
		return 1
	}
	return 0
}

// execute runs the command; a panic on its goroutine ends as one line
// (cli.ExplainPanic), not a trace, unless CAIRN_DEBUG is set.
func execute(ctx context.Context, cmd *cobra.Command) (err error) {
	if os.Getenv("CAIRN_DEBUG") == "" {
		defer func() {
			if p := recover(); p != nil {
				err = errors.New(cli.ExplainPanic(p))
			}
		}()
	}
	return cmd.ExecuteContext(ctx)
}
