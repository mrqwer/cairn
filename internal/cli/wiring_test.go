package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/plan"
)

func TestCheckSelfPath(t *testing.T) {
	for _, ok := range []string{"/usr/local/bin/cairn", "/opt/cairn-1.0/bin/cairn_x"} {
		if err := plan.CheckSelfPath(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"/opt/my apps/cairn", "/opt/x\tcairn", "/opt/100%/cairn", `/opt/"q"/cairn`,
		"/opt/'q'/cairn", `/opt/a\b/cairn`, "/opt/$HOME/cairn", "/opt/`x`/cairn", "/opt/a;b/cairn", "/opt/a\nb/cairn"} {
		if err := plan.CheckSelfPath(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	old := exePath
	t.Cleanup(func() { exePath = old })
	dir := t.TempDir()
	bin := filepath.Join(dir, "my cairn")
	if err := os.WriteFile(bin, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	exePath = func() (string, error) { return bin, nil }
	if _, err := selfPath(); err == nil || !strings.Contains(err.Error(), "cannot be used in unit files") {
		t.Fatalf("selfPath: %v", err)
	}
}
