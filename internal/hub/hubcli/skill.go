package hubcli

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
)

// Skill is the cairn-handoff Agent Skill (SKILL.md): the handoff workflow rules for an agent.
//
//go:embed skill/SKILL.md
var Skill []byte

// SkillPaths are where InstallSkill writes under a project folder: Claude Code's and the
// open standard's skill folders.
var SkillPaths = []string{
	filepath.Join(".claude", "skills", "cairn-handoff", "SKILL.md"),
	filepath.Join(".agents", "skills", "cairn-handoff", "SKILL.md"),
}

// InstallSkill writes Skill to every SkillPaths under dir and returns the files written. A
// file there with other content is left alone (an error naming it) unless force; nothing is
// written then.
func InstallSkill(dir string, force bool) ([]string, error) {
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", dir)
	}
	var out []string
	for _, rel := range SkillPaths {
		p := filepath.Join(dir, rel)
		b, err := os.ReadFile(p)
		switch {
		case err == nil && !bytes.Equal(b, Skill) && !force:
			return nil, fmt.Errorf("%s exists and differs from cairn's skill; --force replaces it", p)
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return nil, err
		}
		out = append(out, p)
	}
	for _, p := range out {
		if err := writeFile(p, Skill); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// writeFile writes b to p atomically (0644, folders 0755).
func writeFile(p string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".skill.tmp*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(b)
	if err == nil {
		err = tmp.Chmod(0o644)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), p)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

func newSkillCmd(env Env) *cobra.Command {
	var dir string
	var force bool
	cmd := &cobra.Command{
		Use:   "skill [--install DIR]",
		Short: "Print the cairn-handoff Agent Skill, or --install it into a project (.claude/skills and .agents/skills)",
		Example: `  handoff skill                    # print SKILL.md
  handoff skill --install .        # this project: .claude/skills/cairn-handoff/SKILL.md and .agents/skills/…`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if dir == "" {
				if force {
					return errors.New("--force goes with --install DIR")
				}
				_, err := cmd.OutOrStdout().Write(Skill)
				return err
			}
			ps, err := InstallSkill(dir, force)
			if err != nil {
				return err
			}
			for _, p := range ps {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "wrote %s\n", p)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "agents started in %s now load the cairn-handoff skill; the tools come from %s mcp once you joined a hub\n", dir, env.prog())
			return err
		},
	}
	cmd.Flags().StringVar(&dir, "install", "", "write the skill under this project folder")
	cmd.Flags().BoolVar(&force, "force", false, "replace a SKILL.md there that differs")
	return cmd
}
