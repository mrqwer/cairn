package cli

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/config"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/view/run"
	"github.com/mrqwer/cairn/v4/internal/web"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

var (
	// browserLookPath finds xdg-open (tests swap it: no real browser).
	browserLookPath = exec.LookPath
	// openBrowser opens url in the user's browser (tests record it).
	openBrowser = launchBrowser
)

// launchBrowser runs xdg-open url when xdg-open is installed; without it
// the printed URL is all there is.
func launchBrowser(url string) error {
	p, err := browserLookPath("xdg-open")
	if err != nil {
		return nil
	}
	c := exec.Command(p, url)
	if err := c.Start(); err != nil {
		return err
	}
	go func() { _ = c.Wait() }()
	return nil
}

func newWebCmd() *cobra.Command {
	var (
		o              web.Options
		noOpen, urlOut bool
		keepToken      bool
	)
	cmd := &cobra.Command{
		Use:   "web [--port N] [--no-open] [--read-only] [--listen ADDR --insecure-remote] | --url",
		Short: "Serve the dashboard on loopback; --url prints the running URL",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if urlOut && cmd.Flags().NFlag() > 1 {
				return errors.New("--url takes no other flag")
			}
			if keepToken {
				dirs, err := xdg.Resolve(os.Getenv)
				if err != nil {
					return err
				}
				if o.Token, err = keptToken(dirs); err != nil {
					return err
				}
			}
			return runWeb(cmd, o, noOpen, urlOut)
		},
	}
	f := cmd.Flags()
	f.IntVar(&o.Port, "port", 0, "port to listen on (default ui.web.port; 0 picks a free one)")
	f.BoolVar(&noOpen, "no-open", false, "do not open a browser")
	f.BoolVar(&o.ReadOnly, "read-only", false, "refuse every action")
	f.StringVar(&o.Listen, "listen", "", "IP address to listen on (default 127.0.0.1; beyond loopback needs --insecure-remote)")
	f.BoolVar(&o.InsecureRemote, "insecure-remote", false, "allow --listen beyond loopback: read-only, no TLS")
	f.BoolVar(&urlOut, "url", false, "print the running server's URL and exit")
	f.BoolVar(&keepToken, "keep-token", false, "keep the token across restarts (in <state>/web/token): the service's open pages stay signed in")
	cmd.AddCommand(newWebServiceCmd(), newWebPairCmd(), newWebPhoneCmd())
	return cmd
}

// runWeb prints the URL of a running server, or serves until the command's
// context ends (Ctrl-C, SIGTERM or SIGHUP), with the runtime file written
// while it runs. The check for a running server and the runtime file's
// write happen under the runtime lock, so two launches never both serve.
func runWeb(cmd *cobra.Command, o web.Options, noOpen, urlOut bool) error {
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return err
	}
	// A closed terminal ends the server like Ctrl-C: the file is removed.
	ctx, stopSignals := signal.NotifyContext(ctxOf(cmd), syscall.SIGHUP)
	defer stopSignals()
	unlock, err := web.LockRuntime(dirs)
	if err != nil {
		return fmt.Errorf("cairn web cannot lock %s: %w", dirs.Runtime, err)
	}
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()
	ri, ok, err := web.ReadRuntime(dirs)
	if err != nil {
		return err
	}
	if ok && ri.Live() {
		if err := sameFlags(cmd, o, ri); err != nil {
			return err
		}
		shown := ri.Addr() + view.WebAddrHint
		if urlOut {
			shown = ri.URL()
		}
		_, err := fmt.Fprintln(out, shown)
		return err
	}
	if urlOut {
		_, _ = fmt.Fprintln(errOut, view.WebNotRunning)
		return &ExitError{Code: 1}
	}
	port, theme, origin, err := configWeb(dirs)
	if err != nil {
		return err
	}
	if !cmd.Flags().Changed("port") {
		o.Port = port
	}
	o.Theme = theme
	o.Origin = origin
	e, err := viewEnv(cmd)
	if err != nil {
		return err
	}
	// Actions run this binary as a child (U4); resolved once, here.
	bin, err := run.ResolveBinary()
	if err != nil {
		return fmt.Errorf("cairn web cannot find its own binary: %w", err)
	}
	trigger := make(chan bool, 1)
	ib := hubInbox(ctx, dirs, errOut)
	s, err := web.New(o, web.Deps{Source: view.NewSource(e), Dirs: dirs, Now: time.Now, Watcher: view.NewWatcher(e, time.Now),
		Runner: run.NewRunner(bin, "web", "web", e.Socket, os.Environ()), Stderr: errOut, Tools: uiTools(e),
		Import: func(ctx context.Context, progress func(view.ImportProgress)) error {
			_, err := autoImport(ctx, progress)
			return err
		},
		RefreshUsage: func(force bool) {
			select {
			case trigger <- force:
			default:
			}
		},
		Hub: ib})
	if err != nil {
		return err
	}
	ln, err := s.Listen()
	if err != nil {
		return fmt.Errorf("cairn web cannot listen: %w", err)
	}
	mine := web.RuntimeInfo{PID: os.Getpid(), Port: s.Port(), Token: s.Token(), Started: time.Now().UTC(), Listen: s.Bind(), ReadOnly: s.ReadOnly()}
	if err := web.WriteRuntime(dirs, mine); err != nil {
		_ = ln.Close()
		return fmt.Errorf("cairn web cannot write %s: %w", web.RuntimePath(dirs), err)
	}
	defer func() { _ = web.RemoveRuntime(dirs, mine) }()
	unlock()
	locked = false
	// The token is never printed: a service's stdout is the journal, and
	// a kept token never rotates. The address is, with where the URL is
	// (cairn web --url reads the 0600 runtime file); the browser launcher,
	// whose argv every local user can read, gets a single-use code.
	if _, err := fmt.Fprintln(out, s.Addr()+view.WebAddrHint); err != nil {
		_ = ln.Close()
		return err
	}
	if !noOpen {
		u, err := s.LaunchURL()
		if err == nil {
			err = openBrowser(u)
		}
		if err != nil {
			_, _ = fmt.Fprintf(errOut, "cannot open a browser (%v); open the URL above\n", err)
		}
	}
	// The refresher writes the usage cache and the change bus: it ends
	// with the server, and the command returns only once it has (a
	// refresh still running would write after cairn web is gone).
	lctx, stop := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() { usageLoop(lctx, trigger) })
	// The hub follower (it waits while no hub is joined): toasts and the unread count.
	wg.Go(func() { _ = ib.Run(lctx) })
	defer func() {
		stop()
		wg.Wait()
	}()
	s.MaybeImport()
	return s.Serve(ctx, ln)
}

// usageEvery is how often the web server refreshes the usage cache.
var usageEvery = time.Minute

// usageLoop refreshes the usage cache now, then every usageEvery and
// when asked (force: even a cache just written), until ctx ends. One
// refresh at a time: a request while one runs waits as one (the channel
// holds one), and a refresh another process runs is skipped.
func usageLoop(ctx context.Context, trigger <-chan bool) {
	t := time.NewTicker(usageEvery)
	defer t.Stop()
	force := false
	for {
		_, _ = refreshUsage(ctx, 0, force)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			force = false
		case force = <-trigger:
		}
	}
}

// sameFlags refuses a second launch whose --read-only, --listen or --port,
// when given, differ from the running server ri's.
func sameFlags(cmd *cobra.Command, o web.Options, ri web.RuntimeInfo) error {
	f := cmd.Flags()
	differs := f.Changed("read-only") && o.ReadOnly != ri.ReadOnly ||
		f.Changed("port") && o.Port != 0 && o.Port != ri.Port
	if f.Changed("listen") {
		bind, err := web.CanonicalListen(o.Listen)
		if err != nil {
			return err
		}
		differs = differs || bind != ri.Listen
	}
	if differs {
		return errors.New(view.WebAlreadyRunning(ri.Addr(), ri.Listen, ri.Port, ri.ReadOnly))
	}
	return nil
}

// configWeb is ui.web.port, ui.web.theme and ui.web.origin, refused when invalid.
func configWeb(dirs xdg.Dirs) (int, string, string, error) {
	cfg, _, err := config.Load(fsx.Root{Dir: "/"}, dirs, os.Getenv)
	if err != nil {
		return 0, "", "", err
	}
	for _, fe := range cfg.Validate() {
		if fe.Key == "ui.web.port" || fe.Key == "ui.web.theme" || fe.Key == "ui.web.origin" {
			return 0, "", "", fe
		}
	}
	return cfg.UI.Web.Port, cfg.UI.Web.Theme, cfg.UI.Web.Origin, nil
}

// keptToken is the token kept in <state>/web/token, made once: a
// regular 0600 file of this user in a 0700 directory, never followed
// through a symlink, written atomically. A file that fails those checks
// is refused, naming it.
func keptToken(dirs xdg.Dirs) (string, error) {
	dir := filepath.Join(dirs.State, "web")
	path := filepath.Join(dir, "token")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if fi, err := os.Lstat(dir); err != nil {
		return "", err
	} else if st, ok := fi.Sys().(*syscall.Stat_t); !fi.IsDir() || !ok || int(st.Uid) != os.Getuid() {
		return "", fmt.Errorf("cairn web will not keep its token in %s: it must be a directory of yours, not a link", dir)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", err
	}
	b, ok, err := web.ReadPrivate(path, 4<<10)
	if err != nil {
		return "", err
	}
	if ok {
		if t := strings.TrimSpace(string(b)); len(t) >= 32 {
			return t, nil
		}
	}
	if _, err := os.Lstat(path); err == nil {
		return "", fmt.Errorf("cairn web will not use the token file %s: it must be a regular file of yours with mode 0600 "+
			"holding a token; remove it and a new one is made", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	var r [32]byte
	if _, err := rand.Read(r[:]); err != nil {
		return "", err
	}
	t := base64.RawURLEncoding.EncodeToString(r[:])
	return t, fsx.Root{Dir: "/"}.WriteAtomic(path, []byte(t+"\n"), 0o600)
}
