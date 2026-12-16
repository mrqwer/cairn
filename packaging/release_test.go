package packaging

import (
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
		if len(f) != 2 {
			continue
		}
		u := `url "https://github.com/mrqwer/cairn/releases/download/v3.0.0/` + f[1] + `"` + "\n      sha256 \"" + f[0] + `"`
		if !strings.Contains(rb, u) {
			t.Errorf("formula lacks %s:\n%s", u, rb)
		}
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
}

// TestReleaseNamesAgree: goreleaser's archive name, install.sh and the
// formula agree on cairn_<os>_<arch>.tar.gz, the version lands where
// --version reads it, and only linux and darwin on amd64 and arm64 are
// built (spec v3 §9.1).
func TestReleaseNamesAgree(t *testing.T) {
	gr := read(t, filepath.Join("..", ".goreleaser.yaml"))
	for _, w := range []string{"version: 2", `name_template: "{{ .ProjectName }}_{{ .Os }}_{{ .Arch }}"`, "formats: [tar.gz]",
		"goos: [linux, darwin]", "goarch: [amd64, arm64]", "-X github.com/mrqwer/cairn/internal/cli.Version={{ .Version }}",
		"name_template: checksums.txt", "algorithm: sha256", "sboms:", "cmd: cosign", "artifacts: checksum", "draft: true", "project_name: cairn",
		"main: ./cmd/cairn", "CGO_ENABLED=0"} {
		if !strings.Contains(gr, w) {
			t.Errorf(".goreleaser.yaml lacks %q", w)
		}
	}
	if strings.Contains(gr, "\t") {
		t.Error(".goreleaser.yaml has a tab")
	}
	if !strings.Contains(read(t, filepath.Join("..", "install.sh")), `asset="cairn_${os}_${arch}.tar.gz"`) {
		t.Error("install.sh names the archive differently")
	}
	if !strings.Contains(read(t, filepath.Join("homebrew", "formula.sh")), `"cairn_$1.tar.gz"`) {
		t.Error("formula.sh names the archive differently")
	}
	for _, f := range []string{"README.md", "docs/guide"} {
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
	for _, w := range []string{`tags: ["v*"]`, "id-token: write", "goreleaser release --clean", "packaging/homebrew/formula.sh", "HOMEBREW_TAP_TOKEN"} {
		if !strings.Contains(rel, w) {
			t.Errorf("release.yml lacks %q", w)
		}
	}
	if strings.Contains(rel, "${{ github.event.release.tag_name }}\"") || regexp.MustCompile(`run:.*\$\{\{`).MatchString(rel) {
		t.Error("release.yml expands an expression inside a run script (use env)")
	}
}

// TestReadmeImagesFromDemo: the README shows only images made from
// cairn system demo data (docs/img/demo-*.png, by TestDemoShots), and
// each exists; its relative links resolve.
func TestReadmeImagesFromDemo(t *testing.T) {
	md := read(t, filepath.Join("..", "README.md"))
	imgs := regexp.MustCompile(`!\[[^\]]*\]\(([^)]+)\)|<img[^>]+src="([^"]+)"`).FindAllStringSubmatch(md, -1)
	if len(imgs) == 0 {
		t.Fatal("no image")
	}
	for _, m := range imgs {
		src := m[1] + m[2]
		if !regexp.MustCompile(`^docs/img/demo-[a-z0-9-]+\.(png|gif)$`).MatchString(src) {
			t.Errorf("image %s is not from the demo (docs/img/demo-*.png)", src)
		}
		if _, err := os.Stat(filepath.Join("..", src)); err != nil {
			t.Errorf("image %s: %v", src, err)
		}
	}
	for _, m := range regexp.MustCompile(`\]\(([^)#:]+)(#[^)]*)?\)`).FindAllStringSubmatch(md, -1) {
		if _, err := os.Stat(filepath.Join("..", m[1])); err != nil {
			t.Errorf("link %s: %v", m[1], err)
		}
	}
}
