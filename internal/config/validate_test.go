package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/fsx"
)

func loadUser(t *testing.T, body string) *config.Config {
	t.Helper()
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/home/u/.config/cairn/cairn.toml", body)
	cfg, _, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func keys(errs []config.FieldError) map[string]bool {
	m := map[string]bool{}
	for _, e := range errs {
		m[e.Key] = true
	}
	return m
}

func TestValidate(t *testing.T) {
	cfg := loadUser(t, `[host.sleep]
lid = "sleep"
hibernate_after = "30s"
[host.sleep.hibernation_swap]
path = "swap/file"
`)
	got := keys(cfg.Validate())
	for _, k := range []string{"host.sleep.lid", "host.sleep.hibernate_after", "host.sleep.hibernation_swap.path"} {
		if !got[k] {
			t.Errorf("missing FieldError for %s (got %v)", k, got)
		}
	}
	if len(got) != 3 {
		t.Errorf("unexpected extra errors: %v", got)
	}
}

func TestValidateOtherFields(t *testing.T) {
	cfg := loadUser(t, `[host.sleep]
lid_ac = "nap"
critical_battery = "suspend"
idle_battery = "poweroff"
hibernate_after = "25h"
[host.gpu.nvidia]
temporary_file_path = "tmp"
`)
	got := keys(cfg.Validate())
	for _, k := range []string{"host.sleep.lid_ac", "host.sleep.critical_battery", "host.sleep.idle_battery",
		"host.sleep.hibernate_after", "host.gpu.nvidia.temporary_file_path"} {
		if !got[k] {
			t.Errorf("missing FieldError for %s", k)
		}
	}
}

func TestValidateBounds(t *testing.T) {
	for _, in := range []string{"1min", "24h"} {
		cfg := loadUser(t, "[host.sleep]\nhibernate_after = \""+in+"\"\n")
		if errs := cfg.Validate(); len(errs) != 0 {
			t.Errorf("%s rejected: %v", in, errs)
		}
	}
}

func TestValidatePathHygiene(t *testing.T) {
	for _, p := range []string{"/home/x\n/etc", "/home/../etc/x", "/home//x", "/home/x/", "/home/x\x7f", "/home/\tx"} {
		var cfg config.Config
		cfg.Host.Sleep.Lid, cfg.Host.Sleep.LidAC = "suspend", "suspend"
		cfg.Host.Sleep.CriticalBattery, cfg.Host.Sleep.IdleBattery = "hibernate", "hibernate"
		cfg.Host.Sleep.HibernateAfter, _ = config.ParseDuration("15min")
		cfg.Host.GPU.Nvidia.TemporaryFilePath = p
		cfg.Host.Sleep.HibernationSwap.Path = p
		got := keys(cfg.ValidateHost())
		if !got["host.gpu.nvidia.temporary_file_path"] || !got["host.sleep.hibernation_swap.path"] || len(got) != 2 {
			t.Errorf("%q: errors %v", p, got)
		}
	}
}

func TestValidateTemporaryPathWhitespace(t *testing.T) {
	var cfg config.Config
	cfg.Host.Sleep.Lid, cfg.Host.Sleep.LidAC = "suspend", "suspend"
	cfg.Host.Sleep.CriticalBattery, cfg.Host.Sleep.IdleBattery = "hibernate", "hibernate"
	cfg.Host.Sleep.HibernateAfter, _ = config.ParseDuration("15min")
	cfg.Host.GPU.Nvidia.TemporaryFilePath = "/home/my dumps"
	if got := keys(cfg.ValidateHost()); !got["host.gpu.nvidia.temporary_file_path"] || len(got) != 1 {
		t.Fatalf("errors %v", got)
	}
}

func TestValidateHygiene(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	tests := []struct {
		name string
		toml string
		key  string
		not  string // text that must not appear in the message
	}{
		{"warn>=critical", "[host.disk.watch]\nwarn = \"95%\"\n", "host.disk.watch.warn", ""},
		{"watch interval", "[host.disk.watch]\ninterval = \"7min\"\n", "host.disk.watch.interval", ""},
		{"wip interval", "[host.wip]\ninterval = \"3min\"\n", "host.wip.interval", ""},
		{"cache home", "[[host.disk.cache]]\nname=\"x\"\npath=\"~\"\nmax=\"1G\"\n", "host.disk.cache", ""},
		{"cache root", "[[host.disk.cache]]\nname=\"x\"\npath=\"/\"\nmax=\"1G\"\n", "host.disk.cache", ""},
		{"cache config", "[[host.disk.cache]]\nname=\"x\"\npath=\"~/.config\"\nmax=\"1G\"\n", "host.disk.cache", ""},
		{"cache data", "[[host.disk.cache]]\nname=\"x\"\npath=\"~/.local/share\"\nmax=\"1G\"\n", "host.disk.cache", ""},
		{"cache ssh", "[[host.disk.cache]]\nname=\"x\"\npath=\"~/.ssh/x\"\nmax=\"1G\"\n", "host.disk.cache", ""},
		{"cache secrets", "[[host.disk.cache]]\nname=\"x\"\npath=\"~/.config/cairn/secrets\"\nmax=\"1G\"\n", "host.disk.cache", ""},
		{"cache relative", "[[host.disk.cache]]\nname=\"x\"\npath=\"cache\"\nmax=\"1G\"\n", "host.disk.cache", ""},
		{"cache unclean", "[[host.disk.cache]]\nname=\"x\"\npath=\"~/a/../b\"\nmax=\"1G\"\n", "host.disk.cache", ""},
		{"tmp gnupg", "[[host.disk.tmp]]\npath=\"~/.gnupg\"\nage=\"1d\"\n", "host.disk.tmp", ""},
		{"tmp projects", "[[host.disk.tmp]]\npath=\"~/projects\"\nage=\"1d\"\n", "host.disk.tmp", ""},
		{"tmp in projects", "[[host.disk.tmp]]\npath=\"~/projects/app/tmp\"\nage=\"1d\"\n", "host.disk.tmp", ""},
		{"tmp state", "[[host.disk.tmp]]\npath=\"~/.local/state\"\nage=\"1d\"\n", "host.disk.tmp", ""},
		{"tmp in state", "[[host.disk.tmp]]\npath=\"~/.local/state/nvim\"\nage=\"1d\"\n", "host.disk.tmp", ""},
		{"tmp data", "[[host.disk.tmp]]\npath=\"~/.local/share/app\"\nage=\"1d\"\n", "host.disk.tmp", ""},
		{"tmp cache home", "[[host.disk.tmp]]\npath=\"~/.cache\"\nage=\"1d\"\n", "host.disk.tmp", ""},
		{"tmp outside home", "[[host.disk.tmp]]\npath=\"/var/tmp\"\nage=\"1d\"\n", "host.disk.tmp", ""},
		{"dup target", "[[host.backup.target]]\nname=\"a\"\nurl=\"path:/x\"\n[[host.backup.target]]\nname=\"a\"\nurl=\"path:/y\"\n", "host.backup.target", ""},
		{"bad name", "[[host.backup.target]]\nname=\"A b\"\nurl=\"path:/x\"\n", "host.backup.target", ""},
		{"reserved verify", "[[host.backup.target]]\nname=\"verify\"\nurl=\"path:/x\"\n", "host.backup.target", ""},
		{"reserved tool", "[[host.backup.target]]\nname=\"tool\"\nurl=\"path:/x\"\n", "host.backup.target", ""},
		{"reserved large", "[[host.backup.target]]\nname=\"large\"\nurl=\"path:/x\"\n", "host.backup.target", ""},
		{"bad kind", "[[host.backup.target]]\nname=\"a\"\nkind=\"clone\"\nurl=\"path:/x\"\n", "host.backup.target", ""},
		{"mirror s3", "[[host.backup.target]]\nname=\"a\"\nkind=\"mirror\"\nurl=\"s3:host/bucket\"\n", "host.backup.target", ""},
		{"rest password", "[[host.backup.target]]\nname=\"a\"\nurl=\"rest:https://u:p@h/\"\n", "host.backup.target", "u:p"},
		{"sftp password", "[[host.backup.target]]\nname=\"a\"\nurl=\"sftp:u:p@h:/x\"\n", "host.backup.target", "u:p"},
		{"sftp url password", "[[host.backup.target]]\nname=\"a\"\nurl=\"sftp://u:p@h/x\"\n", "host.backup.target", "u:p"},
		{"s3 password", "[[host.backup.target]]\nname=\"a\"\nurl=\"s3://k:sec@h/b\"\n", "host.backup.target", "sec"},
		{"rclone password", "[[host.backup.target]]\nname=\"a\"\nurl=\"rclone:u:p@h\"\n", "host.backup.target", "u:p"},
		{"rest token", "[[host.backup.target]]\nname=\"a\"\nurl=\"rest:https://TOKEN@h/\"\n", "host.backup.target", "TOKEN"},
		{"s3 user", "[[host.backup.target]]\nname=\"a\"\nurl=\"s3://k@h/b\"\n", "host.backup.target", ""},
		{"ftp scheme", "[[host.backup.target]]\nname=\"a\"\nurl=\"ftp:h/x\"\n", "host.backup.target", ""},
		{"control char", "[[host.backup.target]]\nname=\"a\"\nurl=\"path:/x\\ny\"\n", "host.backup.target", ""},
		{"target interval", "[[host.backup.target]]\nname=\"a\"\nurl=\"path:/x\"\ninterval=\"5h\"\n", "host.backup.target", ""},
		{"battery", "[host.backup]\nmin_battery = 101\n", "host.backup.min_battery", ""},
		{"keep", "[host.backup.keep]\ndaily = -1\n", "host.backup.keep.daily", ""},
		{"max_repos", "[host.wip]\nmax_repos = 0\n", "host.wip.max_repos", ""},
		{"max_repos high", "[host.wip]\nmax_repos = 501\n", "host.wip.max_repos", ""},
		{"notify url scheme", "[notify]\nurl = \"ftp://h/topicSECRET\"\n", "notify.url", "topicSECRET"},
		{"notify url bare", "[notify]\nurl = \"ntfy.sh/topicSECRET\"\n", "notify.url", "topicSECRET"},
		{"notify url plain http", "[notify]\nurl = \"http://ntfy.sh/topicSECRET\"\n", "notify.url", "topicSECRET"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			errs := loadUser(t, tc.toml).Validate()
			if len(errs) == 0 {
				t.Fatal("accepted")
			}
			if tc.key != "" && !keys(errs)[tc.key] {
				t.Errorf("no error for %s: %v", tc.key, errs)
			}
			for _, e := range errs {
				if tc.not != "" && strings.Contains(e.Error(), tc.not) {
					t.Errorf("message leaks %q: %v", tc.not, e)
				}
			}
		})
	}
}

func TestValidateHygieneAccepts(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := loadUser(t, `[[host.disk.tmp]]
path = "~/tmp/scratch"
age = "7d"
[[host.disk.cache]]
name = "abs"
path = "~/.cache/mine"
max = "1G"
[[host.backup.target]]
name = "a1"
url = "sftp:backup@server:/srv/r"
[[host.backup.target]]
name = "b_2-x"
kind = "mirror"
url = "path:/mnt/b"
interval = "24h"
[[host.backup.target]]
name = "s3"
url = "rest:https://h/repo"
[[host.backup.target]]
name = "rc"
kind = "snapshot"
url = "rclone:remote:path"
`)
	if errs := cfg.Validate(); len(errs) != 0 {
		t.Fatalf("refused: %v", errs)
	}
}

func TestTargetNormalized(t *testing.T) {
	yes, no := true, false
	b := config.Backup{Roots: []string{"~/p"}, GitIgnore: true}
	got := config.BackupTarget{Name: "a", URL: "path:/x"}.Normalized(b)
	if got.Kind != "snapshot" || got.Interval.Duration != time.Hour || got.MaxAge.Duration != 72*time.Hour ||
		len(got.Roots) != 1 || got.Roots[0] != "~/p" || got.GitIgnore == nil || !*got.GitIgnore {
		t.Errorf("zero target: %+v", got)
	}
	set := config.BackupTarget{Name: "b", Kind: "mirror", Roots: []string{"~/q"}, Interval: config.Duration{Duration: 2 * time.Hour},
		MaxAge: config.Duration{Duration: time.Hour}, GitIgnore: &no}.Normalized(b)
	if set.Kind != "mirror" || set.Roots[0] != "~/q" || set.Interval.Duration != 2*time.Hour ||
		set.MaxAge.Duration != time.Hour || *set.GitIgnore {
		t.Errorf("set target changed: %+v", set)
	}
	b.GitIgnore = false
	if g := (config.BackupTarget{GitIgnore: &yes}).Normalized(b); !*g.GitIgnore {
		t.Error("explicit git_ignore overridden")
	}
	if g := (config.BackupTarget{}).Normalized(b); *g.GitIgnore {
		t.Error("git_ignore not inherited from backup")
	}
}

func TestValidateWebOrigin(t *testing.T) {
	for origin, bad := range map[string]bool{
		"": false, "https://a.b.ts.net": false, "https://a.b.ts.net:8443": false,
		"http://x": true, "https://x/path": true, "https://x?q": true, "ftp://x": true, "https://x/": true, "https://Box.ts.net": true,
	} {
		c := &config.Config{}
		c.UI.Web.Origin = origin
		if got := keys(c.Validate())["ui.web.origin"]; got != bad {
			t.Errorf("%q: error %v, want %v", origin, got, bad)
		}
	}
}
