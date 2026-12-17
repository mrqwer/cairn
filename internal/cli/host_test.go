package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/detect"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/plan"
)

func runHost(t *testing.T, stdin string, args ...string) (string, error) {
	t.Helper()
	cmd := NewRootCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return buf.String(), err
}

func hostTestEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	for env, sub := range map[string]string{
		"XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "XDG_DATA_HOME": "data",
		"XDG_CACHE_HOME": "cache", "XDG_RUNTIME_DIR": "run",
	} {
		t.Setenv(env, filepath.Join(dir, sub))
	}
	// A change-bus write of a goroutine still finishing (a server's last
	// event) can land while t.TempDir is removed; on macOS that fails the
	// test with "directory not empty". Clear the runtime dir first, until
	// it stays gone.
	t.Cleanup(func() {
		rt := filepath.Join(dir, "run")
		for i := 0; i < 20; i++ {
			if os.RemoveAll(rt) == nil {
				if _, err := os.Stat(rt); os.IsNotExist(err) {
					return
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	// cairn up reads the user manager's environment: never the real one.
	old := sessionEnvRunner
	t.Cleanup(func() { sessionEnvRunner = old })
	sessionEnvRunner = &execx.FakeRunner{Responses: map[string]execx.Response{
		"systemctl --user show-environment": {Out: []byte("WAYLAND_DISPLAY=wayland-test\n")}}}
	return dir
}

func TestHostPlanAndApply(t *testing.T) {
	dir := hostTestEnv(t)
	target := filepath.Join(dir, "config/systemd/user/cairn-test.service")
	rootAct := plan.Action{Kind: plan.WriteFile, Path: "/etc/systemd/sleep.conf.d/50-cairn.conf", Content: []byte("cairn test\n"), NeedsRoot: true}
	oldDesired, oldCheck, oldSudo, oldDetect, oldBuilder := hostDesired, checkSelf, runSudo, detectSystem, plan.RootBuilder
	t.Cleanup(func() {
		hostDesired, checkSelf, runSudo, detectSystem, plan.RootBuilder = oldDesired, oldCheck, oldSudo, oldDetect, oldBuilder
	})
	detectSystem = func(context.Context) (detect.System, error) { return detect.System{Desktop: "gnome"}, nil }
	hostDesired = func(_ context.Context, _ *config.Config, sys detect.System, _ string) ([]plan.Action, error) {
		if sys.Desktop != "gnome" {
			t.Errorf("hostDesired got sys %+v", sys)
		}
		return []plan.Action{{Kind: plan.WriteFile, Path: target, Content: []byte("[Unit]\n"), Reason: "test unit"}}, nil
	}
	plan.RootBuilder = func(mode string, _ config.Host, _ detect.System, _ string) ([]plan.Action, error) {
		if mode != plan.ModeApply {
			t.Errorf("builder mode %q", mode)
		}
		return []plan.Action{rootAct}, nil
	}
	checkSelf = func(fsx.Root, string) error { return nil }
	type sudoCall struct {
		mode       string
		yes, force bool
		req        plan.RootRequest
	}
	var calls []sudoCall
	runSudo = func(_ context.Context, _ *cobra.Command, _, mode string, yes, force bool, request []byte) error {
		req, err := plan.ReadRootRequest(bytes.NewReader(request))
		calls = append(calls, sudoCall{mode, yes, force, req})
		return err
	}

	out, err := runHost(t, "", "host", "plan")
	if err != nil || !strings.Contains(out, target) || !strings.Contains(out, "create") ||
		!strings.Contains(out, "preview (exact plan is computed by root at apply time):") ||
		!strings.Contains(out, "/etc/systemd/sleep.conf.d/50-cairn.conf") {
		t.Fatalf("plan: %v\n%s", err, out)
	}

	out, err = runHost(t, "n\n", "host", "apply")
	if err != nil || !strings.Contains(out, "Apply these changes? [y/N]") || !strings.Contains(out, "aborted") {
		t.Fatalf("declined apply: %v\n%s", err, out)
	}
	if _, err := os.Stat(target); err == nil || len(calls) != 0 {
		t.Fatal("declined apply changed something")
	}

	if out, err = runHost(t, "", "host", "apply", "--yes", "--force"); err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Root changes will be shown and confirmed by the privileged step.") ||
		strings.Contains(out, "/etc/systemd/sleep.conf.d/50-cairn.conf") {
		t.Fatalf("apply must not show the root plan itself:\n%s", out)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("user file not written: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "state/cairn/host/managed.json")); err != nil {
		t.Fatalf("user inventory not saved: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("sudo calls: %d", len(calls))
	}
	c := calls[0]
	if c.mode != plan.ModeApply || !c.yes || !c.force || c.req.Mode != plan.ModeApply {
		t.Fatalf("sudo call %+v", c)
	}

	// With user-level work done, root work alone asks no user-side question.
	calls = nil
	out, err = runHost(t, "", "host", "apply")
	if err != nil || strings.Contains(out, "Apply these changes?") || len(calls) != 1 || calls[0].yes {
		t.Fatalf("root-only apply: calls=%+v err=%v\n%s", calls, err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "run/cairn/host-plan.json")); err == nil {
		t.Fatal("a plan file was written")
	}
}

func TestHostDesiredMustNotReturnRootActions(t *testing.T) {
	hostTestEnv(t)
	oldDesired, oldDetect := hostDesired, detectSystem
	t.Cleanup(func() { hostDesired, detectSystem = oldDesired, oldDetect })
	detectSystem = func(context.Context) (detect.System, error) { return detect.System{}, nil }
	hostDesired = func(context.Context, *config.Config, detect.System, string) ([]plan.Action, error) {
		return []plan.Action{{Kind: plan.WriteFile, Path: "/etc/x", NeedsRoot: true}}, nil
	}
	if _, err := runHost(t, "", "host", "plan"); err == nil || !strings.Contains(err.Error(), "RootBuilder") {
		t.Fatalf("err=%v", err)
	}
}

func TestApplyRootRequiresRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root")
	}
	_, err := runHost(t, "{}", "host", "apply-root", "--mode", "apply")
	if err == nil || !strings.Contains(err.Error(), "must run as root") {
		t.Fatalf("err=%v", err)
	}
}

func TestHostApplyRootFailureLeavesUserSideAlone(t *testing.T) {
	_, calls := wireEnv(t)
	target := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "systemd/user/cairn-test.service")
	hostDesired = func(context.Context, *config.Config, detect.System, string) ([]plan.Action, error) {
		return []plan.Action{{Kind: plan.WriteFile, Path: target, Content: []byte("[Unit]\n")}}, nil
	}
	withRootBuilder(t, plan.Action{Kind: plan.WriteFile, Path: "/etc/systemd/sleep.conf.d/50-cairn.conf", Content: []byte("x\n"), NeedsRoot: true})
	runSudo = func(context.Context, *cobra.Command, string, string, bool, bool, []byte) error {
		*calls = append(*calls, sudoRec{})
		return errors.New("exit status 1")
	}
	out, err := runHost(t, "", "host", "apply", "--yes")
	if err == nil || !strings.Contains(err.Error(), "user-level changes were not applied") || len(*calls) != 1 {
		t.Fatalf("err=%v calls=%d\n%s", err, len(*calls), out)
	}
	if _, err := os.Stat(target); err == nil {
		t.Fatal("user file written although the root step failed")
	}
}

func TestHostPlanAndApplyPrintSleepBlockers(t *testing.T) {
	_, _ = wireEnv(t)
	hostDesired = func(context.Context, *config.Config, detect.System, string) ([]plan.Action, error) { return nil, nil }
	withRootBuilder(t, plan.Action{Kind: plan.RunCommand, Cmd: []string{"systemctl", "daemon-reload"}, NeedsRoot: true})
	want := "hibernation will be refused at sleep entry until: Hibernation swap is active — " +
		"create and enable a swap file or partition at least as large as RAM, then set host.sleep.hibernation_swap.path"
	for _, args := range [][]string{{"host", "plan"}, {"host", "apply", "--yes"}} {
		out, err := runHost(t, "", args...)
		if err != nil || !strings.Contains(out, want) || !strings.Contains(out, "until: Running kernel matches installed modules — reboot") {
			t.Fatalf("%v: err=%v\n%s", args, err, out)
		}
	}
}

func TestPlanJSONGroupsHygienePolicies(t *testing.T) {
	_, _ = wireEnv(t)
	unit := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "systemd/user")
	file := func(name, policy string) plan.Action {
		return plan.Action{Kind: plan.WriteFile, Path: filepath.Join(unit, name), Content: []byte("[Unit]\n"), Policy: policy}
	}
	hostDesired = func(context.Context, *config.Config, detect.System, string) ([]plan.Action, error) {
		return []plan.Action{
			file("cairn-host-notify.path", "sleep"), file("cairn-disk-clean.timer", "disk"),
			file("cairn-backup-t-a.timer", "backup"), file("cairn-disk-watch.timer", "disk"),
			file("cairn-wip.timer", "wip"), file("cairn-backup-verify.timer", "backup"),
		}, nil
	}
	withRootBuilder(t,
		plan.Action{Kind: plan.WriteFile, Path: "/etc/systemd/journald.conf.d/50-cairn.conf", Content: []byte("x\n"), NeedsRoot: true, Policy: "disk"},
		plan.Action{Kind: plan.WriteFile, Path: "/etc/systemd/sleep.conf.d/50-cairn.conf", Content: []byte("x\n"), NeedsRoot: true, Policy: "sleep"},
		plan.Action{Kind: plan.EnableUnit, Unit: "paccache.timer", NeedsRoot: true, Policy: "disk"},
	)
	out, err := runHost(t, "", "host", "plan", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var got struct {
		Actions, Root []map[string]any
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	policies := func(acts []map[string]any) string {
		var ps []string
		for _, a := range acts {
			p, ok := a["policy"].(string)
			if !ok {
				t.Fatalf("action without policy: %v", a)
			}
			ps = append(ps, p)
		}
		return strings.Join(ps, " ")
	}
	if p := policies(got.Actions); p != "sleep disk disk backup backup wip" {
		t.Errorf("user actions grouped as %q", p)
	}
	if p := policies(got.Root); p != "disk disk sleep" {
		t.Errorf("root actions grouped as %q", p)
	}
}

// Apply removes the units of a backup target that is no longer configured:
// what the user inventory records but the policies no longer produce.
func TestHostPlanRemovesStaleBackupUnits(t *testing.T) {
	root, _ := wireEnv(t)
	withRootBuilder(t)
	hostDesired = func(context.Context, *config.Config, detect.System, string) ([]plan.Action, error) { return nil, nil }
	unit := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "systemd/user/cairn-backup-t-old.timer")
	body := []byte("[Timer]\n")
	if err := root.WriteAtomic(unit, body, 0o644); err != nil {
		t.Fatal(err)
	}
	inv := &inventory.Inventory{}
	inv.Upsert(inventory.Entry{Path: unit, Policy: "backup", Class: inventory.DropIn, SHA256: fsx.SHA256(body)})
	inv.Upsert(inventory.Entry{Path: "user-unit:cairn-backup-t-old.timer", Policy: "backup", Class: inventory.UnitEnable, Previous: "disabled"})
	if err := inv.Save(root, filepath.Join(os.Getenv("XDG_STATE_HOME"), "cairn/host/managed.json")); err != nil {
		t.Fatal(err)
	}
	out, err := runHost(t, "", "host", "plan")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"DisableUnit  cairn-backup-t-old.timer (user)", "RemoveFile   " + unit} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	}
}
