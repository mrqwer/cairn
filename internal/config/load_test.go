package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/config"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

var testDirs = xdg.Dirs{Home: "/home/u", Config: "/home/u/.config/cairn"}

func write(t *testing.T, root fsx.Root, p, content string) {
	t.Helper()
	if err := root.WriteAtomic(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestDefaultsOnly(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	cfg, prov, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Agents.Notify.MinInterval.Duration != 30*time.Second {
		t.Errorf("min_interval = %v", cfg.Agents.Notify.MinInterval)
	}
	if cfg.UI.Web.Theme != "dark" {
		t.Errorf("theme = %q", cfg.UI.Web.Theme)
	}
	if got := prov["ui.web.theme"]; got.Layer != "defaults" {
		t.Errorf("origin = %+v", got)
	}
	if errs := cfg.Validate(); len(errs) != 0 {
		t.Errorf("defaults invalid: %v", errs)
	}
}

func TestLayerOrder(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/etc/cairn/cairn.toml", "[tasks]\nbranch_prefix = \"sys\"\npr_remote = \"sysremote\"\n")
	write(t, root, "/home/u/.config/cairn/cairn.toml", "[tasks]\nbranch_prefix = \"user\"\n")
	cfg, prov, err := config.Load(root, testDirs, env(map[string]string{"CAIRN_TASKS_BRANCH_PREFIX": "envp"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Tasks.BranchPrefix != "envp" || prov["tasks.branch_prefix"].Layer != "env" {
		t.Errorf("prefix = %q origin %+v", cfg.Tasks.BranchPrefix, prov["tasks.branch_prefix"])
	}
	if prov["tasks.branch_prefix"].File != "CAIRN_TASKS_BRANCH_PREFIX" {
		t.Errorf("env origin file = %q", prov["tasks.branch_prefix"].File)
	}
	if cfg.Tasks.PRRemote != "sysremote" || prov["tasks.pr_remote"].Layer != "system" {
		t.Errorf("pr_remote = %q origin %+v", cfg.Tasks.PRRemote, prov["tasks.pr_remote"])
	}
	if prov["tasks.pr_remote"].File != "/etc/cairn/cairn.toml" {
		t.Errorf("system file = %q", prov["tasks.pr_remote"].File)
	}
}

func TestUserLayerBeatsSystem(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/etc/cairn/cairn.toml", "[tasks]\nbranch_prefix = \"sys\"\n")
	write(t, root, "/home/u/.config/cairn/cairn.toml", "[tasks]\nbranch_prefix = \"user\"\n")
	cfg, prov, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Tasks.BranchPrefix != "user" || prov["tasks.branch_prefix"].Layer != "user" {
		t.Errorf("prefix = %q origin %+v", cfg.Tasks.BranchPrefix, prov["tasks.branch_prefix"])
	}
}

func TestProfileLayer(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/home/u/.config/cairn/cairn.toml", "profile = \"laptop\"\n")
	write(t, root, "/home/u/.config/cairn/profiles/laptop.toml",
		"[ui.web]\ntheme = \"auto\"\n")
	cfg, prov, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Profile != "laptop" || cfg.UI.Web.Theme != "auto" {
		t.Errorf("cfg = %+v", cfg)
	}
	if prov["ui.web.theme"].Layer != "profile" {
		t.Errorf("origin = %+v", prov["ui.web.theme"])
	}
}

func TestProfileFromEnv(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/home/u/.config/cairn/profiles/desk.toml", "[ui.web]\ntheme = \"auto\"\n")
	cfg, _, err := config.Load(root, testDirs, env(map[string]string{"CAIRN_PROFILE": "desk"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Profile != "desk" || cfg.UI.Web.Theme != "auto" {
		t.Errorf("cfg = %+v", cfg)
	}
}

func TestProfileNameCannotEscape(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	_, _, err := config.Load(root, testDirs, env(map[string]string{"CAIRN_PROFILE": "../x"}))
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestUnknownKeyIsError(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/home/u/.config/cairn/cairn.toml", "[ui.web]\nthemee = \"auto\"\n")
	_, _, err := config.Load(root, testDirs, env(nil))
	if err == nil {
		t.Fatal("expected error")
	}
	for _, want := range []string{filepath.FromSlash("/home/u/.config/cairn/cairn.toml"), "ui.web.themee"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

func TestMalformedTOMLNamesFile(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/etc/cairn/cairn.toml", "# a comment\n[ui.web\n")
	_, _, err := config.Load(root, testDirs, env(nil))
	if err == nil || !strings.Contains(err.Error(), "/etc/cairn/cairn.toml: line 2:") {
		t.Fatalf("err = %v", err)
	}
}

func TestWrongTypeNamesFile(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/home/u/.config/cairn/cairn.toml", "[agents.notify]\nenabled = \"yes\"\n")
	_, _, err := config.Load(root, testDirs, env(nil))
	if err == nil || !strings.Contains(err.Error(), "agents.notify.enabled") {
		t.Fatalf("err = %v", err)
	}
}

func TestBadDurationNamesKey(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/home/u/.config/cairn/cairn.toml", "[agents.notify]\nmin_interval = \"soon\"\n")
	_, _, err := config.Load(root, testDirs, env(nil))
	if err == nil || !strings.Contains(err.Error(), "agents.notify.min_interval") ||
		!strings.Contains(err.Error(), "cairn.toml") {
		t.Fatalf("err = %v", err)
	}
}

func TestEnvTypedValues(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	cfg, _, err := config.Load(root, testDirs, env(map[string]string{
		"CAIRN_AGENTS_NOTIFY_ENABLED":      "false",
		"CAIRN_AGENTS_NOTIFY_MIN_INTERVAL": "2h",
		"CAIRN_TASKS_WORKTREE_ROOT":        "/s",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Agents.Notify.Enabled || cfg.Agents.Notify.MinInterval.Duration != 2*time.Hour ||
		cfg.Tasks.WorktreeRoot != "/s" {
		t.Errorf("cfg = %+v %+v", cfg.Agents, cfg.Tasks)
	}
	_, _, err = config.Load(root, testDirs, env(map[string]string{"CAIRN_AGENTS_NOTIFY_ENABLED": "maybe"}))
	if err == nil || !strings.Contains(err.Error(), "CAIRN_AGENTS_NOTIFY_ENABLED") {
		t.Fatalf("err = %v", err)
	}
}

func TestDuration(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
		span string
	}{
		{"15min", 15 * time.Minute, "15min"},
		{"60min", time.Hour, "1h"},
		{"2h", 2 * time.Hour, "2h"},
		{"30s", 30 * time.Second, "30s"},
		{"1h 30min", 90 * time.Minute, "1h 30min"},
		{"15m", 15 * time.Minute, "15min"},
	}
	for _, c := range cases {
		d, err := config.ParseDuration(c.in)
		if err != nil || d.Duration != c.want {
			t.Errorf("%q: %v %v", c.in, d, err)
			continue
		}
		if got := d.SystemdSpan(); got != c.span {
			t.Errorf("%q span = %q, want %q", c.in, got, c.span)
		}
	}
	for _, bad := range []string{"", "soon", "15", "min", "-5min", "5parsecs"} {
		if _, err := config.ParseDuration(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestExplain(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	cfg, prov, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	got, err := config.Explain(cfg, prov, "agents.notify.min_interval")
	if err != nil || got != "30s  defaults  (embedded)" {
		t.Errorf("got %q err %v", got, err)
	}
	if _, err := config.Explain(cfg, prov, "ui.nope"); err == nil {
		t.Error("unknown key accepted")
	}
}

func TestTestdataFixture(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "config", "user.toml"))
	if err != nil {
		t.Fatal(err)
	}
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/home/u/.config/cairn/cairn.toml", string(b))
	cfg, _, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Agents.MaxRunning != 2 || cfg.Agents.Notify.MinInterval.Duration != time.Minute {
		t.Errorf("cfg = %+v", cfg.Agents)
	}
}

func TestTaskAndAgentKeys(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	cfg, prov, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Tasks.DefaultIsolation != "ask" || cfg.Tasks.BranchPrefix != "task" || cfg.Tasks.WorktreeRoot != "" || cfg.Agents.MaxRunning != 4 {
		t.Fatalf("defaults %+v %+v", cfg.Tasks, cfg.Agents)
	}
	if got, _ := config.Explain(cfg, prov, "agents.max_running"); got != "4  defaults  (embedded)" {
		t.Fatalf("explain %q", got)
	}
	cfg, _, err = config.Load(root, testDirs, env(map[string]string{
		"CAIRN_AGENTS_MAX_RUNNING": "2", "CAIRN_TASKS_DEFAULT_ISOLATION": "here"}))
	if err != nil || cfg.Agents.MaxRunning != 2 || cfg.Tasks.DefaultIsolation != "here" {
		t.Fatalf("env: %+v %v", cfg, err)
	}
	if _, _, err := config.Load(root, testDirs, env(map[string]string{"CAIRN_AGENTS_MAX_RUNNING": "many"})); err == nil ||
		!strings.Contains(err.Error(), "CAIRN_AGENTS_MAX_RUNNING") {
		t.Fatalf("bad int: %v", err)
	}
	cfg = loadUser(t, `[tasks]
default_isolation = "sometimes"
branch_prefix = "-x"
worktree_root = "rel/dir"
[agents]
max_running = -1
`)
	got := keys(cfg.Validate())
	for _, k := range []string{"tasks.default_isolation", "tasks.branch_prefix", "tasks.worktree_root", "agents.max_running"} {
		if !got[k] {
			t.Errorf("no error for %s: %v", k, got)
		}
	}
	cfg = loadUser(t, "[tasks]\nworktree_root = \"~/worktrees\"\nbranch_prefix = \"me/task\"\n")
	if errs := cfg.Validate(); len(errs) != 0 {
		t.Fatalf("valid values refused: %v", errs)
	}
}

func TestTaskFinishKeys(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	cfg, _, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Tasks.DiffViewer != "git diff" || cfg.Tasks.PRTool != "" || cfg.Tasks.PRRemote != "origin" {
		t.Fatalf("defaults %+v", cfg.Tasks)
	}
	cfg = loadUser(t, "[tasks]\ndiff_viewer = \" \"\npr_tool = \"curl\"\npr_remote = \"--upload-pack=x\"\n")
	got := keys(cfg.Validate())
	for _, k := range []string{"tasks.diff_viewer", "tasks.pr_tool", "tasks.pr_remote"} {
		if !got[k] {
			t.Errorf("no error for %s: %v", k, got)
		}
	}
	cfg = loadUser(t, "[tasks]\ndiff_viewer = \"delta --side-by-side\"\npr_tool = \"glab\"\npr_remote = \"upstream\"\n")
	if errs := cfg.Validate(); len(errs) != 0 {
		t.Fatalf("valid values refused: %v", errs)
	}
}

// The acknowledgement of risky agent flags exists per project only; the
// global config must refuse it (spec §9.7).
func TestGlobalRiskAcknowledgementRefused(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, filepath.Join(testDirs.Config, "cairn.toml"), "[agents]\ni_understand_the_risk = true\n")
	if _, _, err := config.Load(root, testDirs, env(nil)); err == nil || !strings.Contains(err.Error(), "i_understand_the_risk") {
		t.Fatalf("a global i_understand_the_risk must be an error, got %v", err)
	}
}

func TestConfigUIWebPortKey(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	cfg, prov, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.UI.Web.Port != 0 {
		t.Fatalf("default port %d", cfg.UI.Web.Port)
	}
	if got, err := config.Explain(cfg, prov, "ui.web.port"); err != nil || got != "0  defaults  (embedded)" {
		t.Fatalf("explain %q %v", got, err)
	}
	cfg, _, err = config.Load(root, testDirs, env(map[string]string{"CAIRN_UI_WEB_PORT": "8765"}))
	if err != nil || cfg.UI.Web.Port != 8765 || len(cfg.Validate()) != 0 {
		t.Fatalf("env: %+v %v %v", cfg.UI, err, cfg.Validate())
	}
	for _, bad := range []string{"70000", "-1", "65536"} {
		cfg = loadUser(t, "[ui.web]\nport = "+bad+"\n")
		if !keys(cfg.Validate())["ui.web.port"] {
			t.Errorf("port %s accepted: %v", bad, cfg.Validate())
		}
	}
	cfg = loadUser(t, "[ui.web]\nport = 65535\n")
	if errs := cfg.Validate(); len(errs) != 0 {
		t.Fatalf("65535 refused: %v", errs)
	}
}

func TestConfigUIWebThemeKey(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	cfg, prov, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := config.Explain(cfg, prov, "ui.web.theme"); err != nil || got != "dark  defaults  (embedded)" {
		t.Fatalf("explain %q %v", got, err)
	}
	if cfg = loadUser(t, "[ui.web]\ntheme = \"auto\"\n"); len(cfg.Validate()) != 0 || cfg.UI.Web.Theme != "auto" {
		t.Fatalf("auto: %v", cfg.Validate())
	}
	if cfg = loadUser(t, "[ui.web]\ntheme = \"light\"\n"); !keys(cfg.Validate())["ui.web.theme"] {
		t.Fatalf("light accepted: %v", cfg.Validate())
	}
}

func TestConfigAgentsRouteKeys(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	cfg, prov, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := config.Explain(cfg, prov, "agents.route"); got != "suggest  defaults  (embedded)" {
		t.Fatalf("route %q", got)
	}
	if got, _ := config.Explain(cfg, prov, "agents.auto_switch"); got != "false  defaults  (embedded)" {
		t.Fatalf("auto_switch %q", got)
	}
	if cfg = loadUser(t, "[agents]\nroute = \"off\"\nauto_switch = true\n"); len(cfg.Validate()) != 0 || cfg.Agents.Route != "off" || !cfg.Agents.AutoSwitch {
		t.Fatalf("off: %v", cfg.Validate())
	}
	if cfg = loadUser(t, "[agents]\nroute = \"always\"\n"); !keys(cfg.Validate())["agents.route"] {
		t.Fatalf("always accepted: %v", cfg.Validate())
	}
}

func TestNotifyConfigDefaultsAndValidation(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	cfg, prov, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	n := cfg.Agents.Notify
	if !n.Enabled || n.MinInterval.Duration != 30*time.Second || n.MaxPerMinute != 6 {
		t.Fatalf("defaults %+v", n)
	}
	if got, _ := config.Explain(cfg, prov, "agents.notify.min_interval"); got != "30s  defaults  (embedded)" {
		t.Fatalf("explain %q", got)
	}
	cfg = loadUser(t, "[agents.notify]\nenabled = false\nmin_interval = \"2min\"\nmax_per_minute = -1\n")
	if cfg.Agents.Notify.Enabled || cfg.Agents.Notify.MinInterval.Duration != 2*time.Minute {
		t.Fatalf("user %+v", cfg.Agents.Notify)
	}
	if !keys(cfg.Validate())["agents.notify.max_per_minute"] {
		t.Fatalf("negative max_per_minute accepted: %v", cfg.Validate())
	}
	// Review 3: 0 is not "no cap"; the cap is at least 1.
	cfg = loadUser(t, "[agents.notify]\nmax_per_minute = 0\n")
	if !keys(cfg.Validate())["agents.notify.max_per_minute"] {
		t.Fatalf("max_per_minute = 0 accepted: %v", cfg.Validate())
	}
	cfg.Agents.Notify.MaxPerMinute, cfg.Agents.Notify.MinInterval.Duration = 1, -time.Second
	if !keys(cfg.Validate())["agents.notify.min_interval"] {
		t.Fatalf("negative min_interval accepted: %v", cfg.Validate())
	}
}

func TestAgentAccountKeys(t *testing.T) {
	cfg := loadUser(t, "[agents.account]\nclaude = \"work\"\ncodex = \"main\"\n")
	if cfg.Agents.Account["claude"] != "work" || cfg.Agents.Account["codex"] != "main" {
		t.Fatalf("account %v", cfg.Agents.Account)
	}
	if errs := cfg.Validate(); len(errs) != 0 {
		t.Fatalf("valid accounts refused: %v", errs)
	}
	cfg = loadUser(t, "[agents.account]\nclaude = \"Work_1\"\n")
	if got := keys(cfg.Validate()); !got["agents.account.claude"] {
		t.Fatalf("bad account name accepted: %v", got)
	}
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, filepath.Join(testDirs.Config, "cairn.toml"), "[agents.account]\nclaude = 3\n")
	if _, _, err := config.Load(root, testDirs, env(nil)); err == nil {
		t.Fatal("a non-string account must be an error")
	}
	write(t, root, filepath.Join(testDirs.Config, "cairn.toml"), "[agents.account.claude]\nx = \"y\"\n")
	if _, _, err := config.Load(root, testDirs, env(nil)); err == nil {
		t.Fatal("a nested account table must be an error")
	}
}

// A config written before v4 still loads: the sections and keys of the
// removed modules are ignored and listed in Removed, in every layer.
func TestRemovedKeysIgnored(t *testing.T) {
	cfg := loadUser(t, `[modules]
host = true
notes = false

[host.sleep]
lid = "suspend"

[[host.disk.cache]]
name = "go"
path = "~/.cache/go-build"

[knowledge]
root = "~/kb"
stale_lines = 3

[confighub]
tools = ["claude"]

[tasks]
gate_banned = ["holistic"]
branch_prefix = "me"
`)
	if errs := cfg.Validate(); len(errs) != 0 {
		t.Fatalf("a config with removed keys must validate: %v", errs)
	}
	if cfg.Tasks.BranchPrefix != "me" {
		t.Fatalf("kept key lost: %+v", cfg.Tasks)
	}
	want := "confighub.tools host.disk.cache host.sleep.lid knowledge.root knowledge.stale_lines modules.host modules.notes tasks.gate_banned"
	if got := strings.Join(cfg.Removed, " "); got != want {
		t.Fatalf("Removed = %q, want %q", got, want)
	}
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/etc/cairn/cairn.toml", "[host.wip]\nenable = false\n")
	write(t, root, "/home/u/.config/cairn/cairn.toml", "profile = \"p\"\n")
	write(t, root, "/home/u/.config/cairn/profiles/p.toml", "[knowledge]\nignore = [\"x\"]\n")
	cfg, _, err := config.Load(root, testDirs, env(map[string]string{"CAIRN_HOST_SLEEP_LID": "ignore"}))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cfg.Removed, " "); got != "host.wip.enable knowledge.ignore" {
		t.Fatalf("Removed = %q", got)
	}
	for _, k := range config.Keys() {
		for _, s := range config.RemovedSections {
			if strings.HasPrefix(k, s+".") {
				t.Errorf("known key %s is in removed section %s", k, s)
			}
		}
	}
	// A key that was never cairn's stays an error.
	write(t, root, "/home/u/.config/cairn/cairn.toml", "[hostx]\na = 1\n")
	if _, _, err := config.Load(root, testDirs, env(nil)); err == nil {
		t.Fatal("[hostx] must be an error")
	}
}
