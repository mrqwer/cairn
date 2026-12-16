package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/rev"
)

func TestSettingsSetGetUnsetUndo(t *testing.T) {
	dir := hostTestEnv(t)
	// A fresh home, stamped so by its first command.
	old, oldStamp := moduleSet, stampBaseline
	t.Cleanup(func() { moduleSet, stampBaseline = old, oldStamp })
	moduleSet, stampBaseline = detectModules, writeBaseline
	cfg := filepath.Join(dir, "config/cairn/cairn.toml")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	const mine = "# my settings\n[ui.web]\nport = 7000 # fixed\n"
	if err := os.WriteFile(cfg, []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := mustRun(t, "", "settings", "ui.web.port"); got != "7000\n" {
		t.Fatalf("get: %q", got)
	}
	mustRun(t, "", "settings", "ui.web.port", "8080")
	mustRun(t, "", "settings", "agents.notify.enabled", "false")
	mustRun(t, "", "settings", "modules.servers", "true")
	want := "# my settings\n[ui.web]\nport = 8080 # fixed\n\n[agents.notify]\nenabled = false\n\n[modules]\nservers = true\n"
	if got := readFile(t, cfg); got != want {
		t.Fatalf("cairn.toml:\n%s\nwant:\n%s", got, want)
	}
	evs := historyEvents(t)
	if len(evs) != 3 || evs[0].Kind != "settings" {
		t.Fatalf("history %+v", evs)
	}
	// The same value again changes nothing and records nothing.
	if out := mustRun(t, "", "settings", "ui.web.port", "8080"); !strings.Contains(out, "already") || len(historyEvents(t)) != 3 {
		t.Fatalf("set again: %q", out)
	}

	list := mustRun(t, "", "settings")
	for _, l := range []string{"ui.web.port = 8080", "# user", "agents.max_running = 4\n", "modules.servers = true"} {
		if !strings.Contains(list, l) {
			t.Errorf("list lacks %q:\n%s", l, list)
		}
	}
	var js settingsJSON
	if err := json.Unmarshal([]byte(mustRun(t, "", "settings", "--json")), &js); err != nil {
		t.Fatal(err)
	}
	if js.File != cfg || js.Rev != rev.Of([]byte(want)) || len(js.Settings) < 20 {
		t.Fatalf("list --json: file %s rev %s, %d settings", js.File, js.Rev, len(js.Settings))
	}
	// A fresh home has the host module off: its keys are not listed, its
	// switch is; get still answers.
	for _, e := range js.Settings {
		if strings.HasPrefix(e.Key, "host.") {
			t.Errorf("listed %s of a module that is off", e.Key)
		}
	}
	if !strings.Contains(list, "modules.host = false\n") || mustRun(t, "", "settings", "host.wip.interval") != "5min\n" {
		t.Errorf("module off: list\n%s", list)
	}

	mustRun(t, "", "settings", "ui.web.port", "--unset")
	if got := readFile(t, cfg); strings.Contains(got, "port") || !strings.Contains(got, "# my settings\n[ui.web]\n") {
		t.Fatalf("unset left:\n%s", got)
	}
	if got := mustRun(t, "", "settings", "ui.web.port"); got != "0\n" {
		t.Fatalf("default after unset: %q", got)
	}
	if out := mustRun(t, "", "settings", "ui.web.port", "--unset"); !strings.Contains(out, "not set") || len(historyEvents(t)) != 4 {
		t.Fatalf("unset again: %q", out)
	}
	for range 4 {
		mustRun(t, "", "undo")
	}
	if got := readFile(t, cfg); got != mine {
		t.Fatalf("undo left:\n%s", got)
	}
}

func TestSettingsRefusals(t *testing.T) {
	dir := hostTestEnv(t)
	cfg := filepath.Join(dir, "config/cairn/cairn.toml")
	for _, args := range [][]string{
		{"nope.key", "1"},
		{"nope.key"},
		{"agents.max_running", "many"},
		{"agents.max_running", "-1"}, // validation
		{"ui.web.theme", "pink"},
		{"ui.web.port", "70000"},
		{"agents.notify.min_interval", "soon"}, // decode
		{"host.disk.cache", "x"},
		{"agents.account.claude", "work"},
		{"modules.nope", "true"},
		{"ui.web.port", "1", "--unset"},
		{"--unset"},
		{"ui.web.port", "--schema"},
	} {
		if out, err := runHost(t, "", append([]string{"settings"}, args...)...); err == nil {
			t.Errorf("settings %v accepted:\n%s", args, out)
		}
	}
	if _, err := os.Stat(cfg); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refusal wrote cairn.toml: %v", err)
	}
	if n := len(historyEvents(t)); n != 0 {
		t.Fatalf("refusals recorded %d events", n)
	}
	out, err := runHost(t, "", "settings", "agents.account.claude", "work")
	if err == nil || !strings.Contains(err.Error(), "cairn account default") {
		t.Fatalf("account key: %v %s", err, out)
	}

	// Written another way: refused, the file untouched.
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	inline := "ui = { web = { port = 1 } }\n"
	if err := os.WriteFile(cfg, []byte(inline), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := runHost(t, "", "settings", "ui.web.port", "2"); err == nil || !strings.Contains(err.Error(), "by hand") {
		t.Fatalf("inline table: %v %s", err, out)
	}
	if got := readFile(t, cfg); got != inline {
		t.Fatalf("inline table rewritten:\n%s", got)
	}
}

func TestSettingsExpectRev(t *testing.T) {
	dir := hostTestEnv(t)
	cfg := filepath.Join(dir, "config/cairn/cairn.toml")
	// No file yet: its revision is that of empty content.
	mustRun(t, "", "settings", "agents.max_running", "2", "--expect-rev", rev.Of(nil))
	r := rev.Of([]byte(readFile(t, cfg)))
	_, err := runHost(t, "", "settings", "agents.max_running", "3", "--expect-rev", rev.Of(nil))
	var ce *ChangedError
	if !errors.As(err, &ce) || ce.ExitCode() != 3 {
		t.Fatalf("stale rev: %v", err)
	}
	var js settingsJSON
	if err := json.Unmarshal([]byte(mustRun(t, "", "settings", "agents.max_running", "3", "--expect-rev", r, "--json")), &js); err != nil {
		t.Fatal(err)
	}
	if js.Setting == nil || js.Setting.Value != "3" || js.Setting.Layer != "user" || js.Setting.Default != "4" || js.Rev != rev.Of([]byte(readFile(t, cfg))) {
		t.Fatalf("set --json: %+v", js)
	}
}

func TestSettingsEnvOverrideNoted(t *testing.T) {
	hostTestEnv(t)
	t.Setenv(config.EnvName("agents.max_running"), "9")
	out := mustRun(t, "", "settings", "agents.max_running", "2")
	if !strings.Contains(out, "note: the env layer (CAIRN_AGENTS_MAX_RUNNING) overrides it: agents.max_running = 9") {
		t.Fatalf("no override note:\n%s", out)
	}
}

func TestSettingsSchema(t *testing.T) {
	hostTestEnv(t)
	var s []config.Field
	if err := json.Unmarshal([]byte(mustRun(t, "", "settings", "--schema", "--json")), &s); err != nil {
		t.Fatal(err)
	}
	if len(s) != len(config.Schema()) || s[0].Group != "General" {
		t.Fatalf("schema: %d fields, first %+v", len(s), s[0])
	}
	text := mustRun(t, "", "settings", "--schema")
	for _, g := range config.Groups {
		if !strings.Contains(text, g+":\n") {
			t.Errorf("schema text lacks group %s", g)
		}
	}
}

// A cairn.toml linked from a dotfiles repo stays a link and its target
// takes the change (undo too); the file keeps its mode, a new one is 0600.
func TestSettingsKeepsLinkAndMode(t *testing.T) {
	dir := hostTestEnv(t)
	cfg := filepath.Join(dir, "config/cairn/cairn.toml")
	mustRun(t, "", "settings", "agents.max_running", "2")
	if fi, err := os.Stat(cfg); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("new cairn.toml: %v %v", fi.Mode(), err)
	}
	if err := os.Remove(cfg); err != nil {
		t.Fatal(err)
	}
	dots := filepath.Join(dir, "dots/cairn.toml")
	if err := os.MkdirAll(filepath.Dir(dots), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dots, []byte("# dots\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dots, cfg); err != nil {
		t.Fatal(err)
	}
	isLink := func() {
		t.Helper()
		if fi, err := os.Lstat(cfg); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("cairn.toml is no longer a link: %v", err)
		}
		if fi, err := os.Stat(dots); err != nil || fi.Mode().Perm() != 0o640 {
			t.Fatalf("target mode %v %v", fi.Mode(), err)
		}
	}
	mustRun(t, "", "settings", "ui.web.port", "8080")
	isLink()
	if got := readFile(t, dots); got != "# dots\n\n[ui.web]\nport = 8080\n" {
		t.Fatalf("target:\n%s", got)
	}
	mustRun(t, "", "undo")
	isLink()
	if got := readFile(t, dots); got != "# dots\n" {
		t.Fatalf("undo left:\n%s", got)
	}
}

func TestSettingsPlainErrors(t *testing.T) {
	dir := hostTestEnv(t)
	for args, want := range map[string]string{
		"agents.max_running -3":         "a negative value goes after --: cairn settings <key> -- -3",
		"agents.account.claude work":    "run: cairn account default claude work",
		"agents.notify.min_interval 5x": `agents.notify.min_interval: "5x" is not a duration (e.g. 30s, 15min, 2h)`,
		"host.wip.size_cap lots":        `host.wip.size_cap: "lots" is not a size`,
		"host.disk.watch.warn 120%":     `host.disk.watch.warn: "120%" is not a percentage`,
	} {
		out, err := runHost(t, "", append([]string{"settings"}, strings.Fields(args)...)...)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("settings %s: %v\n%s", args, err, out)
		}
	}
	// With --, a negative number is a value (refused here by validation).
	if _, err := runHost(t, "", "settings", "agents.max_running", "--", "-3"); err == nil || !strings.Contains(err.Error(), "negative") {
		t.Errorf("-- -3: %v", err)
	}
	if out := mustRun(t, "", "settings", "profile", "work"); !strings.Contains(out, "note: "+filepath.Join(dir, "config/cairn/profiles/work.toml")+" does not exist yet") {
		t.Errorf("profile note:\n%s", out)
	}
	for _, l := range strings.Split(mustRun(t, "", "settings", "--schema"), "\n") {
		if len([]rune(l)) > 80 {
			t.Errorf("schema line over 80 columns: %q", l)
		}
	}
	if !strings.Contains(mustRun(t, "", "settings", "--schema"), "one of: dark, auto") {
		t.Error("schema text hides the choices")
	}
}

// TestSettingsMasksNotifyURL: the topic in notify.url is a bearer secret;
// only the single-key get prints it, everything else shows scheme and
// host (the list, explain, the confirmation and the history summary).
func TestSettingsMasksNotifyURL(t *testing.T) {
	hostTestEnv(t)
	out := mustRun(t, "", "settings", "notify.url", "https://ntfy.sh/topicSECRET")
	if strings.Contains(out, "SECRET") || !strings.Contains(out, "notify.url = https://ntfy.sh/…") {
		t.Fatalf("confirmation: %q", out)
	}
	if got := mustRun(t, "", "settings", "notify.url"); got != "https://ntfy.sh/topicSECRET\n" {
		t.Fatalf("get: %q", got)
	}
	for _, args := range [][]string{{"settings"}, {"settings", "--json"}, {"config", "explain"}, {"config", "explain", "--json"}} {
		if out := mustRun(t, "", args...); strings.Contains(out, "SECRET") {
			t.Errorf("%v shows the topic:\n%s", args, out)
		}
	}
	if out := mustRun(t, "", "history", "--json"); strings.Contains(out, "SECRET") || !strings.Contains(out, "ntfy.sh/…") {
		t.Errorf("history --json:\n%s", out)
	}
}
