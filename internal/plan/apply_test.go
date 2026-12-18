package plan_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/execx"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/inventory"
	"github.com/mrqwer/cairn/v4/internal/plan"
)

const (
	userInvPath = "/state/cairn/web/managed.json"
	dropIn      = "/config/systemd/user/cairn-web.service.d/50-cairn.conf"
)

var errExit1 = errors.New("exit status 1")

func newEnv(t *testing.T) (plan.Env, *execx.FakeRunner) {
	t.Helper()
	fr := &execx.FakeRunner{Responses: map[string]execx.Response{
		"systemctl --user daemon-reload":                {},
		"systemctl --user is-enabled cairn-web.service": {Out: []byte("disabled\n"), Err: errExit1},
		"systemctl --user enable cairn-web.service":     {},
	}}
	return plan.Env{
		Root:          newRoot(t),
		Runner:        fr,
		UserInv:       &inventory.Inventory{},
		UserInvPath:   userInvPath,
		UserBackupDir: "/state/cairn/web/backup",
	}, fr
}

func desired() []plan.Action {
	return []plan.Action{
		{Kind: plan.MakeDir, Path: "/state/cairn/web/run", Mode: 0o700, Class: inventory.ManagedDir, Policy: "web"},
		{Kind: plan.WriteFile, Path: unitFile, Content: []byte(fsx.Header("web") + "[Service]\n"), Class: inventory.DropIn, Policy: "web"},
		{Kind: plan.WriteFile, Path: dropIn, Content: []byte("[Service]\nEnvironment=X=1\n"), Mode: 0o600, Class: inventory.DropIn, Policy: "web"},
		{Kind: plan.RunCommand, Cmd: []string{"systemctl", "--user", "daemon-reload"}},
		{Kind: plan.EnableUnit, Unit: "cairn-web.service", UserUnit: true, Policy: "web"},
	}
}

func TestApplyIsIdempotent(t *testing.T) {
	env, fr := newEnv(t)
	ctx := context.Background()
	p := plan.Resolve(desired(), env.Root, env.UserInv)
	if len(p.Pending()) != len(desired()) {
		t.Fatalf("first plan: %d pending, want all %d", len(p.Pending()), len(desired()))
	}
	if err := plan.Apply(ctx, p, env, plan.Options{UserOnly: true}); err != nil {
		t.Fatal(err)
	}
	if st, err := env.Root.Stat(dropIn); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("drop-in mode: %v %v", st, err)
	}
	inv, err := inventory.Load(env.Root, userInvPath)
	if err != nil {
		t.Fatal(err)
	}
	env.UserInv = inv
	unit, ok := inv.Get("user-unit:cairn-web.service")
	if !ok || unit.Previous != "disabled" || unit.Class != inventory.UnitEnable {
		t.Fatalf("unit entry: %+v %v", unit, ok)
	}
	if e, ok := inv.Get(unitFile); !ok || e.Policy != "web" || e.Class != inventory.DropIn {
		t.Fatalf("file entry: %+v %v", e, ok)
	}
	calls := len(fr.Calls)
	p2 := plan.Resolve(desired(), env.Root, env.UserInv)
	if pend := p2.Pending(); len(pend) != 0 {
		t.Fatalf("second plan not empty: %+v", pend)
	}
	var buf bytes.Buffer
	plan.Render(&buf, p2)
	if strings.TrimSpace(buf.String()) != "nothing to do" {
		t.Fatalf("render: %q", buf.String())
	}
	if err := plan.Apply(ctx, p2, env, plan.Options{}); err != nil {
		t.Fatal(err)
	}
	if len(fr.Calls) != calls {
		t.Fatalf("no-op apply ran commands: %q", fr.Calls[calls:])
	}
}

func TestApplyRefusesModifiedByUser(t *testing.T) {
	env, _ := newEnv(t)
	ctx := context.Background()
	if err := plan.Apply(ctx, plan.Resolve(desired(), env.Root, env.UserInv), env, plan.Options{}); err != nil {
		t.Fatal(err)
	}
	put(t, env.Root, unitFile, "hand edit\n")
	p := plan.Resolve(desired(), env.Root, env.UserInv)
	err := plan.Apply(ctx, p, env, plan.Options{})
	if !errors.Is(err, plan.ErrModifiedByUser) || !strings.Contains(err.Error(), unitFile) {
		t.Fatalf("err=%v, want ErrModifiedByUser naming %s", err, unitFile)
	}
	if got, _ := env.Root.ReadFile(unitFile); string(got) != "hand edit\n" {
		t.Fatalf("file overwritten without force: %q", got)
	}
	if err := plan.Apply(ctx, p, env, plan.Options{Force: true}); err != nil {
		t.Fatal(err)
	}
	want := desired()[1].Content
	if got, _ := env.Root.ReadFile(unitFile); !bytes.Equal(got, want) {
		t.Fatalf("force did not overwrite: %q", got)
	}
	if e, _ := env.UserInv.Get(unitFile); e.SHA256 != fsx.SHA256(want) {
		t.Fatalf("inventory sha not updated: %+v", e)
	}
}

func TestForeignFileBackedUp(t *testing.T) {
	env, _ := newEnv(t)
	ctx := context.Background()
	put(t, env.Root, unitFile, "theirs\n")
	w := plan.Action{Kind: plan.WriteFile, Path: unitFile, Content: []byte("managed\n"), Class: inventory.DropIn, Policy: "web"}
	p := plan.Resolve([]plan.Action{w}, env.Root, env.UserInv)
	if p.Actions[0].State != plan.Foreign {
		t.Fatalf("state %q", p.Actions[0].State)
	}
	if err := plan.Apply(ctx, p, env, plan.Options{}); err != nil {
		t.Fatal(err)
	}
	backup := "/state/cairn/web/backup/%config%systemd%user%cairn-web.service"
	if got, err := env.Root.ReadFile(backup); err != nil || string(got) != "theirs\n" {
		t.Fatalf("backup %q %v", got, err)
	}
	if e, ok := env.UserInv.Get(unitFile); !ok || e.Backup != backup {
		t.Fatalf("entry %+v", e)
	}
	// Removing a managed file that has a backup restores the original.
	rm := plan.Action{Kind: plan.RemoveFile, Path: unitFile}
	if err := plan.Apply(ctx, plan.Resolve([]plan.Action{rm}, env.Root, env.UserInv), env, plan.Options{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := env.Root.ReadFile(unitFile); string(got) != "theirs\n" {
		t.Fatalf("original not restored: %q", got)
	}
	if _, ok := env.UserInv.Get(unitFile); ok {
		t.Fatal("entry kept after remove")
	}
}

func TestApplyValidatesBeforeExecuting(t *testing.T) {
	env, fr := newEnv(t)
	bad := []plan.Action{
		{Kind: plan.WriteFile, Path: unitFile, Content: []byte("x")},
		{Kind: plan.RunCommand, Cmd: []string{"sh", "-c", "true"}},
	}
	err := plan.Apply(context.Background(), plan.Resolve(bad, env.Root, env.UserInv), env, plan.Options{})
	if err == nil || !strings.Contains(err.Error(), "sh") {
		t.Fatalf("err=%v", err)
	}
	if env.Root.Exists(unitFile) || len(fr.Calls) != 0 {
		t.Fatal("actions executed before validation finished")
	}
	env.UserBackupDir = ""
	if err := plan.Apply(context.Background(), plan.Resolve(bad[:1], env.Root, env.UserInv), env, plan.Options{}); err == nil {
		t.Fatal("applied without a backup directory")
	}
}

func TestUninstallKeepsPreexistingDir(t *testing.T) {
	env, _ := newEnv(t)
	dir := "/state/cairn/mine"
	if err := env.Root.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	mk := []plan.Action{{Kind: plan.MakeDir, Path: dir, Mode: 0o700, Class: inventory.ManagedDir}}
	if err := plan.Apply(context.Background(), plan.Resolve(mk, env.Root, env.UserInv), env, plan.Options{}); err != nil {
		t.Fatal(err)
	}
	if e, ok := env.UserInv.Get(dir); !ok || e.Previous != "preexisting" {
		t.Fatalf("record %+v", e)
	}
	rm := []plan.Action{{Kind: plan.RemoveFile, Path: dir, Class: inventory.ManagedDir}}
	if err := plan.Apply(context.Background(), plan.Resolve(rm, env.Root, env.UserInv), env, plan.Options{}); err != nil {
		t.Fatal(err)
	}
	if !env.Root.Exists(dir) {
		t.Fatal("pre-existing directory removed")
	}
	if _, ok := env.UserInv.Get(dir); ok {
		t.Fatal("record kept")
	}
}
