package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/execx"
	"github.com/mrqwer/cairn/v4/internal/workspace"
)

// fakeTailscale puts a tailscale script first on PATH: it logs its argv
// and answers status --json with state.
func fakeTailscale(t *testing.T, state string, serveFail string) string {
	t.Helper()
	d := t.TempDir()
	log := filepath.Join(d, "argv.log")
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\n" +
		"if [ \"$1\" = status ]; then echo '{\"BackendState\":\"" + state + "\",\"Self\":{\"DNSName\":\"Box.tail1.ts.net.\"}}'; exit 0; fi\n"
	if serveFail != "" {
		script += "echo '" + serveFail + "' >&2; exit 1\n"
	}
	if err := os.WriteFile(filepath.Join(d, "tailscale"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", d+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func phoneCfg(t *testing.T, dir, body string) string {
	t.Helper()
	cfg := filepath.Join(dir, "config", "cairn", "cairn.toml")
	_ = os.MkdirAll(filepath.Dir(cfg), 0o755)
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func noLogind(t *testing.T) {
	t.Helper()
	old := logindPaths
	logindPaths = []string{filepath.Join(t.TempDir(), "none*.conf")}
	t.Cleanup(func() { logindPaths = old })
}

func TestWebPhoneSetsUp(t *testing.T) {
	dir, _ := wsTestEnv(t)
	noLogind(t)
	cfg := phoneCfg(t, dir, "[ui.web]\nport = 7777\n")
	log := fakeTailscale(t, "Running", "")
	out, _, err := runSplit(t, "web", "phone", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "serve --bg 7777") {
		t.Errorf("log %q", b)
	}
	c, _ := os.ReadFile(cfg)
	if !strings.Contains(string(c), `origin = 'https://box.tail1.ts.net'`) {
		t.Errorf("config %q", c)
	}
	if !strings.Contains(out, "https://box.tail1.ts.net") || !regexp.MustCompile(`pairing code: \d{3} \d{3}`).MatchString(out) {
		t.Errorf("out %q", out)
	}
	tok := filepath.Join(webDirs(t).State, "web", "token")
	if fi, err := os.Stat(tok); err != nil || fi.Mode().Perm() != 0o600 || !strings.Contains(out, "--keep-token") {
		t.Errorf("token %v %v; out %q", fi, err, out)
	}
	if !strings.Contains(out, "cairn agent watch") {
		t.Errorf("no watch note: %q", out)
	}
}

func TestWebPhoneNoPortRefuses(t *testing.T) {
	dir, _ := wsTestEnv(t)
	phoneCfg(t, dir, "[ui.web]\nport = 0\n")
	log := fakeTailscale(t, "Running", "")
	_, _, err := runSplit(t, "web", "phone", "--yes")
	if err == nil || !strings.Contains(err.Error(), "cairn settings ui.web.port 7777") {
		t.Fatalf("%v", err)
	}
	if _, e := os.Stat(log); e == nil {
		t.Error("tailscale ran")
	}
}

func TestWebPhoneLoggedOut(t *testing.T) {
	dir, _ := wsTestEnv(t)
	phoneCfg(t, dir, "[ui.web]\nport = 7777\n")
	fakeTailscale(t, "NeedsLogin", "")
	_, _, err := runSplit(t, "web", "phone", "--yes")
	if err == nil || !strings.Contains(err.Error(), "tailscale up") {
		t.Fatalf("%v", err)
	}
}

func TestWebPhoneNoTailscale(t *testing.T) {
	dir, _ := wsTestEnv(t)
	phoneCfg(t, dir, "[ui.web]\nport = 7777\n")
	t.Setenv("PATH", t.TempDir())
	_, _, err := runSplit(t, "web", "phone", "--yes")
	if err == nil || !strings.Contains(err.Error(), "https://tailscale.com/download") {
		t.Fatalf("%v", err)
	}
	old := goos
	t.Cleanup(func() { goos = old })
	goos = "darwin"
	_, _, err = runSplit(t, "web", "phone", "--yes")
	if err == nil || !strings.Contains(err.Error(), "Install CLI") {
		t.Fatalf("darwin: %v", err)
	}
}

func TestWebPhoneServeHints(t *testing.T) {
	dir, _ := wsTestEnv(t)
	phoneCfg(t, dir, "[ui.web]\nport = 7777\n")
	fakeTailscale(t, "Running", "Access denied: serve config denied")
	_, _, err := runSplit(t, "web", "phone", "--yes")
	if err == nil || !strings.Contains(err.Error(), "tailscale set --operator=$USER") {
		t.Fatalf("%v", err)
	}
	fakeTailscale(t, "Running", "HTTPS certificates are not enabled")
	_, _, err = runSplit(t, "web", "phone", "--yes")
	if err == nil || !strings.Contains(err.Error(), "https://login.tailscale.com/admin/dns") {
		t.Fatalf("%v", err)
	}
}

func TestWebPhoneAsksWithoutYes(t *testing.T) {
	dir, _ := wsTestEnv(t)
	noLogind(t)
	phoneCfg(t, dir, "[ui.web]\nport = 7777\n")
	log := fakeTailscale(t, "Running", "")
	out, _, err := runSplit(t, "web", "phone") // stdin empty: no
	if err != nil || !strings.Contains(out, "tailscale serve --bg 7777") || !strings.Contains(out, "ui.web.origin") {
		t.Fatalf("%v %q", err, out)
	}
	b, _ := os.ReadFile(log)
	if strings.Contains(string(b), "serve") {
		t.Errorf("served without consent: %q", b)
	}
}

func TestWebPhoneOff(t *testing.T) {
	dir, _ := wsTestEnv(t)
	cfg := phoneCfg(t, dir, "[ui.web]\nport = 7777\norigin = \"https://box.tail1.ts.net\"\n")
	log := fakeTailscale(t, "Running", "")
	if _, _, err := runSplit(t, "web", "phone", "--off", "--yes"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "serve --https=443 off") {
		t.Errorf("log %q", b)
	}
	c, _ := os.ReadFile(cfg)
	if strings.Contains(string(c), "origin") {
		t.Errorf("config %q", c)
	}
}

func TestWebPhoneLidWarning(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the lid check reads logind, Linux only")
	}
	dir, _ := wsTestEnv(t)
	phoneCfg(t, dir, "[ui.web]\nport = 7777\n")
	fakeTailscale(t, "Running", "")
	cases := []struct {
		conf string
		warn bool
	}{
		{"[Login]\nHandleLidSwitchExternalPower=suspend\n", true},
		{"[Login]\n#HandleLidSwitch=ignore\nHandleLidSwitch=suspend\n", true},
		{"[Login]\nHandleLidSwitchExternalPower=ignore\n", false},
		{"[Login]\nHandleLidSwitch=ignore\n", false},
	}
	for _, c := range cases {
		d := t.TempDir()
		_ = os.WriteFile(filepath.Join(d, "logind.conf"), []byte(c.conf), 0o644)
		old := logindPaths
		logindPaths = []string{filepath.Join(d, "logind.conf")}
		out, _, err := runSplit(t, "web", "phone", "--yes")
		logindPaths = old
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(out, "HandleLidSwitchExternalPower=ignore"); got != c.warn {
			t.Errorf("%q: warned=%v\n%s", c.conf, got, out)
		}
	}
}

// TestWebPhoneInstalledService: with ui.web.port unset but the web
// service installed, serve points at the service's port (7878) and,
// after ui.web.origin is written, the service is restarted so it reads
// it (systemctl on Linux, launchctl kickstart on macOS) — shown first in
// the "will run" list and asked for without --yes.
func TestWebPhoneInstalledService(t *testing.T) {
	for _, osName := range []string{"linux", "darwin"} {
		t.Run(osName, func(t *testing.T) {
			var dir string
			var r *execx.FakeRunner
			if osName == "darwin" {
				dir, r = launchdEnv(t)
			} else {
				dir, r = svcEnv(t)
				old := serviceOS
				t.Cleanup(func() { serviceOS = old })
				serviceOS = "linux"
			}
			noLogind(t)
			restart := "systemctl --user restart cairn-web.service"
			file := filepath.Join(dir, "config/systemd/user", workspace.WebUnit)
			if osName == "darwin" {
				restart = "launchctl kickstart -k gui/" + strconv.Itoa(os.Getuid()) + "/" + workspace.LaunchdWeb
				file = filepath.Join(dir, "Library/LaunchAgents", workspace.PlistName(workspace.LaunchdWeb))
			}
			r.Responses[restart] = execx.Response{}
			writeFile(t, file, "installed\n")
			phoneCfg(t, dir, "[ui]\n")
			log := fakeTailscale(t, "Running", "")

			out, _, err := runSplit(t, "web", "phone") // no --yes, empty stdin: no
			if err != nil || !strings.Contains(out, "will run: "+restart) || !strings.Contains(out, "tailscale serve --bg 7878") {
				t.Fatalf("%v %q", err, out)
			}
			if called(r, restart) {
				t.Fatal("restarted without consent")
			}
			out, _, err = runSplit(t, "web", "phone", "--yes")
			if err != nil {
				t.Fatalf("%v %q", err, out)
			}
			if b, _ := os.ReadFile(log); !strings.Contains(string(b), "serve --bg 7878") {
				t.Errorf("serve: %q", b)
			}
			if !called(r, restart) || !strings.Contains(out, "restarted the web service") {
				t.Errorf("not restarted: %v %q", r.Calls, out)
			}
		})
	}
}

// TestWebPhoneNoServiceSaysRestart: without an installed service, the
// output says a running cairn web must be restarted; nothing is run.
func TestWebPhoneNoServiceSaysRestart(t *testing.T) {
	dir, r := svcEnv(t)
	old := serviceOS
	t.Cleanup(func() { serviceOS = old })
	serviceOS = "linux"
	noLogind(t)
	phoneCfg(t, dir, "[ui.web]\nport = 7777\n")
	fakeTailscale(t, "Running", "")
	out, _, err := runSplit(t, "web", "phone", "--yes")
	if err != nil || !strings.Contains(out, "restart a running `cairn web`") {
		t.Fatalf("%v %q", err, out)
	}
	for _, c := range r.Calls {
		if c[0] == "systemctl" || c[0] == "launchctl" {
			t.Errorf("ran %v", c)
		}
	}
}
