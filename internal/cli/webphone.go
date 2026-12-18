package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/host"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// logindPaths are the systemd-logind files and globs read for the lid
// check, in the order systemd applies them (tests replace it).
var logindPaths = []string{"/etc/systemd/logind.conf", "/etc/systemd/logind.conf.d/*.conf"}

// newWebPhoneCmd is cairn web phone: tailscale serve, ui.web.origin and a
// pairing code in one command.
func newWebPhoneCmd() *cobra.Command {
	var yes, off bool
	cmd := &cobra.Command{
		Use:   "phone [--yes] [--off]",
		Short: "Put cairn web on your tailnet (tailscale serve), set ui.web.origin and print a pairing code; --off undoes it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if off {
				return webPhoneOff(cmd, yes)
			}
			return webPhoneOn(cmd, yes)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask")
	cmd.Flags().BoolVar(&off, "off", false, "stop serving and remove ui.web.origin")
	return cmd
}

func tailscaleBin() (string, error) {
	p, err := exec.LookPath("tailscale")
	if err != nil {
		if goos == "darwin" {
			return "", errors.New("the tailscale command is not installed: in Tailscale.app open Settings → Install CLI (or `brew install tailscale`); app: https://tailscale.com/download")
		}
		return "", errors.New("tailscale is not installed: https://tailscale.com/download")
	}
	return p, nil
}

func webPhoneOff(cmd *cobra.Command, yes bool) error {
	ts, err := tailscaleBin()
	if err != nil {
		return err
	}
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return err
	}
	restart := webServiceRestart(dirs)
	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintln(out, "will run: tailscale serve --https=443 off")
	_, _ = fmt.Fprintln(out, "will unset: ui.web.origin")
	if restart != nil {
		_, _ = fmt.Fprintf(out, "will run: %s\n", strings.Join(restart, " "))
	}
	if !yes {
		ok, err := ask(ctxOf(cmd), cmd.InOrStdin(), out, "Continue?")
		if err != nil || !ok {
			return err
		}
	}
	if b, err := exec.CommandContext(ctxOf(cmd), ts, "serve", "--https=443", "off").CombinedOutput(); err != nil {
		return fmt.Errorf("tailscale serve off: %v: %s", err, strings.TrimSpace(string(b)))
	}
	if err := writeSetting(cmd, "ui.web.origin", "", true, nil, false); err != nil {
		return err
	}
	restartWebService(cmd, restart)
	return nil
}

// webServiceRestart is the command that restarts the installed web
// service (systemd unit or launch agent); nil when it is not installed.
func webServiceRestart(dirs xdg.Dirs) []string {
	if launchd() {
		if !wsRoot.Exists(filepath.Join(workspace.LaunchAgentsDir(dirs.Home), workspace.PlistName(workspace.LaunchdWeb))) {
			return nil
		}
		return workspace.LaunchctlKickstart(os.Getuid(), workspace.LaunchdWeb)
	}
	if !wsRoot.Exists(filepath.Join(host.UserUnitDir(dirs), workspace.WebUnit)) {
		return nil
	}
	return []string{"systemctl", "--user", "restart", workspace.WebUnit}
}

// restartWebService runs argv (from webServiceRestart) so the service
// picks up the new ui.web.origin; with no service it says that a running
// cairn web must be restarted by hand. A failure is reported, not fatal:
// the setting is written.
func restartWebService(cmd *cobra.Command, argv []string) {
	if argv == nil {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "no web service is installed: restart a running `cairn web` so it reads ui.web.origin (or install it: cairn web service install)")
		return
	}
	if _, err := hostRunner.Run(ctxOf(cmd), argv[0], argv[1:]...); err != nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "cannot restart the web service (%v); run: %s\n", err, strings.Join(argv, " "))
		return
	}
	_, _ = fmt.Fprintln(cmd.OutOrStdout(), "restarted the web service")
}

func webPhoneOn(cmd *cobra.Command, yes bool) error {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return err
	}
	port, _, _, err := configWeb(dirs)
	if err != nil {
		return err
	}
	restart := webServiceRestart(dirs)
	if port == 0 && restart != nil {
		// The installed service listens on its own port (7878 unless set).
		if port, err = webServicePort(dirs); err != nil {
			return err
		}
	}
	if port == 0 {
		return errors.New("cairn web needs a fixed port first: run `cairn web service install` (port 7878) or `cairn settings ui.web.port 7777`")
	}
	ts, err := tailscaleBin()
	if err != nil {
		return err
	}
	if _, err := keptToken(dirs); err != nil {
		return err
	}
	var st struct {
		BackendState string
		Self         struct{ DNSName string }
	}
	b, err := exec.CommandContext(ctxOf(cmd), ts, "status", "--json").Output()
	if err == nil {
		err = json.Unmarshal(b, &st)
	}
	if err != nil || st.BackendState != "Running" {
		return errors.New("tailscale is not running or not logged in: run `tailscale up`")
	}
	host := strings.ToLower(strings.TrimSuffix(st.Self.DNSName, "."))
	if host == "" {
		return errors.New("tailscale reports no DNS name for this machine: enable MagicDNS, then run `tailscale up`")
	}
	origin := "https://" + host
	out := cmd.OutOrStdout()
	_, _ = fmt.Fprintf(out, "will run: tailscale serve --bg %d\nwill set: ui.web.origin = %q\n", port, origin)
	if restart != nil {
		_, _ = fmt.Fprintf(out, "will run: %s (the web service reads ui.web.origin when it starts)\n", strings.Join(restart, " "))
	}
	if !yes {
		ok, err := ask(ctxOf(cmd), cmd.InOrStdin(), out, "Continue?")
		if err != nil || !ok {
			return err
		}
	}
	if b, err := exec.CommandContext(ctxOf(cmd), ts, "serve", "--bg", fmt.Sprint(port)).CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(b))
		low := strings.ToLower(msg)
		hint := ""
		switch {
		case strings.Contains(low, "access denied") || strings.Contains(low, "operator"):
			hint = "\nrun: sudo tailscale set --operator=$USER"
		case strings.Contains(low, "https") || strings.Contains(low, "cert"):
			hint = "\nenable HTTPS in the tailnet: https://login.tailscale.com/admin/dns"
		}
		return fmt.Errorf("tailscale serve: %v: %s%s", err, msg, hint)
	}
	if err := writeSetting(cmd, "ui.web.origin", origin, false, nil, false); err != nil {
		return err
	}
	restartWebService(cmd, restart)
	_, _ = fmt.Fprintln(out, "the web server must run with --keep-token (cairn web service does) so the phone stays signed in across restarts")
	if watchRunning(dirs.State) {
		_, _ = fmt.Fprintln(out, "cairn agent watch: running (phone notifications work)")
	} else {
		hint := "cairn agent watch install"
		if goos == "darwin" {
			hint = "run cairn agent watch in a tmux window (no launchd unit for it yet)"
		}
		_, _ = fmt.Fprintln(out, "cairn agent watch: not running; start it for phone notifications: "+hint)
	}
	if w := lidWarning(); w != "" {
		_, _ = fmt.Fprintln(out, w)
	}
	return printPair(out, dirs, origin)
}

// watchRunning reports whether cairn agent watch holds its lock; it
// never creates the file or starts anything.
func watchRunning(state string) bool {
	f, err := os.OpenFile(filepath.Join(state, "agents", "watch.lock"), os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return errors.Is(err, unix.EWOULDBLOCK)
	}
	_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
	return false
}

// lidWarning is a note when closing the lid on external power would
// suspend this Linux machine; "" when fine or not Linux. Never edits files.
func lidWarning() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	lid, ext := "suspend", ""
	for _, g := range logindPaths {
		files, _ := filepath.Glob(g)
		sort.Strings(files)
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			for _, line := range strings.Split(string(b), "\n") {
				k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
				switch {
				case !ok:
				case strings.TrimSpace(k) == "HandleLidSwitch":
					lid = strings.TrimSpace(v)
				case strings.TrimSpace(k) == "HandleLidSwitchExternalPower":
					ext = strings.TrimSpace(v)
				}
			}
		}
	}
	if ext == "" {
		ext = lid
	}
	if ext == "ignore" {
		return ""
	}
	return "warning: closing the lid on power will suspend this machine (HandleLidSwitchExternalPower=" + ext + ").\n" +
		"  to keep it running, set HandleLidSwitchExternalPower=ignore in /etc/systemd/logind.conf and restart systemd-logind (cairn does not edit it)."
}
