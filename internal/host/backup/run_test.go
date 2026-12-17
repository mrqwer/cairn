package backup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// fakeBin puts fake restic, rsync, ssh, secret-tool, gdbus and git binaries
// alone on PATH. Each one appends its argv (one line, words joined by
// spaces) to <bin>/calls and restic also its RESTIC_* environment to
// <bin>/env. FAKE_RESTIC_OUT is printed by restic backup; FAKE_EXIT, when
// set, is the exit status of every fake after printing FAKE_STDERR.
func fakeBin(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	script := `#!/bin/sh
echo "$(basename "$0") $*" >> "` + bin + `/calls"
if [ "$(basename "$0")" = restic ]; then
  env | grep '^RESTIC_' | sort >> "` + bin + `/env"
  if [ "$1" = backup ] && [ -n "$FAKE_RESTIC_OUT" ]; then cat "$FAKE_RESTIC_OUT"; fi
  for a in "$@"; do
    case "$a" in --exclude-file|--iexclude-file) want=1 ;; *) if [ -n "$want" ]; then { stat -c '%a' "$a" 2>/dev/null || stat -f '%Lp' "$a"; } >> "` + bin + `/modes"; cat "$a" >> "` + bin + `/excl"; want=; fi ;; esac
  done
fi
if [ "$(basename "$0")" = git ] && [ -n "$FAKE_GIT_OUT" ]; then printf '%s\0' "$FAKE_GIT_OUT"; fi
if [ "$(basename "$0")" = restic ] && [ "$1" = backup ] && [ -n "$FAKE_EXIT_BACKUP" ]; then echo "$FAKE_STDERR" >&2; exit $FAKE_EXIT_BACKUP; fi
if [ "$(basename "$0")" = gdbus ]; then echo "${FAKE_GDBUS:-(<false>,)}"; fi
if [ -n "$FAKE_STDERR" ]; then echo "$FAKE_STDERR" >&2; fi
exit ${FAKE_EXIT:-0}
`
	for _, n := range []string{"restic", "rsync", "ssh", "secret-tool", "gdbus", "git"} {
		if err := os.WriteFile(filepath.Join(bin, n), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	return bin
}

func calls(t *testing.T, bin string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(bin, "calls"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func allTools(bin string) Tools {
	return Tools{Restic: bin + "/restic", Rsync: bin + "/rsync", SSH: bin + "/ssh", SecretTool: bin + "/secret-tool", Gdbus: bin + "/gdbus"}
}

type runEnv struct {
	home, bin string
	d         xdg.Dirs
	r         Runner
	log       events.Log
	b         config.Backup
}

func newRunEnv(t *testing.T) *runEnv {
	t.Helper()
	home, d := testEnv(t)
	bin := fakeBin(t)
	if err := os.MkdirAll(filepath.Join(home, "p"), 0o755); err != nil {
		t.Fatal(err)
	}
	log := events.Log{Root: fsx.Root{Dir: "/"}, Path: filepath.Join(d.State, "host", "events.jsonl")}
	return &runEnv{
		home: home, bin: bin, d: d, log: log,
		b: config.Backup{MinBattery: 30, Keep: config.Keep{Hourly: 24, Daily: 7, Weekly: 4, Monthly: 12}},
		r: Runner{
			Exec: execx.OSRunner{}, Root: fsx.Root{Dir: t.TempDir()}, Tools: allTools(bin), Dirs: d, Home: home, Log: log,
			Now:      func() time.Time { return time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC) },
			HTTPHead: func(context.Context, string) error { return nil },
			Mounted:  func(string) bool { return true },
		},
	}
}

func (e *runEnv) target(t *testing.T, bt config.BackupTarget) Target {
	t.Helper()
	if bt.Roots == nil {
		bt.Roots = []string{filepath.Join(e.home, "p")}
	}
	tg, err := Resolve(bt, e.b, e.home, "u", nil)
	if err != nil {
		t.Fatal(err)
	}
	// A local directory target must exist, as the user creates it.
	if tg.Scheme == SchemePath && !MountTree(tg.Dest) {
		if err := os.MkdirAll(e.r.Root.Path(tg.Dest), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return tg
}

func (e *runEnv) events(t *testing.T) []events.Event {
	t.Helper()
	evs, _, err := e.log.ReadFrom(0)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func TestReadPower(t *testing.T) {
	root := t.TempDir()
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, p), []byte(s+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if p := ReadPower(fsx.Root{Dir: root}); !p.OnAC || p.Known {
		t.Fatalf("no supplies: %+v", p)
	}
	write("sys/class/power_supply/BAT0/type", "Battery")
	write("sys/class/power_supply/BAT0/capacity", "25")
	write("sys/class/power_supply/AC/type", "Mains")
	write("sys/class/power_supply/AC/online", "0")
	if p := ReadPower(fsx.Root{Dir: root}); p.OnAC || !p.Known || p.Percent != 25 {
		t.Fatalf("battery: %+v", p)
	}
	write("sys/class/power_supply/AC/online", "1")
	if p := ReadPower(fsx.Root{Dir: root}); !p.OnAC || p.Percent != 25 {
		t.Fatalf("ac: %+v", p)
	}
}

func TestRunSkipsUnreachablePathTarget(t *testing.T) {
	e := newRunEnv(t)
	tg := e.target(t, config.BackupTarget{Name: "disk", URL: "path:/run/media/u/disk", Headless: true})
	// The mount point's parent exists, the disk itself is unplugged.
	if err := os.MkdirAll(e.r.Root.Path("/run/media/u"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := e.r.Run(context.Background(), tg, e.b, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "skipped" || !strings.HasPrefix(res.Reason, "unreachable: ") {
		t.Fatalf("%+v", res)
	}
	for _, c := range calls(t, e.bin) {
		if strings.HasPrefix(c, "restic") {
			t.Fatalf("restic ran: %v", c)
		}
	}
	evs := e.events(t)
	if len(evs) != 1 || evs[0].Kind != events.KindBackupRun || evs[0].Data["result"] != "skipped" || evs[0].Data["target"] != "disk" {
		t.Fatalf("events %+v", evs)
	}
}

// A path: target outside /run/media and /media must sit on a mounted
// filesystem: with the disk unplugged, its empty mount point is on the root
// filesystem and rsync would fill that instead.
func TestRunSkipsUnmountedPathTarget(t *testing.T) {
	e := newRunEnv(t)
	e.r.Mounted = nil // the real st_dev walk: the temp root is one filesystem
	for _, kind := range []string{"mirror", "snapshot"} {
		tg := e.target(t, config.BackupTarget{Name: "usb-" + kind, Kind: kind, URL: "path:/mnt/usb/laptop", Headless: true})
		if err := os.MkdirAll(e.r.Root.Path("/mnt/usb"), 0o755); err != nil {
			t.Fatal(err)
		}
		res, err := e.r.Run(context.Background(), tg, e.b, false)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != "skipped" || res.Reason != "not mounted" {
			t.Fatalf("%s: %+v", kind, res)
		}
	}
	for _, c := range calls(t, e.bin) {
		if strings.HasPrefix(c, "restic") || strings.HasPrefix(c, "rsync") {
			t.Fatalf("ran: %v", c)
		}
	}
	if e.r.Root.Exists("/mnt/usb/laptop") {
		t.Fatal("destination created on the unmounted mount point")
	}
	// The mount check starts at the destination itself when it exists.
	var asked []string
	e.r.Mounted = func(d string) bool { asked = append(asked, d); return false }
	if err := os.MkdirAll(e.r.Root.Path("/mnt/usb/laptop"), 0o755); err != nil {
		t.Fatal(err)
	}
	tg := e.target(t, config.BackupTarget{Name: "m", Kind: "mirror", URL: "path:/mnt/usb/laptop"})
	if res, _ := e.r.Run(context.Background(), tg, e.b, false); res.Reason != "not mounted" || len(asked) != 1 || asked[0] != "/mnt/usb/laptop" {
		t.Fatalf("%+v asked %v", res, asked)
	}
}

// A path: target outside /mnt, /media and /run/media is a local directory:
// it runs on the root filesystem, but only when it already exists.
func TestRunLocalDirectoryTarget(t *testing.T) {
	e := newRunEnv(t)
	e.r.Mounted = nil // the real st_dev walk: the temp root is one filesystem
	tg := e.target(t, config.BackupTarget{Name: "local", Kind: "mirror", URL: "path:/home/u/backups"})
	if err := os.RemoveAll(e.r.Root.Path("/home/u")); err != nil {
		t.Fatal(err)
	}
	res, err := e.r.Run(context.Background(), tg, e.b, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "skipped" || res.Reason != "missing" {
		t.Fatalf("missing dir: %+v", res)
	}
	if e.r.Root.Exists("/home/u/backups") {
		t.Fatal("the run created the destination")
	}
	if err := os.MkdirAll(e.r.Root.Path("/home/u/backups"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err = e.r.Run(context.Background(), tg, e.b, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status == "skipped" {
		t.Fatalf("existing local dir on the root filesystem skipped: %+v", res)
	}
}

func TestRunSkipsMissingTool(t *testing.T) {
	e := newRunEnv(t)
	e.r.Tools.Restic = ""
	tg := e.target(t, config.BackupTarget{Name: "t", URL: "path:/bk/t", Headless: true})
	res, err := e.r.Run(context.Background(), tg, e.b, false)
	if err != nil || res.Status != "skipped" || res.Reason != "restic not installed" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestRunSkipsLockedKeyringWithoutLookup(t *testing.T) {
	e := newRunEnv(t)
	fr := &execx.FakeRunner{Responses: map[string]execx.Response{
		"gdbus call --session --dest org.freedesktop.secrets --object-path /org/freedesktop/secrets/aliases/default --method org.freedesktop.DBus.Properties.Get org.freedesktop.Secret.Collection Locked": {Out: []byte("(<true>,)\n")},
	}}
	e.r.Exec = fr
	if err := os.MkdirAll(e.r.Root.Path("/bk"), 0o755); err != nil {
		t.Fatal(err)
	}
	tg := e.target(t, config.BackupTarget{Name: "t", URL: "path:/bk/t"})
	res, err := e.r.Run(context.Background(), tg, e.b, false)
	if err != nil || res.Status != "skipped" || res.Reason != "keyring locked" {
		t.Fatalf("%+v %v", res, err)
	}
	for _, c := range fr.Calls {
		if c[0] != "gdbus" {
			t.Fatalf("ran %v", c)
		}
	}
}

func TestRunSkipsOnLowBatteryRunsOnAC(t *testing.T) {
	e := newRunEnv(t)
	if err := os.MkdirAll(e.r.Root.Path("/bk"), 0o755); err != nil {
		t.Fatal(err)
	}
	tg := e.target(t, config.BackupTarget{Name: "m", Kind: "mirror", URL: "path:/bk/m"})
	write := func(p, s string) {
		t.Helper()
		full := e.r.Root.Path(p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(s+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// No battery: runs.
	if res, _ := e.r.Run(context.Background(), tg, e.b, false); res.Status != "ok" {
		t.Fatalf("no battery: %+v", res)
	}
	write("/sys/class/power_supply/BAT0/type", "Battery")
	write("/sys/class/power_supply/BAT0/capacity", "25")
	write("/sys/class/power_supply/AC/type", "Mains")
	write("/sys/class/power_supply/AC/online", "0")
	res, _ := e.r.Run(context.Background(), tg, e.b, false)
	if res.Status != "skipped" || res.Reason != "on battery at 25% (< 30%)" {
		t.Fatalf("battery: %+v", res)
	}
	write("/sys/class/power_supply/AC/online", "1")
	if res, _ := e.r.Run(context.Background(), tg, e.b, false); res.Status != "ok" {
		t.Fatalf("ac: %+v", res)
	}
}

const resticOut = `{"message_type":"status","percent_done":0.5}
{"message_type":"status","percent_done":1}
{"message_type":"summary","files_new":3,"data_added":12345,"snapshot_id":"abcdef0123456789"}
`

func TestRunSnapshotParsesSummary(t *testing.T) {
	e := newRunEnv(t)
	out := filepath.Join(t.TempDir(), "out")
	if err := os.WriteFile(out, []byte(resticOut), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_RESTIC_OUT", out)
	if err := os.MkdirAll(e.r.Root.Path("/bk"), 0o755); err != nil {
		t.Fatal(err)
	}
	tg := e.target(t, config.BackupTarget{Name: "t", URL: "path:/bk/t"})
	res, err := e.r.Run(context.Background(), tg, e.b, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "ok" || res.Bytes != 12345 || res.Snapshot != "abcdef0123456789" {
		t.Fatalf("%+v", res)
	}
	cs := calls(t, e.bin)
	if len(cs) != 3 || !strings.HasPrefix(cs[0], "gdbus call --session") || !strings.HasPrefix(cs[1], "restic backup --one-file-system --exclude-file ") {
		t.Fatalf("calls %q", cs)
	}
	if !strings.Contains(cs[1], " --iexclude-file ") {
		t.Fatalf("no iexclude: %s", cs[1])
	}
	if cs[2] != "restic forget --tag cairn --keep-hourly 24 --keep-daily 7 --keep-weekly 4 --keep-monthly 12" {
		t.Fatalf("forget %q", cs[2])
	}
	modes, _ := os.ReadFile(filepath.Join(e.bin, "modes"))
	if strings.TrimSpace(string(modes)) != "600\n600" {
		t.Fatalf("exclude modes %q", modes)
	}
	excl, _ := os.ReadFile(filepath.Join(e.bin, "excl"))
	for _, w := range []string{"node_modules", "auth.json"} {
		if !strings.Contains(string(excl), w) {
			t.Errorf("excludes lack %s", w)
		}
	}
	// The private dir holding the exclude files is gone.
	if ents := runtimeLeft(e.d.Runtime); len(ents) != 0 {
		t.Fatalf("runtime dir left %v", ents)
	}
	envs, _ := os.ReadFile(filepath.Join(e.bin, "env"))
	if !strings.Contains(string(envs), "RESTIC_PASSWORD_COMMAND=secret-tool lookup service cairn-backup target t") {
		t.Fatalf("env %s", envs)
	}
	evs := e.events(t)
	if len(evs) != 1 || evs[0].Data["result"] != "ok" || evs[0].Data["snapshot"] != "abcdef0123456789" || evs[0].Data["bytes"] != float64(12345) {
		t.Fatalf("events %+v", evs)
	}
}

func TestRunGitIgnorePathsEscaped(t *testing.T) {
	e := newRunEnv(t)
	if err := os.MkdirAll(e.r.Root.Path("/bk"), 0o755); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(e.home, "p")
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	git := "git -C " + repo + " ls-files --others --ignored --exclude-standard --directory -z"
	gdbus := "gdbus call --session --dest org.freedesktop.secrets --object-path /org/freedesktop/secrets/aliases/default --method org.freedesktop.DBus.Properties.Get org.freedesktop.Secret.Collection Locked"
	fr := &execx.FakeRunner{Responses: map[string]execx.Response{
		git:   {Out: []byte("we*ird[1]/\x00plain/\x00")},
		gdbus: {Out: []byte("(<false>,)\n")},
	}}
	e.r.Exec = fr
	tg := e.target(t, config.BackupTarget{Name: "t", URL: "path:/bk/t"})
	on := true
	tg.GitIgnore = &on
	ex, err := e.r.excludeLines(context.Background(), tg, e.b)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(ex.restic, repo+`/we\*ird\[1]`) || !slices.Contains(ex.restic, repo+"/plain") {
		t.Fatalf("restic %q", ex.restic)
	}
	if !slices.Contains(ex.rsync, `/p/we\*ird\[1]`) || !slices.Contains(ex.rsync, "/p/plain") {
		t.Fatalf("rsync %q", ex.rsync)
	}
}

func TestRunMirrorArgv(t *testing.T) {
	e := newRunEnv(t)
	if err := os.MkdirAll(e.r.Root.Path("/bk"), 0o755); err != nil {
		t.Fatal(err)
	}
	tg := e.target(t, config.BackupTarget{Name: "m", Kind: "mirror", URL: "path:/bk/m"})
	res, err := e.r.Run(context.Background(), tg, e.b, false)
	if err != nil || res.Status != "ok" {
		t.Fatalf("%+v %v", res, err)
	}
	cs := calls(t, e.bin)
	if len(cs) != 1 {
		t.Fatalf("calls %q", cs)
	}
	f := strings.Fields(cs[0])
	if len(f) != 8 || f[0] != "rsync" || f[1] != "-a" || f[2] != "--relative" || f[3] != "--partial" ||
		!strings.HasPrefix(f[4], "--exclude-from="+e.d.Runtime+"/") || f[5] != "--" || f[6] != e.home+"/./p" || f[7] != "/bk/m/" {
		t.Fatalf("argv %q", f)
	}
}

func TestRunSFTPReachability(t *testing.T) {
	e := newRunEnv(t)
	tg := e.target(t, config.BackupTarget{Name: "s", Kind: "mirror", URL: "sftp:bk@nas:/srv/m"})
	t.Setenv("FAKE_EXIT", "255")
	t.Setenv("FAKE_STDERR", "ssh: connect to host nas port 22: No route to host")
	res, _ := e.r.Run(context.Background(), tg, e.b, false)
	if res.Status != "skipped" || res.Reason != "unreachable: ssh: connect to host nas port 22: No route to host" {
		t.Fatalf("%+v", res)
	}
	if cs := calls(t, e.bin); len(cs) != 1 || cs[0] != "ssh -o BatchMode=yes -o ConnectTimeout=10 bk@nas true" {
		t.Fatalf("calls %q", cs)
	}
}

func TestRunRESTReachability(t *testing.T) {
	e := newRunEnv(t)
	var got string
	e.r.HTTPHead = func(_ context.Context, u string) error { got = u; return errors.New("connection refused") }
	tg := e.target(t, config.BackupTarget{Name: "r", URL: "rest:https://server:8000/laptop", Headless: true})
	res, _ := e.r.Run(context.Background(), tg, e.b, false)
	if res.Status != "skipped" || res.Reason != "unreachable: connection refused" || got != "https://server:8000/laptop" {
		t.Fatalf("%+v %q", res, got)
	}
}

func TestRunFailureRecordsLastLine(t *testing.T) {
	e := newRunEnv(t)
	if err := os.MkdirAll(e.r.Root.Path("/bk"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_EXIT", "1")
	t.Setenv("FAKE_STDERR", "Fatal: \x1b[31mrepository\x1b[0m does not exist "+strings.Repeat("x", 300))
	tg := e.target(t, config.BackupTarget{Name: "m", Kind: "mirror", URL: "path:/bk/m"})
	res, err := e.r.Run(context.Background(), tg, e.b, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "failed" || !strings.HasPrefix(res.Reason, "Fatal: ") || len(res.Reason) > 200 || strings.Contains(res.Reason, "\x1b") {
		t.Fatalf("%+v", res)
	}
	evs := e.events(t)
	if len(evs) != 1 || evs[0].Data["result"] != "failed" || evs[0].Data["reason"] != res.Reason {
		t.Fatalf("events %+v", evs)
	}
}

func TestEventsCarryNoSecrets(t *testing.T) {
	e := newRunEnv(t)
	const secret = "hunter2-very-secret"
	p := filepath.Join(e.d.Config, "secrets", "backup-t")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(e.r.Root.Path("/bk"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_SECRET_ENV", secret)
	t.Setenv("FAKE_EXIT", "1")
	// restic echoes a url with userinfo and the password file path.
	t.Setenv("FAKE_STDERR", "Fatal: open https://joe:"+secret+"@server/x "+p)
	tg := e.target(t, config.BackupTarget{Name: "t", URL: "path:/bk/t", Headless: true})
	res, err := e.r.Run(context.Background(), tg, e.b, false)
	if err != nil || res.Status != "failed" {
		t.Fatalf("%+v %v", res, err)
	}
	b, err := os.ReadFile(e.log.Path)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{secret, "joe:", "RESTIC_"} {
		if strings.Contains(string(b), bad) {
			t.Errorf("event log carries %q:\n%s", bad, b)
		}
	}
}

func TestRunDryRunRunsNothing(t *testing.T) {
	e := newRunEnv(t)
	if err := os.MkdirAll(e.r.Root.Path("/bk"), 0o755); err != nil {
		t.Fatal(err)
	}
	tg := e.target(t, config.BackupTarget{Name: "t", URL: "path:/bk/t"})
	res, err := e.r.Run(context.Background(), tg, e.b, true)
	if err != nil || res.Status != "ok" {
		t.Fatalf("%+v %v", res, err)
	}
	if len(res.Commands) != 2 || !strings.HasPrefix(res.Commands[0], "restic backup ") || !strings.HasPrefix(res.Commands[1], "restic forget ") {
		t.Fatalf("commands %q", res.Commands)
	}
	for _, c := range res.Commands {
		if strings.Contains(c, "RESTIC_") || strings.Contains(c, "secret-tool") {
			t.Errorf("command shows env: %s", c)
		}
	}
	for _, c := range calls(t, e.bin) {
		if !strings.HasPrefix(c, "gdbus") {
			t.Fatalf("dry run ran %s", c)
		}
	}
	if len(e.events(t)) != 0 {
		t.Fatal("dry run logged")
	}
}

// envRunner wraps OSRunner, as a nice/ionice or logging wrapper would, and
// records the environment additions each command got.
type envRunner struct {
	inner execx.OSRunner
	envs  map[string][][]string
}

func (w *envRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return w.RunEnv(ctx, nil, name, args...)
}

func (w *envRunner) RunEnv(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	if w.envs == nil {
		w.envs = map[string][][]string{}
	}
	w.envs[name] = append(w.envs[name], env)
	return w.inner.RunEnv(ctx, env, name, args...)
}

func TestRunEnvThroughWrappedRunner(t *testing.T) {
	e := newRunEnv(t)
	w := &envRunner{}
	e.r.Exec = w
	if err := os.MkdirAll(e.r.Root.Path("/bk"), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if res, _ := e.r.Run(ctx, e.target(t, config.BackupTarget{Name: "t", URL: "path:/bk/t"}), e.b, false); res.Status != "ok" {
		t.Fatalf("%+v", res)
	}
	if res, _ := e.r.Run(ctx, e.target(t, config.BackupTarget{Name: "m", Kind: "mirror", URL: "sftp:bk@nas:/srv/m"}), e.b, false); res.Status != "ok" {
		t.Fatalf("%+v", res)
	}
	if len(w.envs["restic"]) != 2 {
		t.Fatalf("restic calls %v", w.envs)
	}
	for _, env := range w.envs["restic"] {
		if len(env) != 2 || !strings.HasPrefix(env[0], "RESTIC_REPOSITORY=") || !strings.HasPrefix(env[1], "RESTIC_PASSWORD_COMMAND=") {
			t.Fatalf("restic env %q", env)
		}
	}
	for _, n := range []string{"ssh", "gdbus", "rsync"} {
		if len(w.envs[n]) == 0 {
			t.Fatalf("%s not run", n)
		}
		for _, env := range w.envs[n] {
			if len(env) != 0 {
				t.Errorf("%s got env %q", n, env)
			}
		}
	}
}

func TestRunPartialOnExit3(t *testing.T) {
	e := newRunEnv(t)
	out := filepath.Join(t.TempDir(), "out")
	if err := os.WriteFile(out, []byte(resticOut), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_RESTIC_OUT", out)
	t.Setenv("FAKE_EXIT_BACKUP", "3")
	t.Setenv("FAKE_STDERR", "error: open /h/p/locked: permission denied")
	if err := os.MkdirAll(e.r.Root.Path("/bk"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := e.r.Run(context.Background(), e.target(t, config.BackupTarget{Name: "t", URL: "path:/bk/t"}), e.b, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "partial" || res.Snapshot != "abcdef0123456789" || res.Bytes != 12345 || !strings.Contains(res.Reason, "permission denied") {
		t.Fatalf("%+v", res)
	}
	cs := calls(t, e.bin)
	if !strings.HasPrefix(cs[len(cs)-1], "restic forget ") {
		t.Fatalf("no forget: %q", cs)
	}
	evs := e.events(t)
	if len(evs) != 1 || evs[0].Data["result"] != "partial" || evs[0].Data["level"] != "warn" || evs[0].Data["snapshot"] != "abcdef0123456789" {
		t.Fatalf("events %+v", evs)
	}
}

func TestRunGitIgnoreUnexpressibleKept(t *testing.T) {
	e := newRunEnv(t)
	repo := filepath.Join(e.home, "p")
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	git := "git -C " + repo + " ls-files --others --ignored --exclude-standard --directory -z"
	list := "x\n/home/u\x00cr\rx\x00 lead\x00trail \x00do$llar\x00"
	e.r.Exec = &execx.FakeRunner{Responses: map[string]execx.Response{git: {Out: []byte(list)}}}
	on := true
	base := e.target(t, config.BackupTarget{Name: "t", URL: "path:/bk/t"})
	none, err := e.r.excludeLines(context.Background(), base, e.b)
	if err != nil {
		t.Fatal(err)
	}
	tg := base
	tg.GitIgnore = &on
	ex, err := e.r.excludeLines(context.Background(), tg, e.b)
	if err != nil {
		t.Fatal(err)
	}
	// Absolute paths never start with whitespace, so " lead" is exact.
	if got := ex.restic[len(none.restic):]; !slices.Equal(got, []string{repo + "/ lead"}) {
		t.Fatalf("restic extra %q", got)
	}
	if ex.keptRestic != 4 || ex.keptRsync != 2 {
		t.Fatalf("kept %d %d", ex.keptRestic, ex.keptRsync)
	}
	want := []string{"/p/ lead", "/p/trail ", "/p/do$llar"}
	if got := ex.rsync[len(none.rsync):]; !slices.Equal(got, want) {
		t.Fatalf("rsync extra %q", got)
	}
	for _, l := range append(ex.restic, ex.rsync...) {
		if l == "/home/u" || strings.ContainsAny(l, "\r\n") {
			t.Fatalf("bad line %q", l)
		}
	}
}

func TestRunGitIgnoreKeptCountInResult(t *testing.T) {
	e := newRunEnv(t)
	if err := os.MkdirAll(e.r.Root.Path("/bk"), 0o755); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(e.home, "p")
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The fake git prints FAKE_GIT_OUT.
	t.Setenv("FAKE_GIT_OUT", "a\nb")
	on := true
	tg := e.target(t, config.BackupTarget{Name: "m", Kind: "mirror", URL: "path:/bk/m", GitIgnore: &on})
	res, _ := e.r.Run(context.Background(), tg, e.b, false)
	if res.Status != "ok" || res.Reason != "1 gitignored paths kept (unexpressible)" {
		t.Fatalf("%+v", res)
	}
}

func TestRunRemovesExcludeDirOnFailure(t *testing.T) {
	e := newRunEnv(t)
	if err := os.MkdirAll(e.r.Root.Path("/bk"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_EXIT_BACKUP", "1")
	res, _ := e.r.Run(context.Background(), e.target(t, config.BackupTarget{Name: "t", URL: "path:/bk/t"}), e.b, false)
	if res.Status != "failed" {
		t.Fatalf("%+v", res)
	}
	if !strings.Contains(strings.Join(calls(t, e.bin), "\n"), "--exclude-file") {
		t.Fatal("restic backup not run")
	}
	if ents := runtimeLeft(e.d.Runtime); len(ents) != 0 {
		t.Fatalf("runtime dir left %v", ents)
	}
}

func TestRunOnMountSkipsRecent(t *testing.T) {
	e := newRunEnv(t)
	if err := os.MkdirAll(filepath.Join(e.r.Root.Dir, "bk"), 0o755); err != nil {
		t.Fatal(err)
	}
	tg := e.target(t, config.BackupTarget{Name: "m", Kind: "mirror", URL: "path:/bk/m"})
	last := e.r.Now()
	if err := e.r.Record("m", Result{Status: StatusPartial}); err != nil {
		t.Fatal(err)
	}
	e.r.OnMount = true
	e.r.Now = func() time.Time { return last.Add(30 * time.Minute) }
	res, err := e.r.Run(context.Background(), tg, e.b, false)
	if err != nil || res.Status != StatusSkipped || res.Reason != "recent" || len(calls(t, e.bin)) != 0 {
		t.Fatalf("younger than the interval: %+v %v %q", res, err, calls(t, e.bin))
	}
	e.r.Now = func() time.Time { return last.Add(61 * time.Minute) }
	res, err = e.r.Run(context.Background(), tg, e.b, false)
	if err != nil || res.Status != StatusOK || !slices.ContainsFunc(calls(t, e.bin), func(c string) bool { return strings.HasPrefix(c, "rsync -a") }) {
		t.Fatalf("older than the interval: %+v %v %q", res, err, calls(t, e.bin))
	}
	// Without --on-mount a recent run does not stop the timer's run.
	e.r.OnMount = false
	e.r.Now = func() time.Time { return last.Add(time.Minute) }
	if res, _ := e.r.Run(context.Background(), tg, e.b, false); res.Status != StatusOK {
		t.Fatalf("timer run: %+v", res)
	}
}

func TestJobsSerialisedPerRepository(t *testing.T) {
	e := newRunEnv(t)
	e.r.KeyringLocked = func(context.Context) (bool, error) { return false, nil }
	e.r.Config = e.b
	if err := os.MkdirAll(filepath.Join(e.r.Root.Dir, "bk"), 0o755); err != nil {
		t.Fatal(err)
	}
	a := e.target(t, config.BackupTarget{Name: "a", Kind: "mirror", URL: "path:/bk/same"})
	b := e.target(t, config.BackupTarget{Name: "b", Kind: "mirror", URL: "path:/bk/same"})
	other := e.target(t, config.BackupTarget{Name: "o", Kind: "mirror", URL: "path:/bk/other"})
	unlock, busy, err := e.r.lock(a)
	if err != nil || busy {
		t.Fatalf("first lock: %v %v", busy, err)
	}
	res, err := e.r.Run(context.Background(), b, e.b, false)
	if err != nil || res.Status != StatusSkipped || res.Reason != "busy" || len(calls(t, e.bin)) != 0 {
		t.Fatalf("run while locked: %+v %v %q", res, err, calls(t, e.bin))
	}
	vres, err := e.r.Verify(context.Background(), b, &VerifyState{}, false, nil)
	if err != nil || vres.Status != StatusSkipped || vres.Reason != "busy" {
		t.Fatalf("verify while locked: %+v %v", vres, err)
	}
	// A dry run does not take the lock.
	if res, _ := e.r.Run(context.Background(), b, e.b, true); res.Reason == "busy" {
		t.Fatal("dry run waited for the lock")
	}
	if res, _ := e.r.Run(context.Background(), other, e.b, false); res.Status != StatusOK {
		t.Fatalf("other repository: %+v", res)
	}
	unlock()
	if res, _ := e.r.Run(context.Background(), b, e.b, false); res.Status != StatusOK {
		t.Fatalf("after unlock: %+v", res)
	}
	var busyEvents int
	for _, ev := range e.events(t) {
		if ev.Data["reason"] == "busy" && ev.Data["result"] == StatusSkipped {
			busyEvents++
		}
	}
	if busyEvents != 2 {
		t.Fatalf("%d busy events", busyEvents)
	}
}

// runtimeLeft lists the runtime dir without the job lock files, which stay.
func runtimeLeft(dir string) []string {
	ents, _ := os.ReadDir(dir)
	var out []string
	for _, e := range ents {
		if e.Name() != "backup-locks" {
			out = append(out, e.Name())
		}
	}
	return out
}
