package backup

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/events"
)

var docNow = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

const day = 24 * time.Hour

func runEvent(name, result, reason string, at time.Time) events.Event {
	return events.Event{TS: at, Kind: events.KindBackupRun, Data: map[string]any{"target": name, "result": result, "reason": reason}}
}

func verifyEvent(name, step, result string, at time.Time) events.Event {
	return events.Event{TS: at, Kind: events.KindBackupVerify, Data: map[string]any{"target": name, "step": step, "result": result, "reason": ""}}
}

func docTarget(t *testing.T, name, kind, url string) Target {
	t.Helper()
	tg, err := Resolve(config.BackupTarget{Name: name, Kind: kind, URL: url}, config.Backup{}, "/home/u", "u", nil)
	if err != nil {
		t.Fatal(err)
	}
	return tg
}

func rows(t *testing.T, b config.Backup, tgs []Target, env CheckEnv) map[string]doctor.Result {
	t.Helper()
	env.Now = func() time.Time { return docNow }
	out := map[string]doctor.Result{}
	for _, c := range Checks(b, tgs, env) {
		r := c.Run(context.Background())
		if r.ID != c.ID() {
			t.Fatalf("id %q != %q", r.ID, c.ID())
		}
		out[r.ID] = r
	}
	return out
}

var haveAll = Tools{Restic: "/x/restic", Rsync: "/x/rsync", SSH: "/x/ssh", SecretTool: "/x/secret-tool", Gdbus: "/x/gdbus"}

func TestDoctorWarnsOnlyAfterMaxAge(t *testing.T) {
	tg := docTarget(t, "usb", "mirror", "path:/run/media/u/usb")
	for _, c := range []struct {
		lastOK time.Duration
		want   doctor.Status
	}{{2 * day, doctor.OK}, {4 * day, doctor.Warn}} {
		evs := []events.Event{runEvent("usb", StatusOK, "", docNow.Add(-c.lastOK))}
		for h := c.lastOK - time.Hour; h > 0; h -= time.Hour {
			evs = append(evs, runEvent("usb", StatusSkipped, "unreachable: /run/media/u/usb is not there (disk not mounted?)", docNow.Add(-h)))
		}
		r := rows(t, config.Backup{}, []Target{tg}, CheckEnv{Tools: haveAll, Events: evs})["host.backup.target.usb"]
		if r.Status != c.want || !strings.Contains(r.Evidence, "skipped: unreachable") {
			t.Errorf("last ok %s ago: %+v", c.lastOK, r)
		}
		if c.want == doctor.Warn && (r.Fix == "" || !strings.Contains(r.Evidence, "max_age")) {
			t.Errorf("warn without fix or max_age: %+v", r)
		}
	}
	r := rows(t, config.Backup{}, []Target{tg}, CheckEnv{Tools: haveAll})["host.backup.target.usb"]
	if r.Status != doctor.Warn || !strings.Contains(r.Evidence, "never") {
		t.Errorf("never backed up: %+v", r)
	}
}

func TestDoctorTargetShowsSizeAndPartial(t *testing.T) {
	tg := docTarget(t, "server", "", "sftp:backup@server:/srv/r")
	evs := []events.Event{runEvent("server", StatusPartial, "some files could not be read", docNow.Add(-time.Hour))}
	st := VerifyState{RepoSize: map[string]int64{"server": 3 << 30}}
	r := rows(t, config.Backup{}, []Target{tg}, CheckEnv{Tools: haveAll, Events: evs, State: st})["host.backup.target.server"]
	if r.Status != doctor.OK || !strings.Contains(r.Evidence, "partial") || !strings.Contains(r.Evidence, "3.0 GiB") {
		t.Fatalf("%+v", r)
	}
}

func TestDoctorToolMissingCrit(t *testing.T) {
	tg := docTarget(t, "server", "", "sftp:backup@server:/srv/r")
	tools := haveAll
	tools.Restic = ""
	for pm, fix := range map[string]string{"pacman": "sudo pacman -S restic", "apt": "sudo apt install restic", "dnf": "sudo dnf install restic"} {
		r := rows(t, config.Backup{}, []Target{tg}, CheckEnv{Tools: tools, PkgManager: pm})["host.backup.tool"]
		if r.Status != doctor.Crit || r.Evidence != "restic not installed; target server cannot run" || r.Fix != fix {
			t.Errorf("%s: %+v", pm, r)
		}
	}
	r := rows(t, config.Backup{}, []Target{tg}, CheckEnv{Tools: haveAll, PkgManager: "pacman"})["host.backup.tool"]
	if r.Status != doctor.OK {
		t.Errorf("all present: %+v", r)
	}
	got := rows(t, config.Backup{}, nil, CheckEnv{Tools: tools})
	r = got["host.backup.tool"]
	if r.Status != doctor.Skip || r.Evidence != "no backup target configured" || r.Fix != "cairn host backup init <name>" {
		t.Errorf("no targets: %+v", r)
	}
	if len(got) != 1 {
		t.Errorf("no targets: rows %v", got)
	}
}

func TestDoctorVerifyFailedCrit(t *testing.T) {
	snap := docTarget(t, "server", "", "sftp:backup@server:/srv/r")
	mirror := docTarget(t, "m", "mirror", "path:/srv/m")
	st := VerifyState{
		LastCheck:  map[string]time.Time{"server": docNow.Add(-2 * day)},
		LastSample: map[string]time.Time{"server": docNow.Add(-10 * day), "m": docNow.Add(-10 * day)},
	}
	ok := []events.Event{verifyEvent("server", StepCheck, StatusOK, docNow.Add(-2*day))}
	r := rows(t, config.Backup{}, []Target{snap, mirror}, CheckEnv{Tools: haveAll, State: st, Events: ok})["host.backup.verify"]
	if r.Status != doctor.OK || !strings.Contains(r.Evidence, "server") {
		t.Fatalf("fresh: %+v", r)
	}
	failed := append(ok, verifyEvent("server", StepSample, StatusFailed, docNow.Add(-day)))
	r = rows(t, config.Backup{}, []Target{snap, mirror}, CheckEnv{Tools: haveAll, State: st, Events: failed})["host.backup.verify"]
	if r.Status != doctor.Crit || !strings.Contains(r.Evidence, "server") || r.Fix == "" {
		t.Fatalf("failed: %+v", r)
	}
	// A later success clears it.
	fixed := append(failed, verifyEvent("server", StepSample, StatusOK, docNow.Add(-time.Hour)))
	if r := rows(t, config.Backup{}, []Target{snap, mirror}, CheckEnv{Tools: haveAll, State: st, Events: fixed})["host.backup.verify"]; r.Status != doctor.OK {
		t.Fatalf("fixed: %+v", r)
	}
	old := VerifyState{
		LastCheck:  map[string]time.Time{"server": docNow.Add(-15 * day)},
		LastSample: map[string]time.Time{"server": docNow.Add(-10 * day), "m": docNow.Add(-10 * day)},
	}
	if r := rows(t, config.Backup{}, []Target{snap, mirror}, CheckEnv{Tools: haveAll, State: old})["host.backup.verify"]; r.Status != doctor.Warn {
		t.Fatalf("check 15 days old: %+v", r)
	}
	old.LastCheck["server"] = docNow.Add(-day)
	old.LastSample["m"] = docNow.Add(-46 * day)
	if r := rows(t, config.Backup{}, []Target{snap, mirror}, CheckEnv{Tools: haveAll, State: old})["host.backup.verify"]; r.Status != doctor.Warn || !strings.Contains(r.Evidence, "m") {
		t.Fatalf("sample 46 days old: %+v", r)
	}
}

func TestDoctorLargeFilesReport(t *testing.T) {
	tg := docTarget(t, "server", "", "sftp:backup@server:/srv/r")
	st := VerifyState{Large: []LargeFile{{"/home/u/p/disk.img", 5 << 30}}}
	b := config.Backup{LargeFile: config.Size{Bytes: 1 << 30}}
	r := rows(t, b, []Target{tg}, CheckEnv{Tools: haveAll, State: st})["host.backup.large"]
	if r.Status != doctor.OK || !strings.Contains(r.Evidence, "/home/u/p/disk.img") || !strings.Contains(r.Evidence, "5.0 GiB") {
		t.Fatalf("%+v", r)
	}
	if r := rows(t, b, []Target{tg}, CheckEnv{Tools: haveAll})["host.backup.large"]; r.Status != doctor.OK || !strings.Contains(r.Evidence, "1G") {
		t.Fatalf("none: %+v", r)
	}
}

func TestDoctorVerifyFailedNotClearedBySkip(t *testing.T) {
	snap := docTarget(t, "server", "", "sftp:backup@server:/srv/r")
	st := VerifyState{
		LastCheck:  map[string]time.Time{"server": docNow.Add(-8 * day)},
		LastSample: map[string]time.Time{"server": docNow.Add(-10 * day)},
	}
	evs := []events.Event{
		verifyEvent("server", StepCheck, StatusFailed, docNow.Add(-2*day)),
		verifyEvent("server", StepCheck, StatusSkipped, docNow.Add(-day)),
	}
	r := rows(t, config.Backup{}, []Target{snap}, CheckEnv{Tools: haveAll, State: st, Events: evs})["host.backup.verify"]
	if r.Status != doctor.Crit || !strings.Contains(r.Evidence, "check failed") {
		t.Fatalf("failed then skipped: %+v", r)
	}
	// A success of the other step does not clear it either.
	evs = append(evs, verifyEvent("server", StepSample, StatusOK, docNow.Add(-time.Hour)))
	if r := rows(t, config.Backup{}, []Target{snap}, CheckEnv{Tools: haveAll, State: st, Events: evs})["host.backup.verify"]; r.Status != doctor.Crit {
		t.Fatalf("sample ok: %+v", r)
	}
	evs = append(evs, verifyEvent("server", StepCheck, StatusOK, docNow.Add(-time.Minute)))
	if r := rows(t, config.Backup{}, []Target{snap}, CheckEnv{Tools: haveAll, State: st, Events: evs})["host.backup.verify"]; r.Status != doctor.OK {
		t.Fatalf("check ok after: %+v", r)
	}
}
