package backup

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

func testEnv(t *testing.T) (home string, d xdg.Dirs) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local/state"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local/share"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	d, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	return home, d
}

func TestResolveSchemesAndDest(t *testing.T) {
	home, _ := testEnv(t)
	b := config.Backup{Roots: []string{"~/projects"}}
	cases := []struct {
		kind, url  string
		scheme     Scheme
		dest, repo string
	}{
		{"", "sftp:backup@server:/srv/restic/laptop", SchemeSFTP, "backup@server:/srv/restic/laptop", "sftp:backup@server:/srv/restic/laptop"},
		{"mirror", "path:/run/media/$USER/backup/laptop", SchemePath, "/run/media/u/backup/laptop", "/run/media/u/backup/laptop"},
		{"", "path:~/bk", SchemePath, filepath.Join(home, "bk"), filepath.Join(home, "bk")},
		{"", "rest:https://server:8000/laptop", SchemeREST, "rest:https://server:8000/laptop", "rest:https://server:8000/laptop"},
		{"", "s3:s3.example.com/bucket/laptop", SchemeS3, "s3:s3.example.com/bucket/laptop", "s3:s3.example.com/bucket/laptop"},
		{"", "rclone:remote:laptop", SchemeRclone, "rclone:remote:laptop", "rclone:remote:laptop"},
	}
	for _, c := range cases {
		tg, err := Resolve(config.BackupTarget{Name: "t", Kind: c.kind, URL: c.url}, b, home, "u", nil)
		if err != nil {
			t.Fatalf("%s: %v", c.url, err)
		}
		if tg.Scheme != c.scheme || tg.Dest != c.dest || tg.Repository() != c.repo {
			t.Errorf("%s: got scheme %q dest %q repo %q", c.url, tg.Scheme, tg.Dest, tg.Repository())
		}
		if !slices.Equal(tg.Roots, []string{filepath.Join(home, "projects")}) {
			t.Errorf("%s: roots %v", c.url, tg.Roots)
		}
	}
	for _, bad := range []string{"path:relative/dir", "path:/a/../b", "sftp:-oProxyCommand=x:/p", "ftp:/x"} {
		if _, err := Resolve(config.BackupTarget{Name: "t", URL: bad}, b, home, "u", nil); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}
	if _, err := Resolve(config.BackupTarget{Name: "t", Kind: "mirror", URL: "rest:https://s/r"}, b, home, "u", nil); err == nil {
		t.Error("mirror over rest accepted")
	}
}

func TestURLWithPasswordRefused(t *testing.T) {
	home, _ := testEnv(t)
	for _, u := range []string{"rest:https://user:hunter2@server/repo", "sftp:user:hunter2@server:/r",
		"rest:https://hunter2@server/repo", "s3:https://hunter2@s3.example.com/b", "rclone:hunter2@remote:p"} {
		_, err := Resolve(config.BackupTarget{Name: "t", URL: u}, config.Backup{}, home, "u", nil)
		if err == nil {
			t.Fatalf("%s accepted", u)
		}
		if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("error leaks the password: %v", err)
		}
	}
}

func TestDefaultRootsSet(t *testing.T) {
	home, _ := testEnv(t)
	tg, err := Resolve(config.BackupTarget{Name: "t", URL: "path:/mnt/bk"}, config.Backup{}, home, "u", []string{"~/code", "/srv/work"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(home, "code"), "/srv/work",
		filepath.Join(home, ".config"),
		filepath.Join(home, ".local/state/nvim"),
		filepath.Join(home, ".claude"), filepath.Join(home, ".codex"), filepath.Join(home, ".gemini"),
		filepath.Join(home, ".local/state/cairn"),
	}
	if !slices.Equal(tg.Roots, want) {
		t.Errorf("roots\n got %v\nwant %v", tg.Roots, want)
	}
	// Non-existent roots are kept at resolve time.
	if _, err := os.Stat(want[2]); err == nil {
		t.Fatal("fixture: root unexpectedly exists")
	}
}

func TestToolsMissingPerKind(t *testing.T) {
	look := func(have ...string) func(string) (string, error) {
		return func(n string) (string, error) {
			if slices.Contains(have, n) {
				return "/usr/bin/" + n, nil
			}
			return "", errors.New("not found")
		}
	}
	snap := Target{BackupTarget: config.BackupTarget{Kind: "snapshot"}, Scheme: SchemePath}
	mirrorSFTP := Target{BackupTarget: config.BackupTarget{Kind: "mirror", Headless: true}, Scheme: SchemeSFTP}
	headless := Target{BackupTarget: config.BackupTarget{Kind: "snapshot", Headless: true}, Scheme: SchemeREST}

	tools := DetectTools(look("rsync", "secret-tool", "gdbus"))
	if tools.Rsync != "/usr/bin/rsync" || tools.Restic != "" {
		t.Fatalf("detect: %+v", tools)
	}
	if got := tools.Missing(snap); !slices.Equal(got, []string{"restic"}) {
		t.Errorf("snapshot: %v", got)
	}
	if got := tools.Missing(mirrorSFTP); !slices.Equal(got, []string{"ssh"}) {
		t.Errorf("mirror sftp: %v", got)
	}
	if got := DetectTools(look("restic")).Missing(headless); len(got) != 0 {
		t.Errorf("headless: %v", got)
	}
	resticSFTP := Target{BackupTarget: config.BackupTarget{Kind: "snapshot", Headless: true}, Scheme: SchemeSFTP}
	if got := DetectTools(look("restic")).Missing(resticSFTP); !slices.Equal(got, []string{"ssh"}) {
		t.Errorf("restic sftp: %v", got)
	}
	if got := DetectTools(look("restic")).Missing(snap); !slices.Equal(got, []string{"secret-tool"}) {
		t.Errorf("keyring snapshot: %v", got)
	}
}

func TestHeadlessPasswordFileMode(t *testing.T) {
	_, d := testEnv(t)
	tg := Target{BackupTarget: config.BackupTarget{Name: "nas", Headless: true}}
	p := filepath.Join(d.Config, "secrets", "backup-nas")
	if _, err := Password(tg, d, Tools{}, fsx.Root{}); err == nil {
		t.Fatal("missing file accepted")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("pw\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Password(tg, d, Tools{}, fsx.Root{})
	if err == nil || !strings.Contains(err.Error(), "chmod 600 "+p) {
		t.Fatalf("0644: %v", err)
	}
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	pw, err := Password(tg, d, Tools{}, fsx.Root{})
	if err != nil || pw.File != p || pw.Command != nil {
		t.Fatalf("0600: %+v %v", pw, err)
	}
	// A symlink is not a password file.
	link := filepath.Join(d.Config, "secrets", "backup-ln")
	if err := os.Symlink(p, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Password(Target{BackupTarget: config.BackupTarget{Name: "ln", Headless: true}}, d, Tools{}, fsx.Root{}); err == nil {
		t.Error("symlink accepted")
	}

	kr, err := Password(Target{BackupTarget: config.BackupTarget{Name: "nas"}}, d, Tools{}, fsx.Root{})
	want := []string{"secret-tool", "lookup", "service", "cairn-backup", "target", "nas"}
	if err != nil || !slices.Equal(kr.Command, want) || kr.File != "" {
		t.Errorf("keyring: %+v %v", kr, err)
	}
}
