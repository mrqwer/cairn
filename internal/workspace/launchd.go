package workspace

import (
	"context"
	"encoding/xml"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/plan"
)

// macOS launch agents: the counterparts of cairn-tmux.service,
// cairn-up.service and cairn-web.service. launchd loads every plist in
// ~/Library/LaunchAgents at login, so writing the file is what enabling a
// systemd unit is; launchctl only loads one now (the web agent).
const (
	LaunchdTmux = "io.github.mrqwer.cairn.tmux"
	LaunchdUp   = "io.github.mrqwer.cairn.up"
	LaunchdWeb  = "io.github.mrqwer.cairn.web"
)

// LaunchAgentsDir is the user's launch agent directory.
func LaunchAgentsDir(home string) string { return filepath.Join(home, "Library", "LaunchAgents") }

// PlistName is the file name of the agent label.
func PlistName(label string) string { return label + ".plist" }

// plist values, rendered as XML elements.
func plString(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return "<string>" + b.String() + "</string>"
}

func plArray(items ...string) string {
	var b strings.Builder
	b.WriteString("<array>\n")
	for _, s := range items {
		b.WriteString("\t\t" + plString(s) + "\n")
	}
	b.WriteString("\t</array>")
	return b.String()
}

// plistDoc is an XML property list holding one dict of kv (key, rendered
// value) pairs, headed by a comment naming the cairn command that owns it.
func plistDoc(owner string, kv ...[2]string) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString("<!-- Managed by cairn. Do not edit; run " + owner + " -->\n")
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")
	for _, p := range kv {
		b.WriteString("\t<key>" + p[0] + "</key>\n\t" + p[1] + "\n")
	}
	b.WriteString("</dict>\n</plist>\n")
	return []byte(b.String())
}

// envPath is the EnvironmentVariables entry setting PATH (none when path
// is empty): launchd's own PATH lacks Homebrew, where tmux usually is.
func envPath(path string) [][2]string {
	if path == "" {
		return nil
	}
	return [][2]string{{"EnvironmentVariables", "<dict>\n\t\t<key>PATH</key>\n\t\t" + plString(path) + "\n\t</dict>"}}
}

// tmuxStart is the idempotent start of the base session (as the systemd
// unit's ExecStart) followed by exit-empty off. The words are constants
// and the validated socket name.
func tmuxStart(socket string) string {
	tmux := "/usr/bin/env tmux"
	if socket != "" {
		tmux += " -L " + socket
	}
	return tmux + " has-session -t =" + baseSession + " 2>/dev/null || " + tmux + " new-session -d -s " + baseSession +
		"; " + tmux + " set -g exit-empty off"
}

func agentFile(dir, label, policy, reason string, content []byte) plan.Action {
	return plan.Action{
		Kind: plan.WriteFile, Path: filepath.Join(dir, PlistName(label)), Content: content,
		Mode: 0o644, Class: inventory.DropIn, Policy: policy, Reason: reason,
	}
}

func validPath(path string) bool { return strings.IndexFunc(path, unicode.IsControl) < 0 }

// LaunchdActions write the tmux and restore launch agents into agentDir
// (nothing is loaded: launchd runs them at the next login). The up agent
// starts the server itself first, since launchd has no ordering between
// agents. Both abandon their process group so the tmux server outlives
// the job. path is the installer's PATH (see WebServiceActions). Invalid
// input yields nil.
func LaunchdActions(self, socket, agentDir, path string) []plan.Action {
	if CheckServiceInput(self, socket) != nil || !validPath(path) {
		return nil
	}
	up := tmuxStart(socket) + `; exec "$0" up`
	if socket != "" {
		up += " --socket " + socket
	}
	common := func(label string, args ...string) []byte {
		kv := [][2]string{
			{"Label", plString(label)},
			{"ProgramArguments", plArray(args...)},
		}
		kv = append(kv, envPath(path)...)
		kv = append(kv, [2]string{"RunAtLoad", "<true/>"}, [2]string{"AbandonProcessGroup", "<true/>"})
		return plistDoc("cairn system tmux service install", kv...)
	}
	return []plan.Action{
		agentFile(agentDir, LaunchdTmux, ServicePolicy, "run a tmux server as a launch agent",
			common(LaunchdTmux, "/bin/sh", "-c", tmuxStart(socket))),
		agentFile(agentDir, LaunchdUp, ServicePolicy, "restore workspaces on login",
			common(LaunchdUp, "/bin/sh", "-c", up, self)),
	}
}

// LaunchdWebActions write the web launch agent (loopback, port, socket),
// restarted by launchd when it fails. Invalid input yields nil.
func LaunchdWebActions(self, socket, agentDir string, port int, path string) []plan.Action {
	if CheckServiceInput(self, socket) != nil || port < 1 || port > 65535 || !validPath(path) {
		return nil
	}
	args := []string{self, "web", "--no-open", "--keep-token", "--port", strconv.Itoa(port)}
	if socket != "" {
		args = append(args, "--socket", socket)
	}
	kv := [][2]string{
		{"Label", plString(LaunchdWeb)},
		{"ProgramArguments", plArray(args...)},
	}
	kv = append(kv, envPath(path)...)
	kv = append(kv,
		[2]string{"RunAtLoad", "<true/>"},
		[2]string{"KeepAlive", "<dict>\n\t\t<key>SuccessfulExit</key>\n\t\t<false/>\n\t</dict>"},
		[2]string{"ThrottleInterval", "<integer>2</integer>"},
	)
	return []plan.Action{agentFile(agentDir, LaunchdWeb, WebPolicy, "serve cairn web as a launch agent",
		plistDoc("cairn web service install", kv...))}
}

// LaunchctlDomain is the GUI domain of user uid.
func LaunchctlDomain(uid int) string { return "gui/" + strconv.Itoa(uid) }

// LaunchctlBootstrap loads the agent plist now.
func LaunchctlBootstrap(uid int, plistPath string) []string {
	return []string{"launchctl", "bootstrap", LaunchctlDomain(uid), plistPath}
}

// LaunchctlKickstart restarts the loaded agent label (kills the running
// job and starts it again).
func LaunchctlKickstart(uid int, label string) []string {
	return []string{"launchctl", "kickstart", "-k", LaunchctlDomain(uid) + "/" + label}
}

// LaunchctlBootout unloads the agent label (and stops its job).
func LaunchctlBootout(uid int, label string) []string {
	return []string{"launchctl", "bootout", LaunchctlDomain(uid) + "/" + label}
}

var (
	launchdExit     = regexp.MustCompile(`(?m)^\s*last exit code = (-?\d+)`)
	launchdRunning  = regexp.MustCompile(`(?m)^\s*state = running\s*$`)
	launchdDisabled = regexp.MustCompile(`"([^"]+)" => (disabled|true)`)
)

// QueryAgents reports each launch agent label as a UnitStatus: Enabled is
// "enabled" when its plist exists and launchctl does not list it disabled,
// "disabled", or "not-found"; Active is "active" while the job runs or
// after it exited 0 (a one-shot like the tmux agent), "failed" after a
// non-zero exit, else "inactive" (not loaded).
func QueryAgents(ctx context.Context, r execx.Runner, root fsx.Root, agentDir string, uid int, labels ...string) []UnitStatus {
	dom := LaunchctlDomain(uid)
	disabled := map[string]bool{}
	if out, err := r.Run(ctx, "launchctl", "print-disabled", dom); err == nil {
		for _, m := range launchdDisabled.FindAllStringSubmatch(string(out), -1) {
			disabled[m[1]] = true
		}
	}
	var out []UnitStatus
	for _, l := range labels {
		st := UnitStatus{Unit: l, File: root.Exists(filepath.Join(agentDir, PlistName(l))), Enabled: "not-found", Active: "inactive"}
		switch {
		case st.File && disabled[l]:
			st.Enabled = "disabled"
		case st.File:
			st.Enabled = "enabled"
		}
		if o, err := r.Run(ctx, "launchctl", "print", dom+"/"+l); err == nil {
			s := string(o)
			switch m := launchdExit.FindStringSubmatch(s); {
			case launchdRunning.MatchString(s):
				st.Active = "active"
			case m != nil && m[1] == "0":
				st.Active = "active"
			case m != nil:
				st.Active = "failed"
			}
		}
		out = append(out, st)
	}
	return out
}

// RecordedPlistSocket is the tmux socket a generated tmux launch agent was
// written for ("" for the default server).
func RecordedPlistSocket(b []byte) string {
	if m := recordedSocketRe.FindSubmatch(b); m != nil {
		return string(m[1])
	}
	return ""
}

// PlistPath is the PATH an EnvironmentVariables entry of a generated
// plist sets ("" when none).
func PlistPath(b []byte) string {
	m := plistPathRe.FindSubmatch(b)
	if m == nil {
		return ""
	}
	var s struct {
		V string `xml:",chardata"`
	}
	if xml.Unmarshal(append(append([]byte("<s>"), m[1]...), "</s>"...), &s) != nil {
		return ""
	}
	return s.V
}

var plistPathRe = regexp.MustCompile(`<key>PATH</key>\s*<string>([^<]*)</string>`)
