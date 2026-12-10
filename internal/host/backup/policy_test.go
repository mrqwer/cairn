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
		"cairn-backup-server.service":         hdr + "[Unit]\nDescription=cairn: back up to server\n\n[Service]\nType=oneshot\nExecStart=/usr/bin/cairn host backup run server --run\nNice=19\nIOSchedulingClass=idle\nCPUSchedulingPolicy=idle\nTimeoutStartSec=6h\n",
		"cairn-backup-server.timer":           hdr + "[Unit]\nDescription=cairn: scheduled backup to server\n\n[Timer]\nOnCalendar=hourly\nPersistent=true\nRandomizedDelaySec=5min\nOnStartupSec=5min\n\n[Install]\nWantedBy=timers.target\n",
		"cairn-backup-usb-disk.service":       hdr + "[Unit]\nDescription=cairn: back up to usb-disk\n\n[Service]\nType=oneshot\nExecStart=/usr/bin/cairn host backup run usb-disk --run\nNice=19\nIOSchedulingClass=idle\nCPUSchedulingPolicy=idle\nTimeoutStartSec=6h\n",
		"cairn-backup-usb-disk.timer":         hdr + "[Unit]\nDescription=cairn: scheduled backup to usb-disk\n\n[Timer]\nOnCalendar=0/6:00\nPersistent=true\nRandomizedDelaySec=5min\nOnStartupSec=5min\n\n[Install]\nWantedBy=timers.target\n",
		"cairn-backup-usb-disk-mount.service": hdr + "[Unit]\nDescription=cairn: back up to usb-disk when its disk is mounted\nAfter=run-media-u-backup.mount\n\n[Service]\nType=oneshot\nExecStart=/usr/bin/cairn host backup run usb-disk --run --on-mount\nNice=19\nIOSchedulingClass=idle\nCPUSchedulingPolicy=idle\nTimeoutStartSec=6h\n\n[Install]\nWantedBy=run-media-u-backup.mount\n",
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
	wantEnables := "cairn-backup-server.timer cairn-backup-usb-disk.timer cairn-backup-usb-disk-mount.service cairn-backup-verify.timer"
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
			if strings.HasSuffix(a.Path, "-mount.service") || strings.HasSuffix(a.Unit, "-mount.service") || strings.HasSuffix(a.Unit, ".path") {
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
		if strings.HasSuffix(a.Path, "cairn-backup-a_b-9-mount.service") && !strings.Contains(string(a.Content), `WantedBy=media-x\x20\x25n.mount media-x\x20\x25n-bk.mount`+"\n") {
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
