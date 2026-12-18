package web_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/cli"
	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/testenv"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
)

// The cairn that web action tests run is this test binary re-run with
// CAIRN_WEB_CHILD set (the runner's binary is os.Executable):
//
//   - fake: a scripted cairn. Every run appends its argv to
//     $WEB_FAKE_DIR/ran and its CAIRN_ORIGIN to origin. A preview (an argv
//     with --json) prints the file preview and exits with preview.exit
//     (0 when absent); any other argv acts as the file run says (ok,
//     token, wait-int, sleep, changed: the CLI's refusal, exit 3).
//   - cli: the real cairn (internal/cli), as cmd/cairn runs it, in the
//     temp home its environment names. WEB_CLI_LOCKWAIT shortens the
//     confighub lock wait of config apply.
//   - flock: holds the flock on $WEB_FAKE_LOCK, prints "locked" and keeps
//     it until its stdin closes (a CLI writer in the middle of its work).
func TestMain(m *testing.M) {
	switch os.Getenv("CAIRN_WEB_CHILD") {
	case "fake":
		os.Exit(fakeCairn())
	case "cli":
		os.Exit(realCairn())
	case "flock":
		os.Exit(holdFlock())
	}
	testenv.Main(m)
}

func fakeFile(name string) string { return filepath.Join(os.Getenv("WEB_FAKE_DIR"), name) }

func appendFile(name, text string) {
	f, err := os.OpenFile(fakeFile(name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = f.WriteString(text)
	_ = f.Close()
}

func fakeCairn() int {
	args := os.Args[1:]
	appendFile("ran", strings.Join(args, " ")+"\n")
	appendFile("origin", os.Getenv("CAIRN_ORIGIN")+"\n")
	for _, a := range args {
		if a == "--stdin" {
			b, _ := io.ReadAll(os.Stdin)
			appendFile("stdin", string(b))
		}
	}
	for _, a := range args {
		if a == "--json" {
			b, err := os.ReadFile(fakeFile("preview"))
			if err != nil {
				b = []byte("{}\n")
			}
			_, _ = os.Stdout.Write(b)
			if c, err := os.ReadFile(fakeFile("preview.exit")); err == nil {
				n, _ := strconv.Atoi(strings.TrimSpace(string(c)))
				return n
			}
			return 0
		}
	}
	mode, _ := os.ReadFile(fakeFile("run"))
	switch strings.TrimSpace(string(mode)) {
	case "token":
		fmt.Println("token=" + "gh" + "p_" + strings.Repeat("Ab1", 12))
		fmt.Println("\x1b[31mred\x1b[0m plain")
		return 0
	case "corpus":
		// A hostile tool's output: the corpus secret, whole and split by
		// an escape, and the content corpus.
		sec := viewtest.Secret()
		fmt.Println("token " + sec)
		fmt.Println("split " + sec[:2] + "\x1b[1m" + sec[2:])
		fmt.Println("args --password " + viewtest.ArgSecret)
		for _, h := range viewtest.HostileStrings() {
			fmt.Println(h)
		}
		return 0
	case "wait-int":
		ints := make(chan os.Signal, 1)
		signal.Notify(ints, syscall.SIGINT)
		fmt.Println("waiting")
		appendFile("ready", "1")
		select {
		case <-ints:
			appendFile("int", "1")
			fmt.Println("stopped after this step")
			return 130
		case <-time.After(20 * time.Second):
			return 0
		}
	case "changed":
		fmt.Fprintln(os.Stderr, "cairn: prompt changed — open it")
		return 3
	case "sleep":
		appendFile("ready", "1")
		time.Sleep(20 * time.Second)
		return 0
	}
	fmt.Println("ran: " + strings.Join(args, " "))
	return 0
}

// realCairn is cmd/cairn's run: SIGINT and SIGTERM end the context.
func realCairn() int {
	if d, err := time.ParseDuration(os.Getenv("WEB_CLI_LOCKWAIT")); err == nil {
		confighub.SetApplyLockWaitForTest(d)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cmd := cli.NewRootCmd()
	cmd.SetOut(os.Stdout)
	err := cmd.ExecuteContext(ctx)
	if err != nil {
		var ee *cli.ExitError
		if errors.As(err, &ee) {
			return ee.Code
		}
		fmt.Fprintln(os.Stderr, "cairn:", err)
		return 1
	}
	return 0
}

func holdFlock() int {
	p := os.Getenv("WEB_FAKE_LOCK")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return 2
	}
	f, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return 2
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX); err != nil {
		return 2
	}
	fmt.Println("locked")
	_, _ = io.Copy(io.Discard, os.Stdin)
	return 0
}
