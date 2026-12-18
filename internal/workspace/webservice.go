package workspace

import (
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/inventory"
	"github.com/mrqwer/cairn/v4/internal/plan"
)

// The always-on web UI: cairn web as a user service on a fixed loopback
// port, restarted when it fails, its token kept across restarts.
const (
	WebPolicy = "web"
	WebUnit   = "cairn-web.service"
	// DefaultWebPort is the service's port when ui.web.port is 0.
	DefaultWebPort = 7878
)

// WebServiceActions install cairn-web.service in userUnitDir (loopback
// only, port, tmux socket socket), reload systemd, enable it and restart
// it (the restart runs only when the unit changed, so a new binary or
// port takes effect). graphical as in ServiceActions. Invalid input (see
// CheckServiceInput, a port outside 1–65535) yields nil. No UMask,
// NoNewPrivileges or PrivateTmp: a tmux server the service starts, and
// every pane in it, would inherit them (no sudo, private files, a hidden
// socket); the token and runtime files are written 0600 explicitly.
// path, when not empty, is the installer's PATH, set on the service so the
// tools it runs (an account's usage refresh, an agent the page launches)
// are the ones the installer's shell finds; a path with a newline or a
// control character yields nil.
func WebServiceActions(self, socket, userUnitDir string, port int, graphical bool, path string) []plan.Action {
	if CheckServiceInput(self, socket) != nil || port < 1 || port > 65535 || strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return nil
	}
	env := ""
	if path != "" {
		env = "Environment=" + SystemdQuote("PATH="+path) + "\n"
	}
	exec := self + " web --no-open --keep-token --port " + strconv.Itoa(port)
	if socket != "" {
		exec += " --socket " + socket
	}
	target, after := "default.target", ""
	if graphical {
		target, after = "graphical-session.target", "After=graphical-session.target\n"
	}
	unit := fsx.Header(WebPolicy) + `[Unit]
Description=cairn web: the workspace in the browser (127.0.0.1:` + strconv.Itoa(port) + `)
` + after + `
[Service]
` + env + `ExecStart=` + exec + `
Restart=on-failure
RestartSec=2

[Install]
WantedBy=` + target + `
`
	return []plan.Action{
		{Kind: plan.WriteFile, Path: filepath.Join(userUnitDir, WebUnit), Content: []byte(unit), Mode: 0o644,
			Class: inventory.DropIn, Policy: WebPolicy, Reason: "serve cairn web as a user service"},
		{Kind: plan.RunCommand, Cmd: []string{"systemctl", "--user", "daemon-reload"}, Policy: WebPolicy},
		{Kind: plan.EnableUnit, Unit: WebUnit, UserUnit: true, Class: inventory.UnitEnable, Policy: WebPolicy},
		{Kind: plan.RunCommand, Cmd: []string{"systemctl", "--user", "reenable", WebUnit}, Policy: WebPolicy},
		{Kind: plan.RunCommand, Cmd: []string{"systemctl", "--user", "restart", WebUnit}, Policy: WebPolicy},
	}
}

// SystemdQuote is s as one double-quoted systemd value: backslash and
// double quote escaped, % doubled (a specifier otherwise).
func SystemdQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(s) + `"`
}

// UnitPath is the PATH an Environment= line of unit sets ("" when none),
// as SystemdQuote wrote it.
func UnitPath(unit string) string {
	for _, l := range strings.Split(unit, "\n") {
		v, ok := strings.CutPrefix(strings.TrimSpace(l), "Environment=")
		if !ok || len(v) < 2 || v[0] != '"' || v[len(v)-1] != '"' {
			continue
		}
		v = strings.NewReplacer(`\\`, `\`, `\"`, `"`, "%%", "%").Replace(v[1 : len(v)-1])
		if p, ok := strings.CutPrefix(v, "PATH="); ok {
			return p
		}
	}
	return ""
}
