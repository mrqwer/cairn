package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/xdg"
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
	if cfg.Host.Sleep.HibernateAfter.Duration != 15*time.Minute {
		t.Errorf("hibernate_after = %v", cfg.Host.Sleep.HibernateAfter)
	}
	if cfg.Host.Sleep.Lid != "suspend-then-hibernate" {
		t.Errorf("lid = %q", cfg.Host.Sleep.Lid)
	}
	if !cfg.Host.GPU.Nvidia.Manage || cfg.Host.GPU.Nvidia.TemporaryFilePath != "/var/tmp" {
		t.Errorf("nvidia = %+v", cfg.Host.GPU.Nvidia)
	}
	if got := prov["host.sleep.lid"]; got.Layer != "defaults" {
		t.Errorf("origin = %+v", got)
	}
	if errs := cfg.Validate(); len(errs) != 0 {
		t.Errorf("defaults invalid: %v", errs)
	}
}

func TestLayerOrder(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/etc/cairn/cairn.toml", "[host.sleep]\nlid = \"suspend\"\nlid_ac = \"suspend\"\n")
	write(t, root, "/home/u/.config/cairn/cairn.toml", "[host.sleep]\nlid = \"hibernate\"\n")
	cfg, prov, err := config.Load(root, testDirs, env(map[string]string{"CAIRN_HOST_SLEEP_LID": "ignore"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host.Sleep.Lid != "ignore" || prov["host.sleep.lid"].Layer != "env" {
		t.Errorf("lid = %q origin %+v", cfg.Host.Sleep.Lid, prov["host.sleep.lid"])
	}
	if prov["host.sleep.lid"].File != "CAIRN_HOST_SLEEP_LID" {
		t.Errorf("env origin file = %q", prov["host.sleep.lid"].File)
	}
	if cfg.Host.Sleep.LidAC != "suspend" || prov["host.sleep.lid_ac"].Layer != "system" {
		t.Errorf("lid_ac = %q origin %+v", cfg.Host.Sleep.LidAC, prov["host.sleep.lid_ac"])
	}
	if prov["host.sleep.lid_ac"].File != "/etc/cairn/cairn.toml" {
		t.Errorf("system file = %q", prov["host.sleep.lid_ac"].File)
	}
}

func TestUserLayerBeatsSystem(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/etc/cairn/cairn.toml", "[host.sleep]\nlid = \"suspend\"\n")
	write(t, root, "/home/u/.config/cairn/cairn.toml", "[host.sleep]\nlid = \"hibernate\"\n")
	cfg, prov, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host.Sleep.Lid != "hibernate" || prov["host.sleep.lid"].Layer != "user" {
		t.Errorf("lid = %q origin %+v", cfg.Host.Sleep.Lid, prov["host.sleep.lid"])
	}
}

func TestProfileLayer(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/home/u/.config/cairn/cairn.toml", "profile = \"laptop\"\n")
	write(t, root, "/home/u/.config/cairn/profiles/laptop.toml",
		"[host.sleep.hibernation_swap]\npath = \"/swap/file\"\n")
	cfg, prov, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Profile != "laptop" || cfg.Host.Sleep.HibernationSwap.Path != "/swap/file" {
		t.Errorf("cfg = %+v", cfg)
	}
	if prov["host.sleep.hibernation_swap.path"].Layer != "profile" {
		t.Errorf("origin = %+v", prov["host.sleep.hibernation_swap.path"])
	}
}

func TestProfileFromEnv(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/home/u/.config/cairn/profiles/desk.toml", "[host.sleep]\nlid = \"ignore\"\n")
	cfg, _, err := config.Load(root, testDirs, env(map[string]string{"CAIRN_PROFILE": "desk"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Profile != "desk" || cfg.Host.Sleep.Lid != "ignore" {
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
	write(t, root, "/home/u/.config/cairn/cairn.toml", "[host.sleep]\nlidd = \"suspend\"\n")
	_, _, err := config.Load(root, testDirs, env(nil))
	if err == nil {
		t.Fatal("expected error")
	}
	for _, want := range []string{"/home/u/.config/cairn/cairn.toml", "host.sleep.lidd"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

func TestMalformedTOMLNamesFile(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/etc/cairn/cairn.toml", "# a comment\n[host.sleep\n")
	_, _, err := config.Load(root, testDirs, env(nil))
	if err == nil || !strings.Contains(err.Error(), "/etc/cairn/cairn.toml: line 2:") {
		t.Fatalf("err = %v", err)
	}
}

func TestWrongTypeNamesFile(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/home/u/.config/cairn/cairn.toml", "[host.gpu.nvidia]\nmanage = \"yes\"\n")
	_, _, err := config.Load(root, testDirs, env(nil))
	if err == nil || !strings.Contains(err.Error(), "host.gpu.nvidia.manage") {
		t.Fatalf("err = %v", err)
	}
}

func TestBadDurationNamesKey(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/home/u/.config/cairn/cairn.toml", "[host.sleep]\nhibernate_after = \"soon\"\n")
	_, _, err := config.Load(root, testDirs, env(nil))
	if err == nil || !strings.Contains(err.Error(), "host.sleep.hibernate_after") ||
		!strings.Contains(err.Error(), "cairn.toml") {
		t.Fatalf("err = %v", err)
	}
}

func TestEnvTypedValues(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	cfg, _, err := config.Load(root, testDirs, env(map[string]string{
		"CAIRN_HOST_GPU_NVIDIA_MANAGE":           "false",
		"CAIRN_HOST_SLEEP_HIBERNATE_AFTER":       "2h",
		"CAIRN_HOST_SLEEP_HIBERNATION_SWAP_PATH": "/s",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host.GPU.Nvidia.Manage || cfg.Host.Sleep.HibernateAfter.Duration != 2*time.Hour ||
		cfg.Host.Sleep.HibernationSwap.Path != "/s" {
		t.Errorf("cfg = %+v", cfg.Host)
	}
	_, _, err = config.Load(root, testDirs, env(map[string]string{"CAIRN_HOST_GPU_NVIDIA_MANAGE": "maybe"}))
	if err == nil || !strings.Contains(err.Error(), "CAIRN_HOST_GPU_NVIDIA_MANAGE") {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckEnv(t *testing.T) {
	ok := []string{"CAIRN_PROFILE=x", "CAIRN_HOST_SLEEP_LID=ignore", "PATH=/bin", "CAIRN_OTHER=1"}
	if err := config.CheckEnv(ok); err != nil {
		t.Errorf("unexpected: %v", err)
	}
	err := config.CheckEnv([]string{"CAIRN_HOST_SLEEP_LIDD=x"})
	if err == nil || !strings.Contains(err.Error(), "CAIRN_HOST_SLEEP_LIDD") {
		t.Errorf("err = %v", err)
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
	got, err := config.Explain(cfg, prov, "host.sleep.hibernate_after")
	if err != nil || got != "15min  defaults  (embedded)" {
		t.Errorf("got %q err %v", got, err)
	}
	if _, err := config.Explain(cfg, prov, "host.nope"); err == nil {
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
	if cfg.Host.Sleep.CriticalBattery != "poweroff" {
		t.Errorf("cfg = %+v", cfg.Host.Sleep)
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

func TestRecordKeys(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	cfg, _, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Knowledge.Root != "" || len(cfg.Tasks.GateBanned) != 0 {
		t.Fatalf("defaults %+v %+v", cfg.Knowledge, cfg.Tasks.GateBanned)
	}
	cfg = loadUser(t, "[knowledge]\nroot = \"~/kb\"\n[tasks]\ngate_banned = [\"holistic\", \"надёжный\"]\n")
	if errs := cfg.Validate(); len(errs) != 0 || cfg.Knowledge.Root != "~/kb" || len(cfg.Tasks.GateBanned) != 2 {
		t.Fatalf("%+v %v", cfg, errs)
	}
	if v, ok := cfg.Value("tasks.gate_banned"); !ok || v != "holistic, надёжный" {
		t.Fatalf("value %q %v", v, ok)
	}
	if v, ok := cfg.Value("knowledge.root"); !ok || v != "~/kb" {
		t.Fatalf("value %q %v", v, ok)
	}
	cfg, _, err = config.Load(root, testDirs, env(map[string]string{"CAIRN_TASKS_GATE_BANNED": "a, b,,c"}))
	if err != nil || strings.Join(cfg.Tasks.GateBanned, "|") != "a|b|c" {
		t.Fatalf("env: %+v %v", cfg.Tasks.GateBanned, err)
	}
	cfg = loadUser(t, "[knowledge]\nroot = \"rel/kb\"\n[tasks]\ngate_banned = [\"ok\", \" \"]\n")
	got := keys(cfg.Validate())
	if !got["knowledge.root"] || !got["tasks.gate_banned"] {
		t.Fatalf("no error: %v", got)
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

func TestConfigKnowledgeKeys(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	cfg, _, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Knowledge.Ignore) != 0 || cfg.Knowledge.StaleLines != 10 {
		t.Fatalf("defaults %+v", cfg.Knowledge)
	}
	if v, ok := cfg.Value("knowledge.stale_lines"); !ok || v != "10" {
		t.Fatalf("stale_lines %q %v", v, ok)
	}
	cfg = loadUser(t, "[knowledge]\nignore = [\"Archive/\", \"**/*.draft.md\"]\nstale_lines = 3\n")
	if errs := cfg.Validate(); len(errs) != 0 {
		t.Fatalf("valid refused: %v", errs)
	}
	if v, ok := cfg.Value("knowledge.ignore"); !ok || v != "Archive/, **/*.draft.md" {
		t.Fatalf("ignore %q %v", v, ok)
	}
	if out, err := config.Explain(cfg, config.Provenance{}, "knowledge.stale_lines"); err != nil || !strings.HasPrefix(out, "3") {
		t.Fatalf("explain %q %v", out, err)
	}
	keys0 := strings.Join(config.Keys(), " ")
	if !strings.Contains(keys0, "knowledge.ignore") || !strings.Contains(keys0, "knowledge.stale_lines") {
		t.Fatalf("keys %s", keys0)
	}
	for _, bad := range []string{"stale_lines = 0", "ignore = [\"!x\"]", "ignore = [\"\"]", "ignore = [\"/abs\"]"} {
		cfg = loadUser(t, "[knowledge]\n"+bad+"\n")
		got := keys(cfg.Validate())
		if !got["knowledge.stale_lines"] && !got["knowledge.ignore"] {
			t.Errorf("%s accepted: %v", bad, got)
		}
	}
}

func TestConfighubKeys(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	cfg, _, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Confighub.Tools) != 0 || len(cfg.Confighub.FollowRoots) != 0 {
		t.Fatalf("defaults %+v", cfg.Confighub)
	}
	cfg = loadUser(t, "[confighub]\ntools = [\"claude\", \"codex\"]\nfollow_roots = [\"~/dotfiles\", \"/srv/cfg\"]\n")
	if errs := cfg.Validate(); len(errs) != 0 {
		t.Fatalf("valid refused: %v", errs)
	}
	if v, ok := cfg.Value("confighub.tools"); !ok || v != "claude, codex" {
		t.Fatalf("tools %q %v", v, ok)
	}
	if v, ok := cfg.Value("confighub.follow_roots"); !ok || v != "~/dotfiles, /srv/cfg" {
		t.Fatalf("follow_roots %q %v", v, ok)
	}
	if out, err := config.Explain(cfg, config.Provenance{}, "confighub.tools"); err != nil || !strings.HasPrefix(out, "claude, codex") {
		t.Fatalf("explain %q %v", out, err)
	}
	ks := strings.Join(config.Keys(), " ")
	if !strings.Contains(ks, "confighub.tools") || !strings.Contains(ks, "confighub.follow_roots") {
		t.Fatalf("keys %s", ks)
	}
	for _, bad := range []string{"tools = [\"Claude\"]", "tools = [\"-x\"]", "tools = [\"a/b\"]", "tools = [\"\"]"} {
		got := keys(loadUser(t, "[confighub]\n"+bad+"\n").Validate())
		if !got["confighub.tools"] {
			t.Errorf("%s accepted: %v", bad, got)
		}
	}
	for _, bad := range []string{"follow_roots = [\"rel/dir\"]", "follow_roots = [\"\"]", "follow_roots = [\"/a/../b\"]", "follow_roots = [\"~\"]"} {
		got := keys(loadUser(t, "[confighub]\n"+bad+"\n").Validate())
		if !got["confighub.follow_roots"] {
			t.Errorf("%s accepted: %v", bad, got)
		}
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

func TestHostHygieneDefaults(t *testing.T) {
	root := fsx.Root{Dir: t.TempDir()}
	cfg, _, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	h := cfg.Host
	d := h.Disk
	if d.Watch.Warn.Value != 85 || d.Watch.Critical.Value != 95 || d.Watch.Interval.Duration != 15*time.Minute ||
		len(d.Watch.Roots) != 0 {
		t.Errorf("watch %+v", d.Watch)
	}
	if d.Journal.SystemMaxUse.Bytes != 1<<30 || d.Journal.SystemKeepFree.Bytes != 5<<30 || d.Coredump.MaxUse.Bytes != 2<<30 {
		t.Errorf("journal %+v coredump %+v", d.Journal, d.Coredump)
	}
	if !d.PackageCache.Manage || d.PackageCache.Keep != 2 {
		t.Errorf("package cache %+v", d.PackageCache)
	}
	c := d.Containers
	if c.Manage || c.BuildCacheAge.Duration != 14*24*time.Hour || !c.PruneDangling || c.PruneUnusedImages ||
		c.UnusedImageAge.Duration != 30*24*time.Hour {
		t.Errorf("containers %+v", c)
	}
	if d.Trash.Empty || d.Trash.Age.Duration != 30*24*time.Hour || len(d.Tmp) != 0 {
		t.Errorf("trash %+v tmp %+v", d.Trash, d.Tmp)
	}
	want := []config.Cache{
		{Name: "go-build", Path: "~/.cache/go-build", Max: config.Size{Bytes: 10 << 30}},
		{Name: "pip", Path: "~/.cache/pip", Max: config.Size{Bytes: 2 << 30}},
		{Name: "npm", Path: "~/.npm/_cacache", Max: config.Size{Bytes: 2 << 30}},
		{Name: "yarn", Path: "~/.cache/yarn", Max: config.Size{Bytes: 2 << 30}},
		{Name: "pnpm", Path: "~/.local/share/pnpm/store", Max: config.Size{Bytes: 5 << 30}},
		{Name: "cargo", Path: "~/.cargo/registry/cache", Max: config.Size{Bytes: 2 << 30}},
	}
	if len(d.Caches) != len(want) {
		t.Fatalf("caches %+v", d.Caches)
	}
	for i := range want {
		if d.Caches[i] != want[i] {
			t.Errorf("cache %d = %+v, want %+v", i, d.Caches[i], want[i])
		}
	}
	b := h.Backup
	if b.Keep != (config.Keep{Hourly: 24, Daily: 7, Weekly: 4, Monthly: 12}) || b.MinBattery != 30 ||
		b.LargeFile.Bytes != 1<<30 || len(b.Targets) != 0 {
		t.Errorf("backup %+v", b)
	}
	w := h.WIP
	if !w.Enable || len(w.Roots) != 0 || w.Interval.Duration != 5*time.Minute || w.MaxFileSize.Bytes != 20<<20 ||
		w.Expire.Duration != 14*24*time.Hour || w.SizeCap.Bytes != 500<<20 || w.MaxRepos != 50 {
		t.Errorf("wip %+v", w)
	}
	if errs := cfg.Validate(); len(errs) != 0 {
		t.Errorf("defaults invalid: %v", errs)
	}
}

func TestHostHygieneUserOverridesAndExplain(t *testing.T) {
	cfg := loadUser(t, `[host.disk.watch]
warn = "70%"
[[host.disk.cache]]
name = "mine"
path = "~/.cache/mine"
max = "3G"
[[host.backup.target]]
name = "usb"
kind = "mirror"
url = "path:/mnt/b"
interval = "2h"
max_age = "3d"
git_ignore = false
`)
	if cfg.Host.Disk.Watch.Warn.Value != 70 || len(cfg.Host.Disk.Caches) != 1 || cfg.Host.Disk.Caches[0].Max.Bytes != 3<<30 {
		t.Fatalf("disk %+v", cfg.Host.Disk)
	}
	ts := cfg.Host.Backup.Targets
	if len(ts) != 1 || ts[0].Kind != "mirror" || ts[0].Interval.Duration != 2*time.Hour ||
		ts[0].MaxAge.Duration != 72*time.Hour || ts[0].GitIgnore == nil || *ts[0].GitIgnore {
		t.Fatalf("targets %+v", ts)
	}
	if errs := cfg.Validate(); len(errs) != 0 {
		t.Fatalf("valid refused: %v", errs)
	}
	for _, k := range config.Keys() {
		if _, err := config.Explain(cfg, config.Provenance{}, k); err != nil {
			t.Errorf("explain %s: %v", k, err)
		}
	}
	if v, _ := cfg.Value("host.disk.journal.system_max_use"); v != "1G" {
		t.Errorf("journal value %q", v)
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

func TestModuleKeys(t *testing.T) {
	cfg := loadUser(t, "[modules]\nhost = true\nnotes = false\n")
	if on, set := cfg.Modules["host"]; !on || !set {
		t.Fatalf("modules %v", cfg.Modules)
	}
	if on, set := cfg.Modules["notes"]; on || !set {
		t.Fatalf("modules %v", cfg.Modules)
	}
	if _, set := cfg.Modules["nvim"]; set {
		t.Fatalf("an unset module must stay unset: %v", cfg.Modules)
	}
	if d, err := config.Defaults(); err != nil || len(d.Modules) != 0 {
		t.Fatalf("defaults set modules: %v %v", d.Modules, err)
	}
	root := fsx.Root{Dir: t.TempDir()}
	for _, body := range []string{"[modules]\nfoo = true\n", "[modules]\nhost = \"yes\"\n", "[modules.host]\nx = true\n"} {
		write(t, root, filepath.Join(testDirs.Config, "cairn.toml"), body)
		if _, _, err := config.Load(root, testDirs, env(nil)); err == nil {
			t.Fatalf("%q must be an error", body)
		}
	}
}
