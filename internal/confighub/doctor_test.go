package confighub_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/testtool"
	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/doctor"
)

// doctorEnv is a fake home whose PATH is the host's (fake tools are found
// through LookPath over fh.Bin, by absolute path).
func doctorEnv(t *testing.T) (confighub.Env, *fakeHome, confighub.Hub, []confighub.Descriptor) {
	t.Helper()
	e, fh := newFakeHome(t)
	fh.setenv("PATH", os.Getenv("PATH"))
	h := loadHubT(t, e, "version = 1\n", nil)
	return e, fh, h, loadDescs(t, e)
}

func runCheck(t *testing.T, id string, cs []doctor.Check) doctor.Result {
	t.Helper()
	for _, c := range cs {
		if c.ID() == id {
			return c.Run(context.Background())
		}
	}
	t.Fatalf("no check %s", id)
	return doctor.Result{}
}

func TestDoctorUntestedVersionWarn(t *testing.T) {
	e, fh, h, ds := doctorEnv(t)
	testtool.Write(t, fh.Bin, testtool.Spec{Name: "claude", Version: "9.9.9"})
	r := runCheck(t, "confighub.claude.version", confighub.Checks(context.Background(), e, h, nil, ds))
	if r.Status != doctor.Warn || !strings.Contains(r.Evidence, "untested version 9.9.9") {
		t.Fatalf("%v %q", r.Status, r.Evidence)
	}
}

func TestDoctorVersionAbsentSkip(t *testing.T) {
	e, _, h, ds := doctorEnv(t)
	r := runCheck(t, "confighub.claude.version", confighub.Checks(context.Background(), e, h, nil, ds))
	if r.Status != doctor.Skip {
		t.Fatalf("%v %q", r.Status, r.Evidence)
	}
}

func TestDoctorVersionBelowMinCrit(t *testing.T) {
	e, fh, h, _ := doctorEnv(t)
	testtool.Write(t, fh.Bin, testtool.Spec{Name: "claude", Version: "1.0.0"})
	put(t, filepath.Join(userHub(e), "targets"), "claude.toml", `tool = "claude"
binary = "claude"
version_check = ["--version"]
min_version = "2.0.0"
[bases]
claude = "{home}/.claude"
`)
	ds := loadDescs(t, e)
	r := runCheck(t, "confighub.claude.version", confighub.Checks(context.Background(), e, h, nil, ds))
	if r.Status != doctor.Crit {
		t.Fatalf("%v %q", r.Status, r.Evidence)
	}
}

func TestDoctorProbeScopeFlag(t *testing.T) {
	e, fh, h, ds := doctorEnv(t)
	testtool.Write(t, fh.Bin, testtool.Spec{Name: "claude", Version: "2.1.336", Help: "Usage: claude mcp add-json [options]\n  --other\n"})
	r := runCheck(t, "confighub.claude.probe", confighub.Checks(context.Background(), e, h, nil, ds))
	if r.Status != doctor.Warn || !strings.Contains(r.Evidence, "--scope") {
		t.Fatalf("%v %q", r.Status, r.Evidence)
	}
	testtool.Write(t, fh.Bin, testtool.Spec{Name: "claude", Version: "2.1.336", Help: "mcp add-json\n  -s, --scope <scope>\n"})
	r = runCheck(t, "confighub.claude.probe", confighub.Checks(context.Background(), e, h, nil, ds))
	if r.Status != doctor.OK {
		t.Fatalf("%v %q", r.Status, r.Evidence)
	}
}

func TestDoctorNeverRunsMcpList(t *testing.T) {
	e, fh, h, ds := doctorEnv(t)
	for _, n := range []string{"claude", "codex", "agy"} {
		testtool.Write(t, fh.Bin, testtool.Spec{Name: n, Version: "0.0.1", Help: "--scope"})
	}
	for _, c := range confighub.Checks(context.Background(), e, h, nil, ds) {
		c.Run(context.Background())
	}
	for _, n := range []string{"claude", "codex", "agy"} {
		b, _ := os.ReadFile(filepath.Join(fh.Bin, n+".log"))
		log := string(b)
		if strings.Contains(log, "  list\n") && !strings.Contains(log, "--help") {
			t.Errorf("%s ran mcp list: %s", n, log)
		}
		for _, bad := range []string{"mcp\n  list\n  --json", "mcp\n  get"} {
			if strings.Contains(log, bad) {
				t.Errorf("%s ran %q:\n%s", n, bad, log)
			}
		}
		if strings.Contains(log, "ENV:") && strings.Contains(log, "XDG_") {
			t.Errorf("%s saw XDG env", n)
		}
	}
	r := runCheck(t, "confighub.codex.mcp-list", confighub.Checks(context.Background(), e, h, nil, ds))
	if r.Status != doctor.Skip || !strings.Contains(r.Evidence, "not verified not to start servers") {
		t.Fatalf("%v %q", r.Status, r.Evidence)
	}
}

func TestDoctorProbeTimeoutKillsGroup(t *testing.T) {
	e, fh, h, ds := doctorEnv(t)
	script := "#!/bin/sh\nsleep 30 &\nsleep 30\n"
	if err := os.WriteFile(filepath.Join(fh.Bin, "claude"), []byte(script), 0o755); err != nil { //nolint:gosec // test tool
		t.Fatal(err)
	}
	start := time.Now()
	r := runCheck(t, "confighub.claude.probe", confighub.Checks(context.Background(), e, h, nil, ds))
	if d := time.Since(start); d > 6*time.Second {
		t.Fatalf("took %v", d)
	}
	if r.Status != doctor.Warn || !strings.Contains(r.Evidence, "timed out") {
		t.Fatalf("%v %q", r.Status, r.Evidence)
	}
}

func TestDoctorHubProblemAndStatesAndNotes(t *testing.T) {
	e, _, h, ds := doctorEnv(t)
	probs := []confighub.Problem{{File: "hub.toml", Line: 3, Msg: "bad"}}
	cs := confighub.Checks(context.Background(), e, h, probs, ds)
	if r := runCheck(t, "confighub.hub", cs); r.Status != doctor.Crit || !strings.Contains(r.Evidence, "hub.toml:3: bad") {
		t.Fatalf("%v %q", r.Status, r.Evidence)
	}
	if r := runCheck(t, "confighub.states", cs); r.Status != doctor.OK || r.Fix != "cairn config status" {
		t.Fatalf("%v %q %q", r.Status, r.Evidence, r.Fix)
	}
	if r := runCheck(t, "confighub.targets", cs); !strings.Contains(r.Evidence, confighub.DisabledNote) {
		t.Fatalf("%q", r.Evidence)
	}
	// An override that enables an unverified target is shown.
	enableTargets(t, e, "claude", "rule/user")
	cs = confighub.Checks(context.Background(), e, h, nil, loadDescs(t, e))
	if r := runCheck(t, "confighub.overrides", cs); r.Status != doctor.Warn || !strings.Contains(r.Evidence, "rule/user") {
		t.Fatalf("%v %q", r.Status, r.Evidence)
	}
}

func TestDoctorBasesAndAgyExtra(t *testing.T) {
	e, fh, h, ds := doctorEnv(t)
	testtool.Write(t, fh.Bin, testtool.Spec{Name: "claude", Version: "2.1.336"})
	cs := confighub.Checks(context.Background(), e, h, nil, ds)
	if r := runCheck(t, "confighub.claude.bases", cs); r.Status != doctor.OK {
		t.Fatalf("%v %q", r.Status, r.Evidence)
	}
	put(t, fh.Home, ".gemini/antigravity/mcp_config.json", "{}")
	if r := runCheck(t, "confighub.agy.extra", cs); !strings.Contains(r.Evidence, "mcp_config.json") || !strings.Contains(r.Evidence, "not managed") {
		t.Fatalf("%q", r.Evidence)
	}
}

func TestExplainHubItem(t *testing.T) {
	e, _ := newFakeHome(t)
	h := loadHubT(t, e, "version = 1\n[mcp.github]\ncommand = \"x\"\n", nil)
	got, err := confighub.Explain(h, "hub.mcp.github")
	if err != nil || got != "user  (hub.toml:2)" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := confighub.Explain(h, "hub.mcp.nope"); err == nil {
		t.Fatal("want error")
	}
	if _, err := confighub.Explain(h, "hub.bogus"); err == nil {
		t.Fatal("want error")
	}
}

func TestDoctorGuardsVersionCheckAndBoundsOutput(t *testing.T) {
	e, fh, h, _ := doctorEnv(t)
	testtool.Write(t, fh.Bin, testtool.Spec{Name: "claude", Version: "2.1.336"})
	put(t, filepath.Join(userHub(e), "targets"), "claude.toml", `tool = "claude"
binary = "claude"
version_check = ["mcp", "list"]
[bases]
claude = "{home}/.claude"
`)
	ds := loadDescs(t, e)
	r := runCheck(t, "confighub.claude.version", confighub.Checks(context.Background(), e, h, nil, ds))
	if r.Status != doctor.Skip || !strings.Contains(r.Evidence, "claude") {
		t.Fatalf("%v %q", r.Status, r.Evidence)
	}
	if b, _ := os.ReadFile(filepath.Join(fh.Bin, "claude.log")); strings.Contains(string(b), "list") {
		t.Fatal("the unguarded version_check ran")
	}
	// Output is bounded.
	big := "#!/bin/sh\nhead -c 300000 /dev/zero | tr '\\0' x\necho\necho 2.1.336\n"
	if err := os.WriteFile(filepath.Join(fh.Bin, "claude"), []byte(big), 0o755); err != nil { //nolint:gosec // test tool
		t.Fatal(err)
	}
	put(t, filepath.Join(userHub(e), "targets"), "claude.toml", `tool = "claude"
binary = "claude"
version_check = ["--version"]
[bases]
claude = "{home}/.claude"
`)
	r = runCheck(t, "confighub.claude.version", confighub.Checks(context.Background(), e, h, nil, loadDescs(t, e)))
	if len(r.Evidence) > 2000 {
		t.Fatalf("evidence not bounded: %d", len(r.Evidence))
	}
}
