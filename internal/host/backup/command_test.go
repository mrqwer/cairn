package backup

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/config"
	"github.com/mrqwer/cairn/internal/execx"
	"github.com/mrqwer/cairn/internal/fsx"
)

func TestResticCommandNeverCarriesPassword(t *testing.T) {
	home, d := testEnv(t)
	const secret = "hunter2-very-secret"
	p := filepath.Join(d.Config, "secrets", "backup-nas")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(secret), 0o600); err != nil {
		t.Fatal(err)
	}
	const url = "rest:https://backup@server:8000/laptop"
	k := config.Keep{Hourly: 24, Daily: 7, Weekly: 4, Monthly: 12}
	for _, headless := range []bool{true, false} {
		tg, err := Resolve(config.BackupTarget{Name: "nas", URL: url, Headless: headless}, config.Backup{}, home, "u", nil)
		if err != nil {
			t.Fatal(err)
		}
		pw, err := Password(tg, d, Tools{}, fsx.Root{})
		if err != nil {
			t.Fatal(err)
		}
		cmds := []Cmd{
			ResticInit(tg, pw), ResticBackup(tg, pw, "/x/ex"), ResticForget(tg, pw, k, true),
			ResticCheck(tg, pw), ResticLs(tg, pw, "abc"), ResticRestore(tg, pw, "abc", "/tmp/r", []string{"/a"}),
			ResticStats(tg, pw),
		}
		for _, c := range cmds {
			all := strings.Join(append(append([]string{}, c.Argv...), c.Env...), "\x00")
			if strings.Contains(all, secret) {
				t.Errorf("%v carries the password", c.Argv)
			}
			if strings.Contains(strings.Join(c.Argv, " "), "server") {
				t.Errorf("%v carries the url in argv", c.Argv)
			}
			if c.Argv[0] != "restic" {
				t.Errorf("argv0 %q", c.Argv[0])
			}
			var repo, pwEnv int
			for _, e := range c.Env {
				switch {
				case strings.HasPrefix(e, "RESTIC_PASSWORD="):
					t.Errorf("RESTIC_PASSWORD set: %v", c.Argv)
				case e == "RESTIC_REPOSITORY="+url:
					repo++
				case headless && e == "RESTIC_PASSWORD_FILE="+p:
					pwEnv++
				case !headless && e == "RESTIC_PASSWORD_COMMAND=secret-tool lookup service cairn-backup target nas":
					pwEnv++
				}
			}
			if repo != 1 || pwEnv != 1 || len(c.Env) != 2 {
				t.Errorf("env %v", c.Env)
			}
		}
	}
}

func TestResticBackupArgv(t *testing.T) {
	tg := Target{BackupTarget: config.BackupTarget{Name: "t"}, Scheme: SchemePath, Dest: "/mnt/bk", Roots: []string{"/h/a", "/h/b"}}
	c := ResticBackup(tg, PasswordSource{File: "/f"}, "/x/ex")
	want := []string{"restic", "backup", "--one-file-system", "--exclude-file", "/x/ex", "--tag", "cairn", "--json", "--", "/h/a", "/h/b"}
	if !slices.Equal(c.Argv, want) {
		t.Errorf("got %v", c.Argv)
	}
	if !slices.Equal(ResticCheck(tg, PasswordSource{File: "/f"}).Argv, []string{"restic", "check", "--read-data-subset=5%"}) {
		t.Error("check argv")
	}
	if got := ResticStats(tg, PasswordSource{File: "/f"}).Argv; !slices.Equal(got, []string{"restic", "stats", "--mode", "raw-data", "--json"}) {
		t.Errorf("stats %v", got)
	}
}

func TestRetentionFlagsExact(t *testing.T) {
	tg := Target{Scheme: SchemePath, Dest: "/mnt/bk"}
	k := config.Keep{Hourly: 24, Daily: 7, Weekly: 4, Monthly: 12}
	want := []string{"restic", "forget", "--tag", "cairn", "--keep-hourly", "24", "--keep-daily", "7", "--keep-weekly", "4", "--keep-monthly", "12"}
	if got := ResticForget(tg, PasswordSource{File: "/f"}, k, false).Argv; !slices.Equal(got, want) {
		t.Errorf("forget\n got %v\nwant %v", got, want)
	}
	if got := ResticForget(tg, PasswordSource{File: "/f"}, k, true).Argv; !slices.Equal(got, append(want, "--prune")) {
		t.Errorf("forget --prune: %v", got)
	}
}

func TestCredentialExcludesAlwaysFirst(t *testing.T) {
	_, d := testEnv(t)
	creds := []string{"auth.json", ".credentials.json", "oauth_creds.json", "credentials.json", "*.key", "*.pem", "*.p12",
		"id_rsa", "id_ecdsa", "id_ed25519", ".netrc", ".git-credentials", ".pgpass", d.Config + "/secrets/",
		".ssh", ".gnupg", "keyrings", ".env", ".env.*"}
	regen := []string{"node_modules", "target", ".venv", "dist", "build", "__pycache__", ".cache"}
	got := Excludes(config.Backup{Excludes: []string{}}, d)
	if !slices.Equal(got, append(append([]string{}, creds...), regen...)) {
		t.Errorf("empty user excludes:\n%v", got)
	}
	got = Excludes(config.Backup{Excludes: []string{"*.iso", "!auth.json"}}, d)
	if len(got) < len(creds)+2 || !slices.Equal(got[:len(creds)], creds) || got[len(got)-1] != "*.iso" {
		t.Errorf("user excludes: %v", got)
	}
	if slices.Contains(got, "!auth.json") {
		t.Error("a negation can re-include a credential")
	}
}

func TestRsyncMirrorRelativeLayout(t *testing.T) {
	home := "/home/u"
	tg := Target{BackupTarget: config.BackupTarget{Kind: "mirror"}, Scheme: SchemePath, Dest: "/mnt/bk",
		Roots: []string{"/home/u/projects", "/srv/data", "/home/u"}}
	c := RsyncMirror(tg, home, "/x/ex")
	want := []string{"rsync", "-a", "--relative", "--partial", "--exclude-from=/x/ex", "--",
		"/home/u/./projects", "/./srv/data", "/home/u/./", "/mnt/bk/"}
	if !slices.Equal(c.Argv, want) || len(c.Env) != 0 {
		t.Errorf("got %v env %v", c.Argv, c.Env)
	}
	tg.Delete = true
	if !slices.Contains(RsyncMirror(tg, home, "/x/ex").Argv, "--delete") {
		t.Error("--delete missing when set")
	}
	s := Target{BackupTarget: config.BackupTarget{Kind: "mirror"}, Scheme: SchemeSFTP, Dest: "backup@server:/srv/m", Roots: []string{"/home/u/p"}}
	c = RsyncMirror(s, home, "/x/ex")
	want = []string{"rsync", "-a", "--relative", "--partial", "--exclude-from=/x/ex",
		"-e", "ssh -o BatchMode=yes -o ConnectTimeout=10", "--", "/home/u/./p", "backup@server:/srv/m/"}
	if !slices.Equal(c.Argv, want) {
		t.Errorf("sftp got %v", c.Argv)
	}
	c = RsyncCompare(tg, home, "/x/list")
	want = []string{"rsync", "-a", "--dry-run", "--checksum", "--itemize-changes", "--files-from=/x/list", "--", "/home/u/", "/mnt/bk/"}
	if !slices.Equal(c.Argv, want) {
		t.Errorf("compare got %v", c.Argv)
	}
}

func TestGitIgnoreExcludes(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"a/.git", "b", "c/.git"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r := &execx.FakeRunner{Responses: map[string]execx.Response{
		"git -C " + root + "/a ls-files --others --ignored --exclude-standard --directory -z": {Out: []byte("out/\x00x.log\x00")},
		"git -C " + root + "/c ls-files --others --ignored --exclude-standard --directory -z": {Out: []byte("")},
	}}
	got, err := GitIgnoreExcludes(context.Background(), r, []string{root, filepath.Join(root, "missing")})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{root + "/a/out", root + "/a/x.log"}
	if !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
}
