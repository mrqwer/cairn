package plan_test

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/plan"
)

const unitFile = "/config/systemd/user/cairn-web.service"

func newRoot(t *testing.T) fsx.Root {
	t.Helper()
	return fsx.Root{Dir: t.TempDir()}
}

func put(t *testing.T, root fsx.Root, p, content string) {
	t.Helper()
	if err := root.WriteAtomic(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func state(t *testing.T, a plan.Action, root fsx.Root, inv *inventory.Inventory) plan.State {
	t.Helper()
	p := plan.Resolve([]plan.Action{a}, root, inv)
	if len(p.Actions) != 1 {
		t.Fatalf("got %d actions", len(p.Actions))
	}
	return p.Actions[0].State
}

func TestResolveStates(t *testing.T) {
	root := newRoot(t)
	want := "[Service]\nExecStart=cairn web\n"
	a := plan.Action{Kind: plan.WriteFile, Path: unitFile, Content: []byte(want)}
	inv := &inventory.Inventory{}

	if s := state(t, a, root, inv); s != plan.Create {
		t.Fatalf("missing file: state %q, want create", s)
	}
	put(t, root, unitFile, want)
	if s := state(t, a, root, inv); s != plan.Foreign {
		t.Fatalf("present, not in inventory: state %q, want foreign", s)
	}
	inv.Upsert(inventory.Entry{Path: unitFile, SHA256: fsx.SHA256([]byte(want))})
	if s := state(t, a, root, inv); s != plan.Unchanged {
		t.Fatalf("same content, in inventory: state %q, want unchanged", s)
	}
	b := a
	b.Content = []byte("[Service]\nExecStart=cairn web --port 1\n")
	if s := state(t, b, root, inv); s != plan.Update {
		t.Fatalf("desired content changed: state %q, want update", s)
	}
	put(t, root, unitFile, "edited by hand\n")
	if s := state(t, a, root, inv); s != plan.ModifiedByUser {
		t.Fatalf("sha differs from inventory: state %q, want modified-by-user", s)
	}
	put(t, root, unitFile, want)
	if err := os.Chmod(root.Path(unitFile), 0o600); err != nil {
		t.Fatal(err)
	}
	if s := state(t, a, root, inv); s != plan.Update {
		t.Fatalf("mode differs: state %q, want update", s)
	}
}

func TestResolveOtherKinds(t *testing.T) {
	root := newRoot(t)
	inv := &inventory.Inventory{}
	unit := plan.Action{Kind: plan.EnableUnit, Unit: "cairn-web.service", UserUnit: true}
	if s := state(t, unit, root, inv); s != plan.Create {
		t.Fatalf("enable not in inventory: %q", s)
	}
	dis := plan.Action{Kind: plan.DisableUnit, Unit: "cairn-web.service", UserUnit: true}
	if s := state(t, dis, root, inv); s != plan.Unchanged {
		t.Fatalf("disable of unmanaged unit: %q", s)
	}
	rm := plan.Action{Kind: plan.RemoveFile, Path: unitFile}
	if s := state(t, rm, root, inv); s != plan.Unchanged {
		t.Fatalf("remove of missing file: %q", s)
	}
	dir := plan.Action{Kind: plan.MakeDir, Path: "/state/cairn/web", Mode: 0o700}
	if s := state(t, dir, root, inv); s != plan.Create {
		t.Fatalf("missing dir: %q", s)
	}
	// A command is pending only when another action is.
	reload := plan.Action{Kind: plan.RunCommand, Cmd: []string{"systemctl", "--user", "daemon-reload"}}
	if p := plan.Resolve([]plan.Action{dir, reload}, root, inv); p.Actions[1].State != plan.Update {
		t.Fatalf("command with a pending action: %q", p.Actions[1].State)
	}
	if p := plan.Resolve([]plan.Action{dis, reload}, root, inv); p.Actions[1].State != plan.Unchanged {
		t.Fatalf("command alone: %q", p.Actions[1].State)
	}
}

func TestRender(t *testing.T) {
	root := newRoot(t)
	p := plan.Resolve([]plan.Action{
		{Kind: plan.WriteFile, Path: unitFile, Content: []byte("x"), Reason: "the web service"},
		{Kind: plan.EnableUnit, Unit: "cairn-web.service", UserUnit: true},
	}, root, &inventory.Inventory{})
	var buf bytes.Buffer
	plan.Render(&buf, p)
	out := buf.String()
	for _, s := range []string{unitFile, "# the web service", "create", "WriteFile", "cairn-web.service (user)"} {
		if !strings.Contains(out, s) {
			t.Errorf("render missing %q:\n%s", s, out)
		}
	}
	buf.Reset()
	plan.Render(&buf, plan.Plan{})
	if strings.TrimSpace(buf.String()) != "nothing to do" {
		t.Fatalf("empty plan render %q", buf.String())
	}
}

func TestCommandAllowlist(t *testing.T) {
	for _, c := range []struct {
		cmd []string
		ok  bool
	}{
		{[]string{"systemctl", "--user", "daemon-reload"}, true},
		{[]string{"systemctl", "--user", "enable", "cairn-web.service"}, true},
		{[]string{"systemctl", "--user", "reenable", "cairn-web.service"}, true},
		{[]string{"systemctl", "--user", "restart", "cairn-tmux.service"}, true},
		{[]string{"systemctl", "--user", "disable", "cairn-up.service"}, true},
		{[]string{"systemctl", "--user", "enable", "pipewire.service"}, false},
		{[]string{"systemctl", "--user", "enable", "cairn-../x.service"}, false},
		{[]string{"systemctl", "daemon-reload"}, false},
		{[]string{"systemctl", "enable", "cairn-web.service"}, false},
		{[]string{"gsettings", "set", "org.example", "k", "1"}, false},
		{[]string{"sh", "-c", "true"}, false},
		{nil, false},
	} {
		err := plan.CheckUserAction(plan.Action{Kind: plan.RunCommand, Cmd: c.cmd})
		if (err == nil) != c.ok {
			t.Errorf("%q: err=%v, want ok=%v", c.cmd, err, c.ok)
		}
	}
	if err := plan.CheckUserAction(plan.Action{Kind: plan.EnableUnit, Unit: "cairn-x.service"}); err == nil {
		t.Error("a system unit enable must be rejected")
	}
	if err := plan.CheckUserAction(plan.Action{Kind: plan.EnableUnit, Unit: "cairn-x.service", UserUnit: true}); err != nil {
		t.Errorf("user unit enable: %v", err)
	}
	if err := plan.CheckUserAction(plan.Action{Kind: plan.WriteFile, Path: "rel/x"}); err == nil {
		t.Error("a relative path must be rejected")
	}
}

func TestCheckSelfPath(t *testing.T) {
	if err := plan.CheckSelfPath("/usr/local/bin/cairn"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/my bin/cairn", "/x%/cairn", "/x;rm/cairn"} {
		if plan.CheckSelfPath(p) == nil {
			t.Errorf("%q accepted", p)
		}
	}
}
