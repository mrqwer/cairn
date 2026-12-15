package cli

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/agents/account"
	"github.com/mrqwer/cairn/internal/harness"
	"github.com/mrqwer/cairn/internal/ui"
)

// harnessSources are the inventory's columns: each tool's own directory
// (when it exists) and every account of claude and codex.
func harnessSources() (mains, accts []harness.Source, home string, err error) {
	e, err := loadAgents()
	if err != nil {
		return nil, nil, "", err
	}
	home = e.dirs.Home
	reg, _, _, rerr := e.registry()
	if rerr != nil {
		reg = account.Registry{}
	}
	for _, tool := range []string{"claude", "codex", "agy"} {
		a, ok := e.adapter(tool)
		if !ok {
			continue
		}
		dir := filepath.Join(home, ".gemini", "config")
		if a.HasAccounts() {
			dir = account.Base(a, home)
		}
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
			continue
		}
		mains = append(mains, harness.Source{Key: tool, Tool: tool, Dir: dir, MCP: filepath.Join(home, ".claude.json")})
		for _, n := range reg[tool] {
			d := account.Dir(e.dirs, tool, n)
			accts = append(accts, harness.Source{Key: tool + "@" + n, Tool: tool, Account: n, Dir: d, MCP: filepath.Join(d, ".claude.json")})
		}
	}
	return mains, accts, home, nil
}

// projectRoot is the directory of a project argument: a declared
// project's root, else an existing directory; "" is the git root of the
// working directory (else the working directory).
func projectRoot(arg string) (string, error) {
	if arg != "" {
		if ws, err := loadWorkspace(); err == nil {
			for _, p := range ws.Projects {
				if p.ID == arg {
					return p.Root, nil
				}
			}
		}
		if fi, err := os.Stat(arg); err == nil && fi.IsDir() {
			return filepath.Abs(arg)
		}
		return "", fmt.Errorf("%s is neither a project (cairn ls) nor a directory", ui.SafeLine(arg))
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for d := cwd; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d, nil
		}
		if d == filepath.Dir(d) {
			return cwd, nil
		}
	}
}

func newConfigLsCmd() *cobra.Command {
	var project string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "ls [--project P] [--json]",
		Short: "What each AI tool is set up with: memory, skills, commands, plugins, MCP servers, cairn's hooks (read-only)",
		Long: "One row per item, one column per tool (an account only when it has entries of its own):\n" +
			"✓ present, ✗ absent, ≠ same name with other content. MCP servers show their program and\n" +
			"the names of their environment variables, never the values. Nothing is run or written.",
		Example: "  cairn config ls\n  cairn config ls --project api",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			mains, accts, _, err := harnessSources()
			if err != nil {
				return err
			}
			root := ""
			if cmd.Flags().Changed("project") {
				if root, err = projectRoot(project); err != nil {
					return err
				}
			}
			inv := harness.Build(mains, accts, root)
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), inv)
			}
			printInventory(cmd, inv)
			return nil
		},
	}
	cmd.Flags().StringVar(&project, "project", "", "also the project's own items (a project id or a directory)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

// cell is s as one safe field of width w (padded, cut with "…").
func cell(s string, w int) string { return ui.Pad(ui.Truncate(ui.SafeLine(s), w), w) }

func printInventory(cmd *cobra.Command, inv harness.Inventory) {
	out := cmd.OutOrStdout()
	if len(inv.Columns) == 0 {
		_, _ = fmt.Fprintln(out, "no AI tool directory found (~/.claude, ~/.codex, ~/.gemini/config)")
		return
	}
	width := func(c harness.Source) int { return max(6, len(c.Key)) }
	head := cell("ITEM", 28)
	for _, c := range inv.Columns {
		head += " " + cell(c.Key, width(c))
	}
	_, _ = fmt.Fprintln(out, strings.TrimRight(head, " "))
	for _, r := range inv.Rows {
		name := r.Kind + " " + r.ID
		if r.Scope == "project" && r.Kind != harness.KindMemory {
			name = "project " + name
		}
		line := cell(name, 28)
		var detail string
		for _, c := range inv.Columns {
			x := r.Cells[c.Key]
			line += " " + cell(x.State, width(c))
			if detail == "" {
				detail = x.Detail
			}
		}
		if detail != "" {
			line += " " + ui.SafeLine(detail)
		}
		if r.Drift != "" {
			line += "  drift: " + ui.SafeLine(r.Drift)
		}
		_, _ = fmt.Fprintln(out, strings.TrimRight(line, " "))
	}
	for _, d := range inv.Drift {
		_, _ = fmt.Fprintln(out, ui.SafeLine("drift: "+d))
	}
}

func newConfigMemoryCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:     "memory [<project>] [--json]",
		Short:   "The memory files every conversation of a project loads, from ~ to its root: lines, ≈ tokens (read-only)",
		Example: "  cairn config memory\n  cairn config memory api",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			mains, _, home, err := harnessSources()
			if err != nil {
				return err
			}
			root, err := projectRoot(optionalArg(args))
			if err != nil {
				return err
			}
			m := harness.BuildMemory(home, mains, root)
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), m)
			}
			out := cmd.OutOrStdout()
			if len(m.Files) == 0 {
				_, _ = fmt.Fprintln(out, ui.SafeLine("no memory file from ~ to "+root))
			}
			for _, f := range m.Files {
				line := fmt.Sprintf("%6d lines %7d tok  ", f.Lines, f.Tokens) + cell(strings.Join(f.Tools, ","), 11) + " " + ui.SafeLine(f.Path)
				if f.Warn != "" {
					line += "  warn: " + ui.SafeLine(f.Warn)
				}
				_, _ = fmt.Fprintln(out, line)
			}
			var totals []string
			for _, t := range slices.Sorted(maps.Keys(m.Totals)) {
				totals = append(totals, fmt.Sprintf("%s ≈ %d tokens", t, m.Totals[t]))
			}
			if len(totals) > 0 {
				_, _ = fmt.Fprintln(out, "loaded per conversation: "+strings.Join(totals, ", "))
			}
			for _, d := range m.Drift {
				_, _ = fmt.Fprintln(out, ui.SafeLine("drift: "+d))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}
