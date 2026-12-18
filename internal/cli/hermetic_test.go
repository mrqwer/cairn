package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// TestHermeticHome: the test binary never resolves cairn's directories
// below the developer's real HOME, so no test reads their transcripts or
// writes their cache (cairn doctor's secrets row scans transcripts).
func TestHermeticHome(t *testing.T) {
	if realHome == "" {
		t.Skip("HOME was not set")
	}
	d, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{d.Home, d.Cache, d.Config, d.Data, d.State} {
		if p == realHome || strings.HasPrefix(p, realHome+string(filepath.Separator)) {
			t.Fatalf("%s is below the real HOME %s", p, realHome)
		}
	}
	tmp := os.TempDir()
	if !strings.HasPrefix(d.Cache, tmp) {
		t.Fatalf("cache %s is not under the test's TMPDIR %s", d.Cache, tmp)
	}
}
