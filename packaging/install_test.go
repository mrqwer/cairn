// Package packaging tests the release files: install.sh, the Homebrew
// formula renderer, the goreleaser config and the release workflow. The
// install tests run install.sh in a temp HOME against a release directory
// built here; nothing reaches the network.
package packaging

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

const (
	fakeCairn = "#!/bin/sh\necho 'cairn 9.9.9'\n"
	fakeDesk  = "#!/bin/sh\necho 'cairn-desk 9.9.9'\n"
)

// release writes a release directory as goreleaser lays it out: cairn's
// and cairn-desk's archive of each platform (stand-in binaries; a zip for
// cairn-desk on windows) and one checksums.txt listing them all, cairn's
// linux_amd64 first.
func release(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	var sums strings.Builder
	add := func(name string, body []byte) {
		write(t, filepath.Join(dir, name), string(body), 0o644)
		h := sha256.Sum256(body)
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(h[:]), name)
	}
	unix := []string{"linux_amd64", "linux_arm64", "darwin_amd64", "darwin_arm64"}
	for _, p := range unix {
		add("cairn_"+p+".tar.gz", tgz(t, "cairn", fakeCairn))
	}
	for _, p := range unix {
		add("cairn-desk_"+p+".tar.gz", tgz(t, "cairn-desk", fakeDesk))
	}
	for _, a := range []string{"amd64", "arm64"} {
		var b bytes.Buffer
		zw := zip.NewWriter(&b)
		for _, e := range []struct{ name, body string }{{"README.md", "# cairn\n"}, {"cairn-desk.exe", "MZ"}} {
			w, err := zw.Create(e.name)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write([]byte(e.body))
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		add("cairn-desk_windows_"+a+".zip", b.Bytes())
	}
	write(t, filepath.Join(dir, "checksums.txt"), sums.String(), 0o644)
	return dir
}

// tgz is a tar.gz holding a README and the binary bin.
func tgz(t *testing.T, bin, body string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, e := range []struct{ name, body string }{{"README.md", "# cairn\n"}, {bin, body}} {
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o755, Size: int64(len(e.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func write(t *testing.T, p, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// shells are the shells install.sh runs under here: sh, and bash in POSIX
// mode when there is a bash (dash and busybox sh, where installed, too).
func shells(t *testing.T) [][]string {
	t.Helper()
	out := [][]string{{"sh"}}
	if _, err := exec.LookPath("bash"); err == nil {
		out = append(out, []string{"bash", "--posix"})
	}
	for _, s := range []string{"dash", "posh", "mksh"} {
		if _, err := exec.LookPath(s); err == nil {
			out = append(out, []string{s})
		}
	}
	if _, err := exec.LookPath("busybox"); err == nil {
		out = append(out, []string{"busybox", "sh"})
	}
	return out
}

// installEnv is a temp HOME and a bin dir of stand-ins (sudo records any
// call) put first on PATH.
type installEnv struct {
	home, bin string
	extra     []string
	args      []string // install.sh's arguments
}

func newInstallEnv(t *testing.T) *installEnv {
	t.Helper()
	e := &installEnv{home: t.TempDir(), bin: t.TempDir()}
	write(t, filepath.Join(e.bin, "sudo"), "#!/bin/sh\necho \"$@\" >> \""+e.home+"/sudo-called\"\nexit 1\n", 0o755)
	return e
}

func (e *installEnv) run(t *testing.T, shell []string, env ...string) (string, error) {
	t.Helper()
	script, err := filepath.Abs(filepath.Join("..", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(shell[0], append(append(shell[1:len(shell):len(shell)], script), e.args...)...)
	c.Env = append([]string{"HOME=" + e.home, "PATH=" + e.bin + ":/usr/local/bin:/usr/bin:/bin"}, append(e.extra, env...)...)
	c.Dir = e.home
	out, err := c.CombinedOutput()
	if _, serr := os.Stat(filepath.Join(e.home, "sudo-called")); serr == nil {
		t.Fatalf("install.sh called sudo:\n%s", out)
	}
	return string(out), err
}

func (e *installEnv) installed(t *testing.T) bool {
	t.Helper()
	return e.installedAs(t, "cairn")
}

func (e *installEnv) installedAs(t *testing.T, bin string) bool {
	t.Helper()
	fi, err := os.Stat(filepath.Join(e.home, ".local", "bin", bin))
	if err != nil {
		return false
	}
	if fi.Mode().Perm() != 0o755 {
		t.Fatalf("mode %v", fi.Mode())
	}
	return true
}

// TestInstallVerifiesThenInstalls: the archive of this platform lands in
// ~/.local/bin after its sha256 matched, under every shell found.
func TestInstallVerifiesThenInstalls(t *testing.T) {
	rel := release(t)
	for _, sh := range shells(t) {
		e := newInstallEnv(t)
		out, err := e.run(t, sh, "CAIRN_RELEASE_URL="+rel)
		if err != nil || !e.installed(t) {
			t.Fatalf("%v: %v\n%s", sh, err, out)
		}
		for _, w := range []string{"cairn_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz", "sha256 verified", "installed cairn 9.9.9",
			"is not on your PATH", "run: cairn"} {
			if !strings.Contains(out, w) {
				t.Fatalf("%v: output lacks %q:\n%s", sh, w, out)
			}
		}
		// Installed again over itself: still fine; on PATH: no hint.
		e.extra = []string{"PATH=" + filepath.Join(e.home, ".local", "bin") + ":" + e.bin + ":/usr/bin:/bin"}
		if out, err := e.run(t, sh, "CAIRN_RELEASE_URL="+rel); err != nil || strings.Contains(out, "not on your PATH") {
			t.Fatalf("%v again: %v\n%s", sh, err, out)
		}
	}
}

// TestInstallRefusesABadArchive: a changed archive, or one checksums.txt
// does not list, installs nothing and leaves HOME as it was.
func TestInstallRefusesABadArchive(t *testing.T) {
	asset := "cairn_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"
	for name, spoil := range map[string]func(t *testing.T, rel string){
		"changed archive": func(t *testing.T, rel string) {
			f, err := os.OpenFile(filepath.Join(rel, asset), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.WriteString("x")
			_ = f.Close()
		},
		"not listed": func(t *testing.T, rel string) {
			b, _ := os.ReadFile(filepath.Join(rel, "checksums.txt"))
			var keep []string
			for _, l := range strings.Split(string(b), "\n") {
				if !strings.HasSuffix(l, asset) {
					keep = append(keep, l)
				}
			}
			write(t, filepath.Join(rel, "checksums.txt"), strings.Join(keep, "\n"), 0o644)
		},
		"no checksums": func(t *testing.T, rel string) { _ = os.Remove(filepath.Join(rel, "checksums.txt")) },
		"no archive":   func(t *testing.T, rel string) { _ = os.Remove(filepath.Join(rel, asset)) },
	} {
		rel := release(t)
		spoil(t, rel)
		e := newInstallEnv(t)
		out, err := e.run(t, []string{"sh"}, "CAIRN_RELEASE_URL="+rel)
		if err == nil || e.installed(t) || !strings.Contains(out, "cairn install: ") {
			t.Fatalf("%s: installed (%v)\n%s", name, err, out)
		}
		if es, _ := os.ReadDir(e.home); len(es) != 0 {
			t.Fatalf("%s: HOME changed: %v", name, es)
		}
	}
}

// TestInstallCosign: with cosign installed, the signature of checksums.txt
// is checked first: a failing check, or no signature, installs nothing;
// CAIRN_NO_COSIGN=1 skips it.
func TestInstallCosign(t *testing.T) {
	rel := release(t)
	cosign := func(e *installEnv, code int) {
		write(t, filepath.Join(e.bin, "cosign"), fmt.Sprintf("#!/bin/sh\necho \"$@\" > \"%s/cosign-args\"\nexit %d\n", e.bin, code), 0o755)
	}
	e := newInstallEnv(t)
	cosign(e, 0)
	if out, err := e.run(t, []string{"sh"}, "CAIRN_RELEASE_URL="+rel); err == nil || !strings.Contains(out, "no signature") || e.installed(t) {
		t.Fatalf("no signature: %v\n%s", err, out)
	}
	if out, err := e.run(t, []string{"sh"}, "CAIRN_RELEASE_URL="+rel, "CAIRN_NO_COSIGN=1"); err != nil || !e.installed(t) {
		t.Fatalf("CAIRN_NO_COSIGN: %v\n%s", err, out)
	}
	write(t, filepath.Join(rel, "checksums.txt.sig"), "sig", 0o644)
	write(t, filepath.Join(rel, "checksums.txt.pem"), "pem", 0o644)
	e = newInstallEnv(t)
	cosign(e, 1)
	if out, err := e.run(t, []string{"sh"}, "CAIRN_RELEASE_URL="+rel); err == nil || !strings.Contains(out, "does not verify") || e.installed(t) {
		t.Fatalf("bad signature: %v\n%s", err, out)
	}
	e = newInstallEnv(t)
	cosign(e, 0)
	out, err := e.run(t, []string{"sh"}, "CAIRN_RELEASE_URL="+rel)
	if err != nil || !strings.Contains(out, "verified (cosign)") || !e.installed(t) {
		t.Fatalf("good signature: %v\n%s", err, out)
	}
	args, _ := os.ReadFile(filepath.Join(e.bin, "cosign-args"))
	for _, w := range []string{"verify-blob", "--certificate-identity-regexp ^https://github\\.com/mrqwer/cairn/\\.github/workflows/release\\.yml@refs/tags/v",
		"--certificate-oidc-issuer https://token.actions.githubusercontent.com"} {
		if !strings.Contains(string(args), w) {
			t.Fatalf("cosign args lack %q: %s", w, args)
		}
	}
}

// TestInstallPlatformsAndDirs: uname names the archive (and an unknown
// system or CPU is refused); CAIRN_INSTALL_DIR moves the target; a
// directory it cannot write is refused without sudo; a file:// URL goes
// through curl.
func TestInstallPlatformsAndDirs(t *testing.T) {
	rel := release(t)
	for _, tc := range []struct{ s, m, want string }{
		{"Darwin", "arm64", "cairn_darwin_arm64"}, {"Linux", "aarch64", "cairn_linux_arm64"}, {"Linux", "x86_64", "cairn_linux_amd64"},
		{"FreeBSD", "amd64", "no release for FreeBSD"}, {"Linux", "riscv64", "no release for the riscv64"},
	} {
		e := newInstallEnv(t)
		write(t, filepath.Join(e.bin, "uname"), fmt.Sprintf("#!/bin/sh\ncase \"$1\" in -s) echo %s;; -m) echo %s;; esac\n", tc.s, tc.m), 0o755)
		out, _ := e.run(t, []string{"sh"}, "CAIRN_RELEASE_URL="+rel)
		if !strings.Contains(out, tc.want) {
			t.Fatalf("%s %s: output lacks %q:\n%s", tc.s, tc.m, tc.want, out)
		}
	}
	e := newInstallEnv(t)
	alt := filepath.Join(e.home, "tools", "bin")
	if out, err := e.run(t, []string{"sh"}, "CAIRN_RELEASE_URL="+rel, "CAIRN_INSTALL_DIR="+alt); err != nil {
		t.Fatalf("CAIRN_INSTALL_DIR: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(alt, "cairn")); err != nil {
		t.Fatal(err)
	}
	if os.Getuid() != 0 {
		ro := filepath.Join(e.home, "ro")
		if err := os.Mkdir(ro, 0o500); err != nil {
			t.Fatal(err)
		}
		out, err := e.run(t, []string{"sh"}, "CAIRN_RELEASE_URL="+rel, "CAIRN_INSTALL_DIR="+ro)
		if err == nil || !strings.Contains(out, "never uses sudo") {
			t.Fatalf("read-only dir: %v\n%s", err, out)
		}
	}
	if _, err := exec.LookPath("curl"); err == nil {
		e := newInstallEnv(t)
		if out, err := e.run(t, []string{"sh"}, "CAIRN_RELEASE_URL=file://"+rel); err != nil || !e.installed(t) {
			t.Fatalf("file:// through curl: %v\n%s", err, out)
		}
	}
}

// TestInstallIsPOSIX: no bash-only syntax in install.sh or formula.sh
// (the shells above may all be bash in disguise).
func TestInstallIsPOSIX(t *testing.T) {
	bashisms := regexp.MustCompile(`\[\[|\blocal\s|^\s*function\s|\$'|<<<|pipefail|\$\{[A-Za-z_]+//|\$\{[A-Za-z_]+:[0-9]|\[ [^]]*==|\bsource\s|&>|\$RANDOM|\becho -e\b|\bsudo\b`)
	for _, f := range []string{filepath.Join("..", "install.sh"), filepath.Join("homebrew", "formula.sh")} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(b), "#!/bin/sh\n") {
			t.Errorf("%s: not a #!/bin/sh script", f)
		}
		for i, l := range strings.Split(string(b), "\n") {
			code := l
			if j := strings.Index(code, "#"); j >= 0 && (j == 0 || code[j-1] == ' ' || code[j-1] == '\t') {
				code = code[:j]
			}
			if m := bashisms.FindString(code); m != "" && !strings.Contains(l, "never uses sudo") {
				t.Errorf("%s:%d: %q in %q", f, i+1, m, l)
			}
		}
		if out, err := exec.Command("sh", "-n", f).CombinedOutput(); err != nil {
			t.Errorf("%s: sh -n: %v %s", f, err, out)
		}
	}
}

// TestInstallTruncated: install.sh piped to sh and cut short at any line
// runs nothing and leaves nothing (HOME and TMPDIR stay empty); whole, it
// installs and leaves no temp file.
func TestInstallTruncated(t *testing.T) {
	rel := release(t)
	script, err := os.ReadFile(filepath.Join("..", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	cuts := []int{}
	for i, b := range script {
		if b == '\n' && i+1 < len(script) {
			cuts = append(cuts, i+1)
		}
	}
	cuts = append(cuts, len(script)-3, len(script)) // inside "main", then whole
	for _, sh := range shells(t) {
		for _, n := range cuts {
			home := t.TempDir()
			tmp := filepath.Join(home, "tmp")
			if err := os.Mkdir(tmp, 0o700); err != nil {
				t.Fatal(err)
			}
			c := exec.Command(sh[0], sh[1:]...)
			c.Stdin = strings.NewReader(string(script[:n]))
			c.Env = []string{"HOME=" + home, "TMPDIR=" + tmp, "PATH=/usr/local/bin:/usr/bin:/bin", "CAIRN_RELEASE_URL=" + rel}
			c.Dir = home
			out, _ := c.CombinedOutput()
			var left []string
			_ = filepath.Walk(home, func(p string, fi os.FileInfo, err error) error {
				if err == nil && p != home && p != tmp {
					left = append(left, strings.TrimPrefix(p, home+"/"))
				}
				return nil
			})
			whole := n == len(script)
			if !whole && len(left) > 0 || whole && strings.Join(left, " ") != ".local .local/bin .local/bin/cairn" {
				t.Fatalf("%v cut at byte %d of %d: left %v\n%s", sh, n, len(script), left, out)
			}
		}
	}
}

// TestInstallDesk: --desk, or CAIRN_TOOL=cairn-desk, installs cairn-desk
// from its own archive with the same checks, and leaves cairn alone; an
// unknown argument or tool is refused, and so is a changed archive.
func TestInstallDesk(t *testing.T) {
	rel := release(t)
	for _, sh := range shells(t) {
		for _, how := range []struct {
			args, env []string
		}{{args: []string{"--desk"}}, {env: []string{"CAIRN_TOOL=cairn-desk"}}} {
			e := newInstallEnv(t)
			e.args = how.args
			out, err := e.run(t, sh, append([]string{"CAIRN_RELEASE_URL=" + rel}, how.env...)...)
			if err != nil || !e.installedAs(t, "cairn-desk") || e.installedAs(t, "cairn") {
				t.Fatalf("%v %v: %v\n%s", sh, how, err, out)
			}
			for _, w := range []string{"cairn-desk_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz", "sha256 verified",
				"installed cairn-desk 9.9.9", "run: cairn-desk"} {
				if !strings.Contains(out, w) {
					t.Fatalf("%v %v: output lacks %q:\n%s", sh, how, w, out)
				}
			}
		}
	}
	for _, tc := range []struct {
		args, env []string
		want      string
	}{
		{args: []string{"--dsk"}, want: "unknown argument: --dsk"},
		{env: []string{"CAIRN_TOOL=cairn-web"}, want: "CAIRN_TOOL is cairn-web"},
	} {
		e := newInstallEnv(t)
		e.args = tc.args
		out, err := e.run(t, []string{"sh"}, append([]string{"CAIRN_RELEASE_URL=" + rel}, tc.env...)...)
		if err == nil || !strings.Contains(out, tc.want) || e.installedAs(t, "cairn") || e.installedAs(t, "cairn-desk") {
			t.Fatalf("%v %v: %v\n%s", tc.args, tc.env, err, out)
		}
	}
	bad := release(t)
	f, err := os.OpenFile(filepath.Join(bad, "cairn-desk_"+runtime.GOOS+"_"+runtime.GOARCH+".tar.gz"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("x")
	_ = f.Close()
	e := newInstallEnv(t)
	e.args = []string{"--desk"}
	if out, err := e.run(t, []string{"sh"}, "CAIRN_RELEASE_URL="+bad); err == nil || !strings.Contains(out, "checksum mismatch") || e.installedAs(t, "cairn-desk") {
		t.Fatalf("changed cairn-desk archive: %v\n%s", err, out)
	}
	// cairn's own archive still installs from that release: its line is intact.
	e = newInstallEnv(t)
	if out, err := e.run(t, []string{"sh"}, "CAIRN_RELEASE_URL="+bad); err != nil || !e.installed(t) {
		t.Fatalf("cairn next to a bad cairn-desk archive: %v\n%s", err, out)
	}
	// Windows shells (Git Bash, MSYS, Cygwin) are pointed to install.ps1.
	for _, tc := range []struct {
		args []string
		want string
	}{{[]string{"--desk"}, "install.ps1"}, {nil, "or cairn-desk"}} {
		e := newInstallEnv(t)
		e.args = tc.args
		write(t, filepath.Join(e.bin, "uname"), "#!/bin/sh\ncase \"$1\" in -s) echo MINGW64_NT-10.0;; -m) echo x86_64;; esac\n", 0o755)
		if out, err := e.run(t, []string{"sh"}, "CAIRN_RELEASE_URL="+rel); err == nil || !strings.Contains(out, tc.want) {
			t.Fatalf("MINGW %v: %v\n%s", tc.args, err, out)
		}
	}
}

// TestInstallPS1: install.ps1 parses (where pwsh is installed), is wrapped
// in one script block (a download cut short runs nothing), and checks the
// zip's SHA256 against checksums.txt before it unpacks anything.
func TestInstallPS1(t *testing.T) {
	p, err := filepath.Abs(filepath.Join("..", "install.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	src := read(t, p)
	var code []string
	for _, l := range strings.Split(strings.TrimRight(src, "\n"), "\n") {
		if !strings.HasPrefix(l, "#") {
			code = append(code, l)
		}
	}
	if len(code) < 2 || code[0] != "& {" || code[len(code)-1] != "}" {
		t.Errorf("install.ps1 is not one & { … } block")
	}
	order := []string{"releases/latest/download", "checksums.txt", "Get-FileHash -Algorithm SHA256", "checksum mismatch", "Expand-Archive",
		"cairn-desk.exe", "SetEnvironmentVariable('Path'"}
	at := 0
	for _, w := range order {
		i := strings.Index(src[at:], w)
		if i < 0 {
			t.Fatalf("install.ps1 lacks %q after byte %d", w, at)
		}
		at += i
	}
	if strings.Contains(src, "RunAs") || strings.Contains(src, "'Machine'") {
		t.Error("install.ps1 asks for admin or writes the machine PATH")
	}
	pwsh, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("pwsh is not installed: install.ps1 is not parsed")
	}
	out, err := exec.Command(pwsh, "-NoProfile", "-NonInteractive", "-Command",
		`$e = $null; [void][System.Management.Automation.Language.Parser]::ParseFile('`+strings.ReplaceAll(p, "'", "''")+
			`', [ref]$null, [ref]$e); if ($e.Count) { $e | ForEach-Object { $_.ToString() }; exit 1 }`).CombinedOutput()
	if err != nil {
		t.Fatalf("install.ps1 does not parse: %v\n%s", err, out)
	}

	// Run it against a release served over HTTP, in a temp LOCALAPPDATA.
	rel := release(t)
	srv := httptest.NewServer(http.FileServer(http.Dir(rel)))
	defer srv.Close()
	// Off Windows the stand-in cairn-desk.exe is not a program: pwsh hands
	// it to xdg-open, so a stub xdg-open first on PATH opens nothing.
	stub := t.TempDir()
	write(t, filepath.Join(stub, "xdg-open"), "#!/bin/sh\nexit 1\n", 0o755)
	write(t, filepath.Join(stub, "open"), "#!/bin/sh\nexit 1\n", 0o755)
	ps := func(rel string, env ...string) (string, string, error) {
		home := t.TempDir()
		c := exec.Command(pwsh, "-NoProfile", "-NonInteractive", "-Command", "Get-Content -Raw '"+strings.ReplaceAll(p, "'", "''")+"' | Invoke-Expression")
		c.Env = append([]string{"HOME=" + home, "LOCALAPPDATA=" + home, "PATH=" + stub + ":/usr/local/bin:/usr/bin:/bin", "CAIRN_RELEASE_URL=" + rel, "TMPDIR=" + home}, env...)
		out, err := c.CombinedOutput()
		return home, string(out), err
	}
	home, got, err := ps(srv.URL, "PROCESSOR_ARCHITECTURE=ARM64")
	if err != nil {
		t.Fatalf("install.ps1: %v\n%s", err, got)
	}
	if b, err := os.ReadFile(filepath.Join(home, "Programs", "cairn-desk", "cairn-desk.exe")); err != nil || string(b) != "MZ" {
		t.Fatalf("cairn-desk.exe not installed (%v):\n%s", err, got)
	}
	for _, w := range []string{"cairn-desk_windows_arm64.zip", "sha256 verified", "installed cairn-desk to", "run: cairn-desk"} {
		if !strings.Contains(got, w) {
			t.Errorf("install.ps1 output lacks %q:\n%s", w, got)
		}
	}
	bad := release(t)
	write(t, filepath.Join(bad, "cairn-desk_windows_amd64.zip"), "PK", 0o644)
	badSrv := httptest.NewServer(http.FileServer(http.Dir(bad)))
	defer badSrv.Close()
	home, got, _ = ps(badSrv.URL, "PROCESSOR_ARCHITECTURE=AMD64")
	if !strings.Contains(got, "checksum mismatch") {
		t.Fatalf("a changed zip did not fail its checksum:\n%s", got)
	}
	if _, err := os.Stat(filepath.Join(home, "Programs", "cairn-desk")); err == nil {
		t.Fatalf("a changed zip created the install dir:\n%s", got)
	}
	if _, out, _ := ps(srv.URL, "PROCESSOR_ARCHITECTURE=x86"); !strings.Contains(out, "no release for the x86 CPU") {
		t.Fatalf("x86:\n%s", out)
	}
}
