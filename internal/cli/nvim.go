package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/nvim"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

func newNvimCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "nvim",
		Short: "Neovim plugin: install it into cairn's data directory, print its path, remove it",
	}
	cmd.AddCommand(newNvimInstallCmd(), newNvimUninstallCmd(), newNvimPathCmd())
	return cmd
}

func nvimDir() (string, error) {
	d, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return "", err
	}
	return nvim.Dir(d), nil
}

// nvimLines prints the one line a Neovim config needs.
func nvimLines(w io.Writer, dir string) {
	q := strconv.Quote(dir)
	_, _ = fmt.Fprintf(w, "Add one line to your Neovim config (cairn never edits it). With lazy.nvim, in a spec list:\n"+
		"  { dir = %s, config = function() require(\"cairn\").setup() end },\n"+
		"Without a plugin manager, in init.lua:\n"+
		"  vim.opt.rtp:append(%s); require(\"cairn\").setup()\n"+
		"Then check with: cairn doctor nvim\n", q, q)
}

func newNvimInstallCmd() *cobra.Command {
	var dry bool
	cmd := &cobra.Command{
		Use:   "install",
		Short: "Write the plugin's Lua files to <data>/cairn/nvim (only there) and print the line to add",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := nvimDir()
			if err != nil {
				return err
			}
			cs, err := nvim.Plan(dir)
			if !dry && err == nil {
				cs, err = nvim.Install(dir)
			}
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			changed := 0
			for _, c := range cs {
				if c.Kind == nvim.KindSame {
					continue
				}
				changed++
				verb := c.Kind
				if dry {
					verb = "would " + verb
				}
				_, _ = fmt.Fprintf(out, "%s  %s\n", verb, filepath.Join(dir, filepath.FromSlash(c.Rel)))
			}
			if changed == 0 {
				_, _ = fmt.Fprintf(out, "up to date: %s\n", dir)
			}
			if !dry {
				nvimLines(out, dir)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dry, "dry-run", false, "print what would be written, write nothing")
	return cmd
}

func newNvimUninstallCmd() *cobra.Command {
	var dry bool
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Remove the plugin's files from <data>/cairn/nvim (other files there are kept)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := nvimDir()
			if err != nil {
				return err
			}
			removed, kept, err := nvim.Uninstall(dir, dry)
			out := cmd.OutOrStdout()
			verb := "removed"
			if dry {
				verb = "would remove"
			}
			if err != nil {
				// Say what is already gone before the error.
				for _, f := range removed {
					_, _ = fmt.Fprintf(out, "%s %s\n", verb, filepath.Join(dir, filepath.FromSlash(f)))
				}
				return err
			}
			if len(removed) == 0 {
				_, _ = fmt.Fprintln(out, "nothing to remove")
			}
			for _, f := range removed {
				_, _ = fmt.Fprintf(out, "%s %s\n", verb, filepath.Join(dir, filepath.FromSlash(f)))
			}
			for _, f := range kept {
				_, _ = fmt.Fprintf(out, "kept %s (not cairn's)\n", filepath.Join(dir, filepath.FromSlash(f)))
			}
			if len(removed) > 0 {
				_, _ = fmt.Fprintln(out, `Also delete the line that loads it from your Neovim config (the one with require("cairn")).`)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dry, "dry-run", false, "print what would be removed, remove nothing")
	return cmd
}

func newNvimPathCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "path",
		Short: "Print the plugin directory (for a plugin spec's dir)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := nvimDir()
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), dir)
			return err
		},
	}
}

// Seams of the Neovim doctor row.
var (
	nvimLookPath = exec.LookPath
	nvimVersion  = nvim.RunVersion
)

// nvimCheck is the doctor row "Neovim" (it only reads: nvim --version and
// the marker the plugin's setup() writes).
func nvimCheck() doctor.Check {
	d, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return check{nvim.ID, nvim.Title, func(context.Context) doctor.Result {
			return doctor.Result{Status: doctor.Unknown, Evidence: err.Error()}
		}}
	}
	return nvim.Check{Dirs: d, LookPath: nvimLookPath, Version: nvimVersion}
}
