package cli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/detect"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
)

// setupBackup writes a config with three targets under a fake system root:
// "snap" (restic, headless, its fake restic exits 1 when FAKE_RESTIC_EXIT
// is set), "mirror" (rsync) and "usb" (an unplugged removable disk). Only
// fake tools are on PATH; each appends its argv to <bin>/calls.
func setupBackup(t *testing.T) (dir, bin string) {
	t.Helper()
	dir = hostTestEnv(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg := `[host.backup]
roots = ["~/p"]
[[host.backup.target]]
name = "snap"
url = "path:/bk/snap"
headless = true
[[host.backup.target]]
name = "mirror"
kind = "mirror"
url = "path:/bk/mirror"
[[host.backup.target]]
name = "usb"
kind = "mirror"
url = "path:/run/media/$USER/usb"
`
	must(os.MkdirAll(filepath.Join(dir, "config/cairn/secrets"), 0o700))
	must(os.WriteFile(filepath.Join(dir, "config/cairn/cairn.toml"), []byte(cfg), 0o644))
	must(os.WriteFile(filepath.Join(dir, "config/cairn/secrets/backup-snap"), []byte("pw"), 0o600))
	must(os.MkdirAll(filepath.Join(dir, "p"), 0o755))
	sys := filepath.Join(dir, "sysroot")
	// Local directory targets exist: a run never creates them.
	for _, d := range []string{"snap", "mirror", "vault"} {
		must(os.MkdirAll(filepath.Join(sys, "bk", d), 0o755))
	}
	must(os.MkdirAll(filepath.Join(sys, "run/media"), 0o755))

	bin = t.TempDir()
	script := "#!/bin/sh\necho \"$(basename \"$0\") $*\" >> " + bin + "/calls\n" +
		"if [ \"$(basename \"$0\")\" = restic ] && [ \"$1\" = backup ] && [ -n \"$FAKE_RESTIC_EXIT\" ]; then echo 'Fatal: repo broken' >&2; exit $FAKE_RESTIC_EXIT; fi\n" +
		"if [ \"$(basename \"$0\")\" = restic ] && [ \"$1\" = ls ]; then echo '{\"time\":\"2026-01-01T00:00:00Z\",\"id\":\"abc\",\"struct_type\":\"snapshot\"}'; fi\n" +
		"if [ \"$(basename \"$0\")\" = restic ] && [ \"$1\" = init ]; then env | grep '^RESTIC_PASSWORD' >> " + bin + "/initenv; for v in $(env | sed -n 's/^RESTIC_PASSWORD_FILE=//p'); do cat \"$v\" >> " + bin + "/initpw; done; [ -n \"$FAKE_INIT_EXIT\" ] && exit $FAKE_INIT_EXIT; fi\n" +
		"if [ \"$(basename \"$0\")\" = secret-tool ] && [ \"$1\" = lookup ]; then if [ -n \"$FAKE_SECRET\" ]; then printf old-pw; else exit 1; fi; fi\nexit 0\n"
	for _, n := range []string{"restic", "rsync", "ssh", "secret-tool", "gdbus"} {
		must(os.WriteFile(filepath.Join(bin, n), []byte(script), 0o755))
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("USER", "u")
	oldR, oldL, oldRoot, oldHead, oldMounted := backupRunner, backupLookPath, backupSysRoot, backupHTTPHead, backupMounted
	t.Cleanup(func() {
		backupRunner, backupLookPath, backupSysRoot, backupHTTPHead, backupMounted = oldR, oldL, oldRoot, oldHead, oldMounted
	})
	// The fake /bk destinations count as mounted disks.
	backupMounted = func(string) bool { return true }
	backupRunner = execx.OSRunner{}
	backupSysRoot = fsx.Root{Dir: sys}
	backupLookPath = func(n string) (string, error) {
		p, err := exec.LookPath(n)
		if err == nil && !strings.HasPrefix(p, bin+"/") {
			t.Fatalf("%s resolves to %s, outside the test bin dir", n, p)
		}
		return p, err
	}
	return dir, bin
}

func backupCalls(t *testing.T, bin string) string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(bin, "calls"))
	return string(b)
}

func TestBackupRunDryRunPrintsArgvOnly(t *testing.T) {
	dir, bin := setupBackup(t)
	out, err := runHost(t, "", "host", "backup", "run")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if c := backupCalls(t, bin); c != "" {
		t.Fatalf("dry run ran %q", c)
	}
	for _, want := range []string{"restic backup --one-file-system", "restic forget --tag cairn", "rsync -a --relative", "usb: skipped", "--run"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"RESTIC_", "backup-snap"} {
		if strings.Contains(out, bad) {
			t.Errorf("output shows %q:\n%s", bad, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "state/cairn/host/events.jsonl")); err == nil {
		t.Fatal("dry run logged events")
	}

	out, err = runHost(t, "", "host", "backup", "run", "mirror", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var js []map[string]any
	if err := json.Unmarshal([]byte(out), &js); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(js) != 1 || js[0]["target"] != "mirror" || js[0]["status"] != "ok" {
		t.Fatalf("json %v", js)
	}
}

func TestBackupRunExitCodes(t *testing.T) {
	dir, bin := setupBackup(t)
	out, err := runHost(t, "", "host", "backup", "run", "--run")
	if err != nil {
		t.Fatalf("all ok or skipped: %v\n%s", err, out)
	}
	if c := backupCalls(t, bin); !strings.Contains(c, "restic backup") || !strings.Contains(c, "rsync -a") {
		t.Fatalf("calls %q", c)
	}
	b, err := os.ReadFile(filepath.Join(dir, "state/cairn/host/events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), `"kind":"backup.run"`); n != 3 {
		t.Fatalf("%d events:\n%s", n, b)
	}
	if !strings.Contains(string(b), `"result":"skipped"`) {
		t.Fatalf("usb not skipped:\n%s", b)
	}

	// restic exit 3 (partial snapshot) is a warning, not a failure.
	t.Setenv("FAKE_RESTIC_EXIT", "3")
	out, err = runHost(t, "", "host", "backup", "run", "--run", "snap")
	if err != nil || !strings.Contains(out, "snap: partial") {
		t.Fatalf("partial: %v\n%s", err, out)
	}

	t.Setenv("FAKE_RESTIC_EXIT", "1")
	out, err = runHost(t, "", "host", "backup", "run", "--run")
	if err == nil || !strings.Contains(out, "snap: failed") || !strings.Contains(out, "Fatal: repo broken") {
		t.Fatalf("want failure: %v\n%s", err, out)
	}
	if out, err := runHost(t, "", "host", "backup", "run", "--run", "mirror", "usb"); err != nil {
		t.Fatalf("named targets: %v\n%s", err, out)
	}
	if _, err := runHost(t, "", "host", "backup", "run", "nope"); err == nil {
		t.Fatal("unknown target accepted")
	}
}

// initSeams fakes the terminal checks, the password prompt and the
// stdin-fed runner. It returns the prompts asked and, per stdin-fed call,
// the runner's calls and what it read on stdin.
type initFakes struct {
	prompts []string
	fake    *execx.FakeRunner
	stdin   []string
	// callsAtStore is the fake bin's calls file when the password was stored.
	callsAtStore string
}

func initSeams(t *testing.T, tty bool) *initFakes {
	t.Helper()
	f := &initFakes{fake: &execx.FakeRunner{Responses: map[string]execx.Response{
		"secret-tool store --label cairn backup vault service cairn-backup target vault": {},
	}}}
	oldTTY, oldRead, oldStdin := backupTTY, backupReadPassword, backupStdinRunner
	t.Cleanup(func() { backupTTY, backupReadPassword, backupStdinRunner = oldTTY, oldRead, oldStdin })
	backupTTY = func(*cobra.Command) bool { return tty }
	backupReadPassword = func(prompt string) ([]byte, error) {
		f.prompts = append(f.prompts, prompt)
		return []byte("s3cret-pw"), nil
	}
	backupStdinRunner = func(in io.Reader) execx.Runner {
		b, _ := io.ReadAll(in)
		f.stdin = append(f.stdin, string(b))
		if bin := os.Getenv("FAKE_BIN"); bin != "" {
			c, _ := os.ReadFile(filepath.Join(bin, "calls"))
			f.callsAtStore = string(c)
		}
		return f.fake
	}
	return f
}

func addVault(t *testing.T, dir string) {
	t.Helper()
	p := filepath.Join(dir, "config/cairn/cairn.toml")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, []byte("[[host.backup.target]]\nname = \"vault\"\nurl = \"path:/bk/vault\"\n")...)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInitStoresViaStdinNeverArgv(t *testing.T) {
	dir, bin := setupBackup(t)
	addVault(t, dir)
	f := initSeams(t, true)
	t.Setenv("FAKE_BIN", bin)
	out, err := runHost(t, "y\n", "host", "backup", "init", "vault")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(f.callsAtStore, "restic init") {
		t.Fatalf("stored before restic init: %q", f.callsAtStore)
	}
	if pw, _ := os.ReadFile(filepath.Join(bin, "initpw")); string(pw) != "s3cret-pw" {
		t.Fatalf("restic init read %q", pw)
	}
	if env, _ := os.ReadFile(filepath.Join(bin, "initenv")); !strings.HasPrefix(string(env), "RESTIC_PASSWORD_FILE=") || strings.Contains(string(env), "s3cret") {
		t.Fatalf("restic init env %q", env)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "run/cairn/init-*")); len(left) != 0 {
		t.Fatalf("temp password dir left: %v", left)
	}
	if !strings.Contains(out, "/bk/vault") || !strings.Contains(out, "initialised") {
		t.Fatalf("output:\n%s", out)
	}
	if len(f.prompts) != 2 {
		t.Fatalf("password asked %d times", len(f.prompts))
	}
	if len(f.stdin) != 1 || f.stdin[0] != "s3cret-pw" {
		t.Fatalf("stdin %q", f.stdin)
	}
	if len(f.fake.Calls) != 1 || strings.Join(f.fake.Calls[0], " ") != "secret-tool store --label cairn backup vault service cairn-backup target vault" {
		t.Fatalf("stdin runner calls %q", f.fake.Calls)
	}
	c := backupCalls(t, bin)
	if strings.TrimSpace(c) != "secret-tool lookup service cairn-backup target vault\nrestic init" {
		t.Fatalf("calls %q", c)
	}
	for _, s := range []string{c, out, strings.Join(f.fake.Calls[0], " ")} {
		if strings.Contains(s, "s3cret") {
			t.Fatalf("password leaked: %q", s)
		}
	}
}

func TestInitHeadlessWritesPrivateFile(t *testing.T) {
	dir, bin := setupBackup(t)
	f := initSeams(t, false)
	secret := filepath.Join(dir, "config/cairn/secrets/backup-snap")
	if err := os.Remove(secret); err != nil {
		t.Fatal(err)
	}
	out, err := runHost(t, "", "host", "backup", "init", "snap", "--yes")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	fi, err := os.Stat(secret)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("secret file %v %v", fi, err)
	}
	if b, _ := os.ReadFile(secret); string(b) != "s3cret-pw" {
		t.Fatalf("secret %q", b)
	}
	if len(f.stdin) != 0 || strings.TrimSpace(backupCalls(t, bin)) != "restic init" {
		t.Fatalf("stdin %q calls %q", f.stdin, backupCalls(t, bin))
	}
}

func TestInitRequiresConfirmation(t *testing.T) {
	dir, bin := setupBackup(t)
	addVault(t, dir)
	f := initSeams(t, false)
	out, err := runHost(t, "y\n", "host", "backup", "init", "vault")
	if err == nil || !strings.Contains(err.Error()+out, "--yes") {
		t.Fatalf("want refusal: %v\n%s", err, out)
	}
	if len(f.prompts) != 0 || len(f.stdin) != 0 || backupCalls(t, bin) != "" {
		t.Fatalf("ran something: prompts %q stdin %q calls %q", f.prompts, f.stdin, backupCalls(t, bin))
	}
	// On a terminal, "no" changes nothing.
	f = initSeams(t, true)
	if out, err := runHost(t, "n\n", "host", "backup", "init", "vault"); err != nil || !strings.Contains(out, "nothing changed") {
		t.Fatalf("declined: %v\n%s", err, out)
	}
	if len(f.prompts) != 0 || backupCalls(t, bin) != "" {
		t.Fatal("ran after no")
	}
}

func TestInitMirrorOnlyTestsReachability(t *testing.T) {
	_, bin := setupBackup(t)
	f := initSeams(t, false)
	out, err := runHost(t, "", "host", "backup", "init", "mirror", "--yes")
	if err != nil || !strings.Contains(out, "reachable") {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(f.prompts) != 0 || backupCalls(t, bin) != "" {
		t.Fatalf("mirror init asked or ran: %q %q", f.prompts, backupCalls(t, bin))
	}
	if out, err := runHost(t, "", "host", "backup", "init", "usb", "--yes"); err == nil || !strings.Contains(out+err.Error(), "unreachable") {
		t.Fatalf("unplugged usb: %v\n%s", err, out)
	}
}

func TestBackupTestCommand(t *testing.T) {
	_, bin := setupBackup(t)
	out, err := runHost(t, "", "host", "backup", "test", "snap")
	if err != nil || !strings.Contains(out, "snap: reachable, repository ok") {
		t.Fatalf("%v\n%s", err, out)
	}
	if c := backupCalls(t, bin); !strings.Contains(c, "restic snapshots --json") {
		t.Fatalf("calls %q", c)
	}
	if out, err := runHost(t, "", "host", "backup", "test", "usb"); err == nil || !strings.Contains(out, "unreachable") {
		t.Fatalf("usb: %v\n%s", err, out)
	}
}

func TestBackupVerifyCommand(t *testing.T) {
	dir, bin := setupBackup(t)
	out, err := runHost(t, "", "host", "backup", "verify", "snap")
	if err != nil || !strings.Contains(out, "restic check --read-data-subset=5%") || !strings.Contains(out, "--run") {
		t.Fatalf("dry run: %v\n%s", err, out)
	}
	if backupCalls(t, bin) != "" {
		t.Fatal("dry run ran commands")
	}
	state := filepath.Join(dir, "state/cairn/host/backup-verify.json")
	if _, err := os.Stat(state); err == nil {
		t.Fatal("dry run wrote state")
	}
	big := filepath.Join(dir, "p", "big.iso")
	if err := os.WriteFile(big, make([]byte, 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "config/cairn/cairn.toml")
	b, _ := os.ReadFile(p)
	if err := os.WriteFile(p, []byte(strings.Replace(string(b), "[host.backup]\n", "[host.backup]\nlarge_file = \"1K\"\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err = runHost(t, "", "host", "backup", "verify", "snap", "--run", "--due")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if c := backupCalls(t, bin); !strings.Contains(c, "restic check") || !strings.Contains(c, "restic ls --json --host ") {
		t.Fatalf("calls %q", c)
	}
	sb, err := os.ReadFile(state)
	if err != nil || !strings.Contains(string(sb), `"snap"`) || !strings.Contains(string(sb), big) {
		t.Fatalf("state %s %v", sb, err)
	}
	ev, _ := os.ReadFile(filepath.Join(dir, "state/cairn/host/events.jsonl"))
	if !strings.Contains(string(ev), `"kind":"backup.verify"`) {
		t.Fatalf("events %s", ev)
	}
	// Nothing is due a second time.
	if out, err := runHost(t, "", "host", "backup", "verify", "snap", "--run", "--due"); err != nil || !strings.Contains(out, "not due") {
		t.Fatalf("second: %v\n%s", err, out)
	}
}

func TestInitHostHintsBackup(t *testing.T) {
	hostTestEnv(t)
	old := detectSystem
	t.Cleanup(func() { detectSystem = old })
	detectSystem = func(context.Context) (detect.System, error) { return detect.System{}, nil }
	out, err := runHost(t, "", "init", "--host")
	if err != nil || !strings.Contains(out, "no backup target configured; see cairn host backup init") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestHostDoctorIncludesBackupRows(t *testing.T) {
	dir, _ := setupBackup(t)
	oldRoot, oldDet := sysRoot, detectSystem
	t.Cleanup(func() { sysRoot, detectSystem = oldRoot, oldDet })
	sysRoot = fsx.Root{Dir: t.TempDir()}
	detectSystem = func(context.Context) (detect.System, error) { return detect.System{PkgManager: "pacman"}, nil }
	if err := os.MkdirAll(filepath.Join(dir, "state/cairn/host"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state/cairn/host/backup-verify.json"),
		[]byte(`{"repo_size":{"snap":2048},"large":[{"path":"/x/big.iso","size":5368709120}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	checks, err := hostChecks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]doctor.Result{}
	for _, c := range checks {
		if strings.HasPrefix(c.ID(), "host.backup.") {
			got[c.ID()] = c.Run(context.Background())
		}
	}
	for _, id := range []string{"host.backup.tool", "host.backup.target.snap", "host.backup.target.mirror", "host.backup.target.usb", "host.backup.verify", "host.backup.large"} {
		if _, ok := got[id]; !ok {
			t.Fatalf("no row %s in %v", id, got)
		}
	}
	if r := got["host.backup.tool"]; r.Status != doctor.OK {
		t.Fatalf("tool: %+v", r)
	}
	if r := got["host.backup.target.snap"]; r.Status != doctor.Warn || !strings.Contains(r.Evidence, "never") || !strings.Contains(r.Evidence, "2.0 KiB") {
		t.Fatalf("snap: %+v", r)
	}
	if r := got["host.backup.large"]; !strings.Contains(r.Evidence, "/x/big.iso") {
		t.Fatalf("large: %+v", r)
	}
}

func TestBackupRunOnMountFlag(t *testing.T) {
	_, bin := setupBackup(t)
	if out, err := runHost(t, "", "host", "backup", "run", "mirror", "--run"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	before := backupCalls(t, bin)
	out, err := runHost(t, "", "host", "backup", "run", "mirror", "--run", "--on-mount")
	if err != nil || !strings.Contains(out, "mirror: skipped (recent)") || backupCalls(t, bin) != before {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestInitStoresOnlyAfterResticInit(t *testing.T) {
	dir, _ := setupBackup(t)
	addVault(t, dir)
	f := initSeams(t, true)
	t.Setenv("FAKE_INIT_EXIT", "1")
	if out, err := runHost(t, "", "host", "backup", "init", "vault", "--yes"); err == nil {
		t.Fatalf("want failure\n%s", out)
	}
	if len(f.stdin) != 0 || len(f.fake.Calls) != 0 {
		t.Fatalf("stored after failed init: %q", f.stdin)
	}
	secret := filepath.Join(dir, "config/cairn/secrets/backup-snap")
	if err := os.Remove(secret); err != nil {
		t.Fatal(err)
	}
	if out, err := runHost(t, "", "host", "backup", "init", "snap", "--yes"); err == nil {
		t.Fatalf("headless: want failure\n%s", out)
	}
	if _, err := os.Lstat(secret); !os.IsNotExist(err) {
		t.Fatalf("headless file written after failed init: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "run/cairn/init-*")); len(left) != 0 {
		t.Fatalf("temp password dir left: %v", left)
	}
}

func TestInitKeepsExistingKeyringEntry(t *testing.T) {
	dir, bin := setupBackup(t)
	addVault(t, dir)
	f := initSeams(t, true)
	t.Setenv("FAKE_SECRET", "1")
	out, err := runHost(t, "", "host", "backup", "init", "vault", "--yes")
	if err == nil || !strings.Contains(err.Error()+out, "--force") {
		t.Fatalf("want refusal: %v\n%s", err, out)
	}
	if len(f.prompts) != 0 || len(f.stdin) != 0 || strings.Contains(backupCalls(t, bin), "restic init") || strings.Contains(out, "old-pw") {
		t.Fatalf("acted: prompts %q stdin %q calls %q\n%s", f.prompts, f.stdin, backupCalls(t, bin), out)
	}
	if out, err := runHost(t, "", "host", "backup", "init", "vault", "--yes", "--force"); err != nil || len(f.stdin) != 1 {
		t.Fatalf("--force: %v %q\n%s", err, f.stdin, out)
	}
}
