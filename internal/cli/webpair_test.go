package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/web"
)

func TestWebPairCmd(t *testing.T) {
	dir, _ := wsTestEnv(t)
	out, _, err := runSplit(t, "web", "pair")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`pairing code: (\d{3}) (\d{3}) \(5 minutes\)`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("output %q", out)
	}
	code := m[1] + m[2]
	p := web.PairFile(webDirs(t))
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", fi, err)
	}
	b, _ := os.ReadFile(p)
	var f struct {
		SHA string `json:"sha256"`
		Exp string `json:"expires"`
		T   int    `json:"tries"`
	}
	if err := json.Unmarshal(b, &f); err != nil || len(f.SHA) != 64 || f.Exp == "" || strings.Contains(string(b), code) {
		t.Errorf("file %s (%v)", b, err)
	}
	if strings.Contains(out, "https://") {
		t.Errorf("a URL without ui.web.origin: %q", out)
	}
	// Nothing in the state dir (history) holds the code.
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, _ error) error {
		if d != nil && !d.IsDir() && path != p {
			if b, _ := os.ReadFile(path); strings.Contains(string(b), code) {
				t.Errorf("code written to %s", path)
			}
		}
		return nil
	})
	// With ui.web.origin the URL to open is printed.
	cfg := filepath.Join(dir, "config", "cairn", "cairn.toml")
	_ = os.MkdirAll(filepath.Dir(cfg), 0o755)
	_ = os.WriteFile(cfg, []byte("[ui.web]\norigin = \"https://box.ts.net\"\n"), 0o644)
	out, _, err = runSplit(t, "web", "pair")
	if err != nil || !strings.Contains(out, "https://box.ts.net") {
		t.Errorf("%v %q", err, out)
	}
}
