package packaging

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestFormula: formula.sh renders a formula with each platform's archive
// and sha256 from checksums.txt, and refuses a missing one or a bad
// version.
func TestFormula(t *testing.T) {
	rel := release(t)
	sums := filepath.Join(rel, "checksums.txt")
	out, err := exec.Command("sh", filepath.Join("homebrew", "formula.sh"), "v3.0.0", sums).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	rb := string(out)
	for _, l := range strings.Split(read(t, sums), "\n") {
		f := strings.Fields(l)
		if len(f) != 2 || !strings.HasPrefix(f[1], "cairn_") {
			continue
		}
		u := `url "https://github.com/mrqwer/cairn/releases/download/v3.0.0/` + f[1] + `"` + "\n      sha256 \"" + f[0] + `"`
		if !strings.Contains(rb, u) {
			t.Errorf("formula lacks %s:\n%s", u, rb)
		}
	}
	if strings.Contains(rb, "cairn-desk") {
		t.Errorf("the formula names a cairn-desk archive:\n%s", rb)
	}
	for _, w := range []string{"class Cairn < Formula", `version "3.0.0"`, `bin.install "cairn"`, `generate_completions_from_executable(bin/"cairn", "system", "completion")`} {
		if !strings.Contains(rb, w) {
			t.Errorf("formula lacks %q", w)
		}
	}
	cut := filepath.Join(t.TempDir(), "sums")
	write(t, cut, strings.Join(strings.Split(read(t, sums), "\n")[1:], "\n"), 0o644)
	if out, err := exec.Command("sh", filepath.Join("homebrew", "formula.sh"), "3.0.0", cut).CombinedOutput(); err == nil {
		t.Fatalf("a missing archive rendered:\n%s", out)
	}
	if out, err := exec.Command("sh", filepath.Join("homebrew", "formula.sh"), `3.0"; system "x`, sums).CombinedOutput(); err == nil {
		t.Fatalf("a bad version rendered:\n%s", out)
	}
	if out, err := exec.Command("sh", filepath.Join("homebrew", "formula.sh"), "3.0.0", sums, "cairn-x").CombinedOutput(); err == nil {
		t.Fatalf("an unknown program rendered:\n%s", out)
	}
	if out, err := exec.Command("sh", filepath.Join("homebrew", "formula.sh"), "v3.0.0", sums, "cairn").CombinedOutput(); err != nil || string(out) != rb {
		t.Fatalf("formula.sh … cairn differs from the two-argument call (%v):\n%s", err, out)
	}
}

// TestFormulaDesk: formula.sh VERSION CHECKSUMS cairn-desk renders the
// cairn-desk formula from the same checksums.txt: cairn-desk's four
// darwin and linux archives only, and refuses a missing one.
func TestFormulaDesk(t *testing.T) {
	rel := release(t)
	sums := filepath.Join(rel, "checksums.txt")
	out, err := exec.Command("sh", filepath.Join("homebrew", "formula.sh"), "v3.0.0", sums, "cairn-desk").CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	rb := string(out)
	n := 0
	for _, l := range strings.Split(read(t, sums), "\n") {
		f := strings.Fields(l)
		if len(f) != 2 || !strings.HasPrefix(f[1], "cairn-desk_") || !strings.HasSuffix(f[1], ".tar.gz") {
			continue
		}
		n++
		u := `url "https://github.com/mrqwer/cairn/releases/download/v3.0.0/` + f[1] + `"` + "\n      sha256 \"" + f[0] + `"`
		if !strings.Contains(rb, u) {
			t.Errorf("formula lacks %s:\n%s", u, rb)
		}
	}
	if n != 4 {
		t.Fatalf("the release fixture has %d cairn-desk tar.gz archives, want 4", n)
	}
	for _, w := range []string{"cairn_", "windows", ".zip", "generate_completions", "tmux 3.2"} {
		if strings.Contains(rb, w) {
			t.Errorf("the cairn-desk formula names %q:\n%s", w, rb)
		}
	}
	for _, w := range []string{"class CairnDesk < Formula", `version "3.0.0"`, `bin.install "cairn-desk"`,
		`assert_match "cairn-desk", shell_output("#{bin}/cairn-desk --version")`} {
		if !strings.Contains(rb, w) {
			t.Errorf("formula lacks %q:\n%s", w, rb)
		}
	}
	// cairn-desk --version prints "cairn-desk <version>", which the test matches.
	if !strings.Contains(read(t, filepath.Join("..", "cmd", "cairn-desk", "main.go")), `say(stdout, "cairn-desk", version)`) {
		t.Error("cmd/cairn-desk --version no longer prints \"cairn-desk <version>\"")
	}
	var keep []string
	for _, l := range strings.Split(read(t, sums), "\n") {
		if !strings.HasSuffix(l, "cairn-desk_darwin_arm64.tar.gz") {
			keep = append(keep, l)
		}
	}
	cut := filepath.Join(t.TempDir(), "sums")
	write(t, cut, strings.Join(keep, "\n"), 0o644)
	if out, err := exec.Command("sh", filepath.Join("homebrew", "formula.sh"), "3.0.0", cut, "cairn-desk").CombinedOutput(); err == nil {
		t.Fatalf("a missing cairn-desk archive rendered:\n%s", out)
	}
	if out, err := exec.Command("sh", filepath.Join("homebrew", "formula.sh"), "3.0.0", cut).CombinedOutput(); err != nil {
		t.Fatalf("cairn's formula needs cairn-desk's archive: %v\n%s", err, out)
	}
}

// TestReleaseNamesAgree: goreleaser's archive name, install.sh and the
// formula agree on cairn_<os>_<arch>.tar.gz, the version lands where
// --version reads it, and only linux and darwin on amd64 and arm64 are
// built (spec v3 §9.1). cairn-desk is a second build and archive set
// (linux, darwin, windows; zip on windows) that leaves cairn's alone.
func TestReleaseNamesAgree(t *testing.T) {
	gr := read(t, filepath.Join("..", ".goreleaser.yaml"))
	for _, w := range []string{"version: 2", `name_template: "{{ .ProjectName }}_{{ .Os }}_{{ .Arch }}"`, "formats: [tar.gz]",
		"goos: [linux, darwin]", "goarch: [amd64, arm64]", "-X github.com/mrqwer/cairn/v4/internal/cli.Version={{ .Version }}",
		"name_template: checksums.txt", "algorithm: sha256", "sboms:", "cmd: cosign", "artifacts: checksum", "draft: true", "project_name: cairn",
		"main: ./cmd/cairn", "CGO_ENABLED=0", "- LICENSE"} {
		if !strings.Contains(gr, w) {
			t.Errorf(".goreleaser.yaml lacks %q", w)
		}
	}
	for _, w := range []string{"main: ./cmd/cairn-desk", "binary: cairn-desk", "goos: [linux, darwin, windows]",
		"-X main.version={{ .Version }}", "ids: [cairn]", "ids: [cairn-desk]", `name_template: "cairn-desk_{{ .Os }}_{{ .Arch }}"`,
		"format_overrides:\n      - goos: windows\n        formats: [zip]", "- docs/guide/desk.md", "- docs/guide/hub.md"} {
		if !strings.Contains(gr, w) {
			t.Errorf(".goreleaser.yaml lacks %q", w)
		}
	}
	if !strings.Contains(read(t, filepath.Join("..", "cmd", "cairn-desk", "main.go")), "\nvar version = ") {
		t.Error("cmd/cairn-desk has no main.version for the ldflags")
	}
	if strings.Contains(gr, "\t") {
		t.Error(".goreleaser.yaml has a tab")
	}
	if !strings.Contains(read(t, filepath.Join("..", "install.sh")), `asset="${tool}_${os}_${arch}.tar.gz"`) {
		t.Error("install.sh names the archive differently")
	}
	if !strings.Contains(read(t, filepath.Join("homebrew", "formula.sh")), `"${prog}_$1.tar.gz"`) {
		t.Error("formula.sh names the archive differently")
	}
	if !strings.Contains(read(t, filepath.Join("..", "install.ps1")), `$asset = "cairn-desk_windows_$arch.zip"`) {
		t.Error("install.ps1 names the archive differently")
	}
	for _, f := range []string{"LICENSE", "README.md", "docs/guide", "docs/guide/desk.md", "docs/guide/hub.md"} {
		if _, err := os.Stat(filepath.Join("..", f)); err != nil {
			t.Errorf("archived file %s: %v", f, err)
		}
	}
}

// TestWorkflowsPinned: every action of every workflow is pinned by a full
// commit sha with its version as a comment; release tools by version.
func TestWorkflowsPinned(t *testing.T) {
	uses := regexp.MustCompile(`(?m)^\s*(?:-\s*)?uses:\s*(\S+)(.*)$`)
	pinned := regexp.MustCompile(`^[\w.-]+/[\w./-]+@[0-9a-f]{40}$`)
	fs, _ := filepath.Glob(filepath.Join("..", ".github", "workflows", "*.yml"))
	if len(fs) < 2 {
		t.Fatalf("workflows %v", fs)
	}
	for _, f := range fs {
		for _, m := range uses.FindAllStringSubmatch(read(t, f), -1) {
			if !pinned.MatchString(m[1]) || !regexp.MustCompile(`#\s*v\d`).MatchString(m[2]) {
				t.Errorf("%s: %s%s is not pinned by commit with a version comment", f, m[1], m[2])
			}
		}
	}
	rel := read(t, filepath.Join("..", ".github", "workflows", "release.yml"))
	for _, m := range regexp.MustCompile(`go install (\S+)`).FindAllStringSubmatch(rel, -1) {
		if !regexp.MustCompile(`@v\d+\.\d+\.\d+$`).MatchString(m[1]) {
			t.Errorf("release tool %s is not pinned by version", m[1])
		}
	}
	for _, w := range []string{`tags: ["v*"]`, "id-token: write", "goreleaser release --clean", "packaging/homebrew/formula.sh", "HOMEBREW_TAP_TOKEN",
		`dist/checksums.txt cairn > cairn.rb`, `dist/checksums.txt cairn-desk > cairn-desk.rb`,
		"cp cairn-desk.rb tap/Formula/cairn-desk.rb", "git add Formula/cairn.rb Formula/cairn-desk.rb"} {
		if !strings.Contains(rel, w) {
			t.Errorf("release.yml lacks %q", w)
		}
	}
	if strings.Contains(rel, "${{ github.event.release.tag_name }}\"") || regexp.MustCompile(`run:.*\$\{\{`).MatchString(rel) {
		t.Error("release.yml expands an expression inside a run script (use env)")
	}
}

// TestReadmeImagesFromDemo: the README shows only images made from
// cairn system demo data (docs/img/demo-*.png by TestDemoShots, the hero
// GIF by docs/demo.tape) besides status badges, and each exists; its
// relative links resolve; the tape writes where the README looks.
// Status badges are the only images from elsewhere: GitHub's own workflow
// badge and shields.io's for this repository.
var badge = regexp.MustCompile(`^https://(github\.com/mrqwer/cairn/actions/workflows/[a-z]+\.yml/badge\.svg|img\.shields\.io/github/[a-z/]+/mrqwer/cairn)$`)

func TestReadmeImagesFromDemo(t *testing.T) {
	md := read(t, filepath.Join("..", "README.md"))
	imgs := regexp.MustCompile(`!\[[^\]]*\]\(([^)]+)\)|<img[^>]+src="([^"]+)"`).FindAllStringSubmatch(md, -1)
	if len(imgs) == 0 {
		t.Fatal("no image")
	}
	for _, m := range imgs {
		src := m[1] + m[2]
		if badge.MatchString(src) {
			continue
		}
		if !regexp.MustCompile(`^docs/img/demo-[a-z0-9-]+\.(png|gif)$`).MatchString(src) {
			t.Errorf("image %s is not from the demo (docs/img/demo-*.png)", src)
		}
		if _, err := os.Stat(filepath.Join("..", src)); err != nil {
			t.Errorf("image %s: %v", src, err)
		}
	}
	if !strings.Contains(read(t, filepath.Join("..", "docs", "demo.tape")), "\nOutput docs/img/demo-terminal.gif\n") {
		t.Error("docs/demo.tape does not write docs/img/demo-terminal.gif")
	}
	for _, m := range regexp.MustCompile(`\]\(([^)#:]+)(#[^)]*)?\)`).FindAllStringSubmatch(md, -1) {
		if _, err := os.Stat(filepath.Join("..", m[1])); err != nil {
			t.Errorf("link %s: %v", m[1], err)
		}
	}
}

// TestAURPackage: pkgbuild.sh renders the AUR cairn-cli-bin PKGBUILD and its
// .SRCINFO with the linux archives' sha256 from checksums.txt, refuses a
// missing archive or a bad version, and (where makepkg exists) the
// .SRCINFO is the one makepkg prints for the PKGBUILD.
func TestAURPackage(t *testing.T) {
	rel := release(t)
	sums := filepath.Join(rel, "checksums.txt")
	out := t.TempDir()
	if b, err := exec.Command("sh", filepath.Join("aur", "pkgbuild.sh"), "v3.0.0", sums, out).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	pkg, src := read(t, filepath.Join(out, "PKGBUILD")), read(t, filepath.Join(out, ".SRCINFO"))
	sha := map[string]string{}
	for _, l := range strings.Split(read(t, sums), "\n") {
		if f := strings.Fields(l); len(f) == 2 {
			sha[f[1]] = f[0]
		}
	}
	base := "https://github.com/mrqwer/cairn/releases/download/v$pkgver/"
	for arch, file := range map[string]string{"x86_64": "cairn_linux_amd64.tar.gz", "aarch64": "cairn_linux_arm64.tar.gz"} {
		for _, w := range []string{
			`source_` + arch + `=("cairn-$pkgver-` + arch + `.tar.gz::` + base + file + `")`,
			`sha256sums_` + arch + `=('` + sha[file] + `')`,
		} {
			if !strings.Contains(pkg, w) {
				t.Errorf("PKGBUILD lacks %s:\n%s", w, pkg)
			}
		}
		if w := "\tsha256sums_" + arch + " = " + sha[file] + "\n"; !strings.Contains(src, w) {
			t.Errorf(".SRCINFO lacks %q:\n%s", w, src)
		}
	}
	for _, w := range []string{"pkgname=cairn-cli-bin", "pkgver=3.0.0", "\npkgrel=1\n", "license=('MIT')", "conflicts=('cairn')",
		`install -Dm755 cairn "$pkgdir/usr/bin/cairn"`, `install -Dm644 LICENSE "$pkgdir/usr/share/licenses/$pkgname/LICENSE"`,
		`HOME="$srcdir/home"`, "system completion bash", "system completion zsh", "system completion fish"} {
		if !strings.Contains(pkg, w) {
			t.Errorf("PKGBUILD lacks %q", w)
		}
	}
	if strings.Contains(pkg, "provides=") {
		t.Error("PKGBUILD provides cairn: the AUR's cairn is another program")
	}
	if strings.Contains(pkg, "darwin") {
		t.Error("PKGBUILD names a darwin archive")
	}
	if mp, err := exec.LookPath("makepkg"); err == nil && os.Getuid() != 0 {
		cmd := exec.Command(mp, "--printsrcinfo")
		cmd.Dir = out
		b, err := cmd.Output()
		if err != nil {
			t.Fatalf("makepkg --printsrcinfo: %v", err)
		}
		if string(b) != src {
			t.Errorf(".SRCINFO differs from makepkg --printsrcinfo:\n--- rendered\n%s\n--- makepkg\n%s", src, b)
		}
	}
	cut := filepath.Join(t.TempDir(), "sums")
	write(t, cut, strings.Join(strings.Split(read(t, sums), "\n")[1:], "\n"), 0o644) // linux_amd64 is the first line
	if b, err := exec.Command("sh", filepath.Join("aur", "pkgbuild.sh"), "3.0.0", cut, t.TempDir()).CombinedOutput(); err == nil {
		t.Fatalf("a missing archive rendered:\n%s", b)
	}
	if b, err := exec.Command("sh", filepath.Join("aur", "pkgbuild.sh"), "3.0.0-rc1", sums, t.TempDir()).CombinedOutput(); err == nil {
		t.Fatalf("a version makepkg refuses (a hyphen) rendered:\n%s", b)
	}
	rel2 := t.TempDir()
	if b, err := exec.Command("sh", filepath.Join("aur", "pkgbuild.sh"), "3.0.0", sums, rel2, "2").CombinedOutput(); err != nil {
		t.Fatalf("pkgrel 2: %v\n%s", err, b)
	}
	if !strings.Contains(read(t, filepath.Join(rel2, "PKGBUILD")), "\npkgrel=2\n") || !strings.Contains(read(t, filepath.Join(rel2, ".SRCINFO")), "\tpkgrel = 2\n") {
		t.Error("pkgrel 2 is not in PKGBUILD and .SRCINFO")
	}
	if b, err := exec.Command("sh", filepath.Join("aur", "pkgbuild.sh"), "3.0.0", sums, t.TempDir(), "0").CombinedOutput(); err == nil {
		t.Fatalf("pkgrel 0 rendered:\n%s", b)
	}
}

// releaseMajor is the major version the releases are tagged with (spec v3:
// v3.0.0 first). Bump it together with the module path.
const releaseMajor = 4

// TestModulePathMatchesMajor: Go accepts a vN tag (N ≥ 2) only for a
// module path ending in /vN, so go install …@latest installs the release
// only then; the ldflags, the justfile and the install lines use that path.
func TestModulePathMatchesMajor(t *testing.T) {
	m := regexp.MustCompile(`(?m)^module (\S+)$`).FindStringSubmatch(read(t, filepath.Join("..", "go.mod")))
	if m == nil {
		t.Fatal("go.mod has no module line")
	}
	mod := m[1]
	if want := fmt.Sprintf("github.com/mrqwer/cairn/v%d", releaseMajor); mod != want {
		t.Fatalf("module %s, want %s for v%d.x tags", mod, want, releaseMajor)
	}
	for f, w := range map[string]string{
		".goreleaser.yaml":      "-X " + mod + "/internal/cli.Version=",
		"justfile":              "-X " + mod + "/internal/cli.Version=",
		"README.md":             "go install " + mod + "/cmd/cairn@latest",
		"docs/guide/install.md": "go install " + mod + "/cmd/cairn@latest",
	} {
		if !strings.Contains(read(t, filepath.Join("..", f)), w) {
			t.Errorf("%s lacks %q", f, w)
		}
	}
}
