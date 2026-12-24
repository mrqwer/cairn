// Package packaging tests the release files: install.sh, the Homebrew
// formula renderer, the goreleaser config and the release workflow. The
// install tests run install.sh in a temp HOME against a release directory
// built here; nothing reaches the network.
package packaging

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

const fakeCairn = "#!/bin/sh\necho 'cairn 9.9.9'\n"

// release writes a release directory: the archive of each platform
// (a stand-in binary) and checksums.txt.
func release(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	var sums strings.Builder
	for _, p := range []string{"linux_amd64", "linux_arm64", "darwin_amd64", "darwin_arm64"} {
		name := "cairn_" + p + ".tar.gz"
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		gz := gzip.NewWriter(f)
		tw := tar.NewWriter(gz)
		for _, e := range []struct{ name, body string }{{"README.md", "# cairn\n"}, {"cairn", fakeCairn}} {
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
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256(b)
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(h[:]), name)
	}
	// cairn-desk's archives share checksums.txt; the cairn scripts must pick their own lines.
	for _, n := range []string{"cairn-desk_linux_amd64.tar.gz", "cairn-desk_darwin_arm64.tar.gz", "cairn-desk_windows_amd64.zip"} {
		h := sha256.Sum256([]byte(n))
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(h[:]), n)
	}
	write(t, filepath.Join(dir, "checksums.txt"), sums.String(), 0o644)
	return dir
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
	c := exec.Command(shell[0], append(shell[1:], script)...)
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
	fi, err := os.Stat(filepath.Join(e.home, ".local", "bin", "cairn"))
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
