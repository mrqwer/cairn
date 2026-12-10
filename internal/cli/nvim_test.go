package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNvimInstallPathUninstall(t *testing.T) {
	dir := hostTestEnv(t)
	plugin := filepath.Join(dir, "data/cairn/nvim")
	if out := mustRun(t, "", "nvim", "path"); out != plugin+"\n" {
		t.Fatalf("path %q", out)
	}
	out := mustRun(t, "", "nvim", "install", "--dry-run")
	if !strings.Contains(out, "would create  "+filepath.Join(plugin, "lua/cairn/init.lua")) {
		t.Fatalf("dry run:\n%s", out)
	}
	if _, err := os.Stat(plugin); !os.IsNotExist(err) {
		t.Fatal("dry run wrote")
	}
	out = mustRun(t, "", "nvim", "install")
	for _, want := range []string{"create  " + filepath.Join(plugin, "lua/cairn/init.lua"),
		`{ dir = "` + plugin + `", config = function() require("cairn").setup() end },`,
		`vim.opt.rtp:append("` + plugin + `")`} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
	if out := mustRun(t, "", "nvim", "install"); !strings.Contains(out, "up to date") {
		t.Fatalf("second install:\n%s", out)
	}
	writeFile(t, filepath.Join(plugin, "mine.txt"), "x")
	out = mustRun(t, "", "nvim", "uninstall")
	if !strings.Contains(out, "removed "+filepath.Join(plugin, "lua/cairn/init.lua")) ||
		!strings.Contains(out, "kept "+filepath.Join(plugin, "mine.txt")) || !strings.Contains(out, "require(\"cairn\")") {
		t.Fatalf("uninstall:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(plugin, "lua")); !os.IsNotExist(err) {
		t.Fatal("lua dir left")
	}
	if out := mustRun(t, "", "nvim", "uninstall"); !strings.Contains(out, "nothing to remove") {
		t.Fatalf("third:\n%s", out)
	}
}
