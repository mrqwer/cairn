package backup

import (
	"path"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/config"
	"github.com/mrqwer/cairn/internal/inventory"
	"github.com/mrqwer/cairn/internal/plan"
)

const unitDir = "/home/u/.config/systemd/user"

// exampleTargets are the §10 example targets.
func exampleTargets(t *testing.T) []Target {
	t.Helper()
	b := config.Backup{}
	var out []Target
	for _, bt := range []config.BackupTarget{
		{Name: "server", Kind: "snapshot", URL: "sftp:backup@server:/srv/restic/laptop"},
		{Name: "usb-disk", Kind: "mirror", URL: "path:/run/media/$USER/backup/laptop", Roots: []string{"~/projects", "~/DevLog"}, Interval: config.Duration{Duration: 6 * time.Hour}},
	} {
		tg, err := Resolve(bt, b, "/home/u", "u", []string{"/home/u/projects"})
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, tg)
	}
	return out
}

func TestBackupUnitsPerTarget(t *testing.T) {
	acts := Actions(config.Backup{}, exampleTargets(t), "/usr/bin/cairn", unitDir)
	files := map[string]string{}
	var enables []string
	for _, a := range acts {
		if a.Policy != Policy {
			t.Errorf("%+v: policy %q", a, a.Policy)
		}
		switch a.Kind {
		case plan.WriteFile:
			if a.Class != inventory.DropIn || a.Mode != 0o644 || path.Dir(a.Path) != unitDir {
				t.Errorf("file %+v", a)
			}
			files[path.Base(a.Path)] = string(a.Content)
		case plan.EnableUnit:
			enables = append(enables, a.Unit)
		default:
			t.Errorf("unexpected %+v", a)
		}
	}
	hdr := "# Managed by cairn host (backup). Do not edit; run \"cairn host ...\"\n"
	want := map[string]string{
		"cairn-backup-t-server.service":         hdr + "[Unit]\nDescription=cairn: back up to server\n\n[Service]\nType=oneshot\nExecStart=/usr/bin/cairn host backup run server --run\nNice=19\nIOSchedulingClass=idle\nCPUSchedulingPolicy=idle\nTimeoutStartSec=6h\n",
		"cairn-backup-t-server.timer":           hdr + "[Unit]\nDescription=cairn: scheduled backup to server\n\n[Timer]\nOnCalendar=hourly\nPersistent=true\nRandomizedDelaySec=5min\nOnStartupSec=5min\n\n[Install]\nWantedBy=timers.target\n",
		"cairn-backup-t-usb-disk.service":       hdr + "[Unit]\nDescription=cairn: back up to usb-disk\n\n[Service]\nType=oneshot\nExecStart=/usr/bin/cairn host backup run usb-disk --run\nNice=19\nIOSchedulingClass=idle\nCPUSchedulingPolicy=idle\nTimeoutStartSec=6h\n",
		"cairn-backup-t-usb-disk.timer":         hdr + "[Unit]\nDescription=cairn: scheduled backup to usb-disk\n\n[Timer]\nOnCalendar=0/6:00\nPersistent=true\nRandomizedDelaySec=5min\nOnStartupSec=5min\n\n[Install]\nWantedBy=timers.target\n",
		"cairn-backup-m-usb-disk.service": hdr + "[Unit]\nDescription=cairn: back up to usb-disk when its disk is mounted\nAfter=run-media-u-backup.mount\n\n[Service]\nType=oneshot\nExecStart=/usr/bin/cairn host backup run usb-disk --run --on-mount\nNice=19\nIOSchedulingClass=idle\nCPUSchedulingPolicy=idle\nTimeoutStartSec=6h\n\n[Install]\nWantedBy=run-media-u-backup.mount\n",
		"cairn-backup-verify.service":         hdr + "[Unit]\nDescription=cairn: verify backups (weekly check, monthly sample)\n\n[Service]\nType=oneshot\nExecStart=/usr/bin/cairn host backup verify --due --run\nNice=19\nIOSchedulingClass=idle\nCPUSchedulingPolicy=idle\nTimeoutStartSec=6h\n",
		"cairn-backup-verify.timer":           hdr + "[Unit]\nDescription=cairn: daily backup verification check\n\n[Timer]\nOnCalendar=daily\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n",
	}
	if len(files) != len(want) {
		t.Errorf("files %v", keys(files))
	}
	for name, body := range want {
		if files[name] != body {
			t.Errorf("%s:\n got %q\nwant %q", name, files[name], body)
		}
	}
	wantEnables := "cairn-backup-t-server.timer cairn-backup-t-usb-disk.timer cairn-backup-m-usb-disk.service cairn-backup-verify.timer"
	if got := strings.Join(enables, " "); got != wantEnables {
		t.Errorf("enables %q", got)
	}
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestNoTargetsNoUnits(t *testing.T) {
	if acts := Actions(config.Backup{}, nil, "/usr/bin/cairn", unitDir); len(acts) != 0 {
		t.Fatalf("%+v", acts)
	}
}

func TestMountTriggerOnlyForRemovableDisks(t *testing.T) {
	for _, c := range []struct {
		url  string
		want bool
	}{
		{"path:/media/disk/bk", true},
		{"path:/run/media/u/disk", true},
		{"path:/run/media/u", false},
		{"path:/srv/backup", false},
		{"path:/run/mediax/disk", false},
		{"rest:https://h/", false},
	} {
		tg, err := Resolve(config.BackupTarget{Name: "t", URL: c.url}, config.Backup{}, "/home/u", "u", nil)
		if err != nil {
			t.Fatal(err)
		}
		got := false
		for _, a := range Actions(config.Backup{}, []Target{tg}, "/usr/bin/cairn", unitDir) {
			if strings.Contains(a.Path, "cairn-backup-m-") || strings.HasPrefix(a.Unit, "cairn-backup-m-") || strings.HasSuffix(a.Unit, ".path") {
				got = true
			}
		}
		if got != c.want {
			t.Errorf("%s: mount trigger %v", c.url, got)
		}
	}
}

func TestBackupUnitNamesPassAllowlist(t *testing.T) {
	tg, err := Resolve(config.BackupTarget{Name: "a_b-9", URL: "path:/media/x %n/bk"}, config.Backup{}, "/home/u", "u", nil)
	if err != nil {
		t.Fatal(err)
	}
	acts := Actions(config.Backup{}, append(exampleTargets(t), tg), "/usr/bin/cairn", unitDir)
	n := 0
	for _, a := range acts {
		if err := plan.CheckUserAction(a); err != nil {
			t.Errorf("%+v: %v", a, err)
		}
		if a.Kind == plan.EnableUnit {
			n++
		}
		if strings.HasSuffix(a.Path, "cairn-backup-m-a_b-9.service") && !strings.Contains(string(a.Content), `WantedBy=media-x\x20\x25n.mount media-x\x20\x25n-bk.mount`+"\n") {
			t.Errorf("mount units not escaped:\n%s", a.Content)
		}
	}
	if n != 6 {
		t.Fatalf("%d enables", n)
	}
}

func TestEscapePath(t *testing.T) {
	// Expected values are systemd-escape --path output.
	for in, want := range map[string]string{
		"/":                   "-",
		"//run//media/u/":     "run-media-u",
		"/run/media/u/backup": "run-media-u-backup",
		"/media/my-disk":      `media-my\x2ddisk`,
		"/media/x y":          `media-x\x20y`,
		"/media/.hidden":      "media-.hidden",
		"/.x":                 `\x2ex`,
		"/média/a:b_c.d":      `m\xc3\xa9dia-a:b_c.d`,
		`/a\b%`:               `a\x5cb\x25`,
	} {
		if got := EscapePath(in); got != want {
			t.Errorf("EscapePath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMountPoints(t *testing.T) {
	for dest, want := range map[string]string{
		"/run/media/u/backup/laptop": "/run/media/u/backup",
		"/run/media/u/backup":        "/run/media/u/backup",
		"/media/disk":                "/media/disk",
		"/media/u/disk/bk":           "/media/u /media/u/disk",
	} {
		if got := strings.Join(MountPoints(dest), " "); got != want {
			t.Errorf("%s: %q, want %q", dest, got, want)
		}
	}
}

func TestUnitNamesNeverCollide(t *testing.T) {
	var tgs []Target
	for name, url := range map[string]string{
		"verify": "path:/srv/v", "tool": "path:/srv/t", "large": "path:/srv/l",
		"x": "path:/run/media/u/x", "x-mount": "path:/run/media/u/y", "m-x": "path:/run/media/u/z", "t-x": "path:/srv/tx",
	} {
		tg, err := Resolve(config.BackupTarget{Name: name, URL: url}, config.Backup{}, "/home/u", "u", nil)
		if err != nil {
			t.Fatal(err)
		}
		tgs = append(tgs, tg)
	}
	seen := map[string]bool{}
	for _, a := range Actions(config.Backup{}, tgs, "/usr/bin/cairn", unitDir) {
		k := a.Path + a.Unit
		if seen[k] {
			t.Errorf("%s emitted twice", k)
		}
		seen[k] = true
		if strings.HasSuffix(a.Path, "/cairn-backup-verify.service") && !strings.Contains(string(a.Content), "host backup verify --due --run") {
			t.Errorf("verify unit overwritten:\n%s", a.Content)
		}
	}
	ids := map[string]bool{}
	for _, c := range Checks(config.Backup{}, tgs, CheckEnv{}) {
		if ids[c.ID()] {
			t.Errorf("doctor row %s twice", c.ID())
		}
		ids[c.ID()] = true
	}
	if !ids["host.backup.target.verify"] || !ids["host.backup.verify"] {
		t.Errorf("ids %v", ids)
	}
}
