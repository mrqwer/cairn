package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/execx"
	"github.com/mrqwer/cairn/internal/fsx"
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
	must(os.MkdirAll(filepath.Join(sys, "bk"), 0o755))
	must(os.MkdirAll(filepath.Join(sys, "run/media"), 0o755))

	bin = t.TempDir()
	script := "#!/bin/sh\necho \"$(basename \"$0\") $*\" >> " + bin + "/calls\n" +
		"if [ \"$(basename \"$0\")\" = restic ] && [ \"$1\" = backup ] && [ -n \"$FAKE_RESTIC_EXIT\" ]; then echo 'Fatal: repo broken' >&2; exit $FAKE_RESTIC_EXIT; fi\nexit 0\n"
	for _, n := range []string{"restic", "rsync", "ssh", "secret-tool", "gdbus"} {
		must(os.WriteFile(filepath.Join(bin, n), []byte(script), 0o755))
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("USER", "u")
	oldR, oldL, oldRoot, oldHead := backupRunner, backupLookPath, backupSysRoot, backupHTTPHead
	t.Cleanup(func() { backupRunner, backupLookPath, backupSysRoot, backupHTTPHead = oldR, oldL, oldRoot, oldHead })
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
