package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNvimInstallPathUninstall(t *testing.T) {
	dir := hostTestEnv(t)
	plugin := filepath.Join(dir, "data/cairn/nvim")
	if out := mustRun(t, "", "system", "nvim", "path"); out != plugin+"\n" {
		t.Fatalf("path %q", out)
	}
	out := mustRun(t, "", "system", "nvim", "install", "--dry-run")
	if !strings.Contains(out, "would create  "+filepath.Join(plugin, "lua/cairn/init.lua")) {
		t.Fatalf("dry run:\n%s", out)
	}
	if _, err := os.Stat(plugin); !os.IsNotExist(err) {
		t.Fatal("dry run wrote")
	}
	out = mustRun(t, "", "system", "nvim", "install")
	for _, want := range []string{"create  " + filepath.Join(plugin, "lua/cairn/init.lua"),
		`{ dir = "` + plugin + `", config = function() require("cairn").setup() end },`,
		`vim.opt.rtp:append("` + plugin + `")`} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
	if out := mustRun(t, "", "system", "nvim", "install"); !strings.Contains(out, "up to date") {
		t.Fatalf("second install:\n%s", out)
	}
	writeFile(t, filepath.Join(plugin, "mine.txt"), "x")
	out = mustRun(t, "", "system", "nvim", "uninstall")
	if !strings.Contains(out, "removed "+filepath.Join(plugin, "lua/cairn/init.lua")) ||
		!strings.Contains(out, "kept "+filepath.Join(plugin, "mine.txt")) || !strings.Contains(out, "require(\"cairn\")") {
		t.Fatalf("uninstall:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(plugin, "lua")); !os.IsNotExist(err) {
		t.Fatal("lua dir left")
	}
	if out := mustRun(t, "", "system", "nvim", "uninstall"); !strings.Contains(out, "nothing to remove") {
		t.Fatalf("third:\n%s", out)
	}
}

func TestDoctorNvimScopeWiring(t *testing.T) {
	dir := hostTestEnv(t)
	oldLook, oldVer := nvimLookPath, nvimVersion
	t.Cleanup(func() { nvimLookPath, nvimVersion = oldLook, oldVer })
	nvimLookPath = func(name string) (string, error) { return "/usr/bin/" + name, nil }
	nvimVersion = func(context.Context, string) (string, error) { return "NVIM v0.13.0\n", nil }
	mustRun(t, "", "system", "nvim", "install")
	out, _ := runHost(t, "", "doctor", "nvim", "--all")
	plugin := filepath.Join(dir, "data/cairn/nvim")
	if !strings.Contains(out, "warn  Neovim  nvim 0.13.0 · plugin in "+plugin+" never loaded by Neovim") ||
		!strings.Contains(out, `fix: add to your Neovim config (lazy.nvim): { dir = "`+plugin+`"`) {
		t.Fatalf("doctor nvim:\n%s", out)
	}
	writeFile(t, filepath.Join(dir, "state/cairn/nvim/loaded.json"), `{"nvim":"0.13.0","plugin":"`+plugin+`","cairn":"/usr/bin/cairn"}`)
	if out, err := runHost(t, "", "doctor", "nvim", "--all"); err != nil || !strings.Contains(out, "ok    Neovim  nvim 0.13.0 · plugin "+plugin) {
		t.Fatalf("doctor nvim: %v\n%s", err, out)
	}
}

func TestNvimUninstallPrintsPartialProgress(t *testing.T) {
	dir := hostTestEnv(t)
	plugin := filepath.Join(dir, "data/cairn/nvim")
	mustRun(t, "", "system", "nvim", "install")
	init := filepath.Join(plugin, "lua/cairn/init.lua")
	if err := os.Remove(init); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "elsewhere.lua"), init); err != nil {
		t.Fatal(err)
	}
	out, err := runHost(t, "", "nvim", "uninstall")
	if err == nil || !strings.Contains(err.Error(), init) {
		t.Fatalf("error %v", err)
	}
	if !strings.Contains(out, "removed "+filepath.Join(plugin, "lua/cairn/cli.lua")) {
		t.Fatalf("partial progress not printed:\n%s", out)
	}
}
