package cli

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/detect"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/plan"
	"github.com/mrqwer/cairn/v3/internal/view"
)

// decodeOut runs cairn with args and decodes its stdout into v.
func decodeOut(t *testing.T, v any, args ...string) {
	t.Helper()
	out, stderr, err := runSplit(t, args...)
	if err != nil {
		t.Fatalf("cairn %s: %v\n%s\n%s", strings.Join(args, " "), err, out, stderr)
	}
	if err := json.Unmarshal([]byte(out), v); err != nil {
		t.Fatalf("cairn %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

func TestHistoryJSONOriginUndoneLatest(t *testing.T) {
	dir, _ := wsTestEnv(t)
	t.Setenv("CAIRN_ORIGIN", "")
	addProject(t, "a", dir)
	addProject(t, "b", dir)
	t.Setenv("CAIRN_ORIGIN", "tui")
	mustRun(t, "", "undo")
	t.Setenv("CAIRN_ORIGIN", "cli")
	var h view.HistoryJSON
	decodeOut(t, &h, "history", "--json")
	if len(h.Events) != 3 {
		t.Fatalf("events %+v", h.Events)
	}
	undo, b, a := h.Events[0], h.Events[1], h.Events[2]
	if undo.Kind != "undo" || undo.Origin != "tui" || b.Origin != "" || !b.Undone || a.Undone {
		t.Fatalf("events %+v", h.Events)
	}
	if !a.Latest || b.Latest || undo.Latest {
		t.Fatalf("latest: %+v", h.Events)
	}
	decodeOut(t, &h, "history", "-n", "1", "--json")
	if len(h.Events) != 1 || h.Events[0].ID != undo.ID {
		t.Fatalf("limit: %+v", h.Events)
	}

	var show view.HistoryShowJSON
	decodeOut(t, &show, "history", "show", b.ID, "--json")
	if show.ID != b.ID || !show.Undone || show.Latest || len(show.Files) != 1 ||
		show.Files[0].Path != filepath.Join(dir, "config/cairn/projects/b.toml") || !strings.Contains(show.Files[0].Diff, "+ ") {
		t.Fatalf("show %+v", show)
	}
	if _, _, err := runSplit(t, "history", "show", "999999", "--json"); err == nil {
		t.Fatal("show of a missing event succeeded")
	}
}

func TestHistoryShowJSONNoSnapshots(t *testing.T) {
	dir, _ := wsTestEnv(t)
	addProject(t, "a", dir)
	out, _, err := runSplit(t, "history", "show", "000001", "--json")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"before"`, `"after"`, `"before_exists"`} {
		if strings.Contains(out, k) {
			t.Fatalf("snapshot key %s in:\n%s", k, out)
		}
	}
}

func TestHostPlanJSON(t *testing.T) {
	dir := hostTestEnv(t)
	target := filepath.Join(dir, "config/systemd/user/cairn-test.service")
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	rootAct := plan.Action{Kind: plan.WriteFile, Path: "/etc/systemd/sleep.conf.d/50-cairn.conf", Content: []byte("cairn test\n"), NeedsRoot: true}
	oldDesired, oldCheck, oldDetect, oldBuilder, oldRoot := hostDesired, checkSelf, detectSystem, plan.RootBuilder, sysRoot
	t.Cleanup(func() {
		hostDesired, checkSelf, detectSystem, plan.RootBuilder, sysRoot = oldDesired, oldCheck, oldDetect, oldBuilder, oldRoot
	})
	sysRoot = fsx.Root{Dir: t.TempDir()}
	detectSystem = func(context.Context) (detect.System, error) { return detect.System{Desktop: "gnome"}, nil }
	hostDesired = func(context.Context, *config.Config, detect.System, string) ([]plan.Action, error) {
		return []plan.Action{{Kind: plan.WriteFile, Path: target, Content: []byte("[Unit]\nX=" + tok + "\n"), Reason: "test unit"}}, nil
	}
	plan.RootBuilder = func(string, config.Host, detect.System, string) ([]plan.Action, error) {
		return []plan.Action{rootAct}, nil
	}
	checkSelf = func(fsx.Root, string) error { return nil }
	writeFile(t, filepath.Join(dir, "config/cairn/cairn.toml"), "[host.sleep]\nlid = \"suspend\"\n")

	out, stderr, err := runSplit(t, "host", "plan", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr)
	}
	if strings.Contains(out, tok) {
		t.Fatalf("token in output:\n%s", out)
	}
	var hp view.HostPlanJSON
	if err := json.Unmarshal([]byte(out), &hp); err != nil {
		t.Fatal(err)
	}
	if len(hp.Actions) != 1 || hp.Actions[0].Path != target || hp.Actions[0].Kind != "WriteFile" || !hp.Actions[0].Pending ||
		hp.Actions[0].Reason != "test unit" || hp.Actions[0].NeedsRoot || !strings.HasPrefix(hp.Actions[0].Content, "[Unit]\n") {
		t.Fatalf("actions %+v", hp.Actions)
	}
	if len(hp.Root) != 1 || hp.Root[0].Path != rootAct.Path || !hp.Root[0].NeedsRoot || hp.Root[0].Content != "cairn test\n" {
		t.Fatalf("root %+v", hp.Root)
	}
	if !hp.Stale || hp.Blockers == nil {
		t.Fatalf("stale %v blockers %v", hp.Stale, hp.Blockers)
	}
	lid := false
	for _, s := range hp.Sleep {
		if !strings.HasPrefix(s.Key, "host.sleep.") {
			t.Fatalf("sleep holds %s", s.Key)
		}
		if s.Key == "host.sleep.lid" {
			lid = s.Value == "suspend" && s.Changed && s.Layer != "defaults"
		}
	}
	if !lid {
		t.Fatalf("sleep %+v", hp.Sleep)
	}
	// The view environment's HostPlan is the same.
	e, err := baseEnv()
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.HostPlan(context.Background())
	if err != nil || len(got.Actions) != 1 || len(got.Root) != 1 {
		t.Fatalf("env host plan %+v %v", got, err)
	}
}

func TestProjectLsJSONLiveUnknownWithoutTmux(t *testing.T) {
	dir, fd := wsTestEnv(t)
	addProject(t, "demo", dir)
	addProject(t, "old", dir)
	mustRun(t, "", "project", "archive", "old")
	fd.sessions = []*fSession{{id: "$1", name: "demo", key: "demo"}}
	var ps []view.ProjectJSON
	decodeOut(t, &ps, "project", "ls", "--json")
	if len(ps) != 1 || ps[0].ID != "demo" || ps[0].Live != "running" || ps[0].Status != "active" || ps[0].Root != dir || ps[0].Windows != 1 {
		t.Fatalf("ls %+v", ps)
	}
	decodeOut(t, &ps, "project", "ls", "--all", "--json")
	if len(ps) != 2 || ps[1].ID != "old" || ps[1].Live != "stopped" {
		t.Fatalf("ls --all %+v", ps)
	}
	newDriver = func(string) (wsDriver, error) { return nil, errors.New("no tmux") }
	decodeOut(t, &ps, "project", "ls", "--json")
	if len(ps) != 1 || ps[0].Live != "unknown" {
		t.Fatalf("without tmux %+v", ps)
	}
	out := mustRun(t, "", "project", "ls")
	if !strings.Contains(out, " ?") || strings.Contains(out, "unknown") {
		t.Fatalf("text keeps ?:\n%s", out)
	}
	// No project: an empty array.
	wsTestEnv(t)
	o, _, err := runSplit(t, "project", "ls", "--json")
	if err != nil || o != "[]\n" {
		t.Fatalf("empty: %q %v", o, err)
	}
}

func TestCaptureListJSON(t *testing.T) {
	_, fd := wsTestEnv(t)
	o, _, err := runSplit(t, "capture", "--list", "--json")
	if err != nil || o != "[]\n" {
		t.Fatalf("empty: %q %v", o, err)
	}
	fd.sessions = []*fSession{
		{id: "$1", name: "demo", key: "demo"},
		{id: "$2", name: "scratch\x1b]0;x\a", windows: []*fWindow{
			{id: "@1", name: "a", panes: []*fPane{{id: "%1"}, {id: "%2"}}},
			{id: "@2", name: "b", panes: []*fPane{{id: "%3"}}},
		}},
	}
	var us []view.UnmanagedJSON
	decodeOut(t, &us, "capture", "--list", "--json")
	if len(us) != 1 || us[0].Session != "scratch" || us[0].Windows != 2 || us[0].Panes != 3 {
		t.Fatalf("list %+v", us)
	}
	if _, _, err := runSplit(t, "capture", "x", "--json"); err == nil {
		t.Fatal("--json without --list accepted")
	}
}

func TestSvcStatusJSON(t *testing.T) {
	dir, _ := wsTestEnv(t)
	stubWorkspaceEnv(t, &roRunner{version: "3.4"})
	writeFile(t, filepath.Join(dir, "config/systemd/user/cairn-tmux.service"), "[Unit]\n")
	var us []view.UnitJSON
	decodeOut(t, &us, "system", "tmux", "service", "status", "--json")
	if len(us) != 2 || us[0].Unit != "cairn-tmux.service" || !us[0].File || us[0].Enabled != "disabled" ||
		us[1].Unit != "cairn-up.service" || us[1].File || us[1].Active == "" {
		t.Fatalf("units %+v", us)
	}
}

func TestConfigExplainAllJSON(t *testing.T) {
	dir := hostTestEnv(t)
	writeFile(t, filepath.Join(dir, "config/cairn/cairn.toml"), "[tasks]\nbranch_prefix = \"wip/\"\n")
	var ss []view.SettingJSON
	decodeOut(t, &ss, "config", "explain", "--json")
	keys := config.Keys()
	if len(ss) != len(keys) {
		t.Fatalf("got %d settings, want %d", len(ss), len(keys))
	}
	for i, s := range ss {
		if s.Key != keys[i] {
			t.Fatalf("setting %d is %s, want %s", i, s.Key, keys[i])
		}
		if s.Changed != (s.Key == "tasks.branch_prefix") {
			t.Errorf("%s changed=%v layer %s", s.Key, s.Changed, s.Layer)
		}
		if s.Key == "tasks.branch_prefix" && (s.Value != "wip/" || s.Layer == "defaults" || !strings.HasSuffix(s.File, "cairn.toml")) {
			t.Errorf("%+v", s)
		}
		if !s.Changed && (s.Layer != "defaults" || s.File != "embedded") {
			t.Errorf("%+v", s)
		}
	}
	// One key, as JSON and as text; every key as text.
	decodeOut(t, &ss, "config", "explain", "tasks.branch_prefix", "--json")
	if len(ss) != 1 || ss[0].Value != "wip/" {
		t.Fatalf("one key %+v", ss)
	}
	out := mustRun(t, "", "config", "explain")
	if n := strings.Count(out, "\n"); n != len(keys) || !strings.Contains(out, "tasks.branch_prefix  wip/  ") {
		t.Fatalf("text (%d lines):\n%s", n, out)
	}
	if out := mustRun(t, "", "config", "explain", "tasks.branch_prefix"); strings.HasPrefix(out, "tasks.") {
		t.Fatalf("single key text changed: %s", out)
	}
	if _, _, err := runSplit(t, "config", "explain", "hub.mcp.x", "--json"); err == nil {
		t.Fatal("hub key with --json accepted")
	}
	e, err := baseEnv()
	if err != nil {
		t.Fatal(err)
	}
	all, err := e.Settings()
	if err != nil || len(all) != len(keys) {
		t.Fatalf("env settings %d %v", len(all), err)
	}
}

func TestHistoryStoreRecordsOrigin(t *testing.T) {
	hostTestEnv(t)
	t.Setenv("CAIRN_ORIGIN", "web")
	s, err := openHistory()
	if err != nil || s.Origin != "web" {
		t.Fatalf("origin %q %v", s.Origin, err)
	}
	t.Setenv("CAIRN_ORIGIN", "web\n")
	if s, _ := openHistory(); s.Origin != "" {
		t.Fatalf("origin %q", s.Origin)
	}
}
