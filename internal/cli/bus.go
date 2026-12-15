package cli

import (
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/agents/account"
	"github.com/mrqwer/cairn/internal/agents/task"
	"github.com/mrqwer/cairn/internal/events"
	"github.com/mrqwer/cairn/internal/history"
	"github.com/mrqwer/cairn/internal/xdg"
)

// FlushChanges announces on the change bus what this process wrote (spec
// v3 §5): main calls it once when the command ends, failed or not. A bus
// that cannot be written is left alone: the surfaces' 1 s poll still sees
// the change.
func FlushChanges() { events.FlushPending() }

// Exec paths (execx.Exec) flush too, on the same runtime dir.
func init() {
	events.SetRuntime(func() (string, error) {
		dirs, err := stateDirs()
		return dirs.Runtime, err
	})
}

// noteHistory notes on the bus what history event e changed: the history
// itself, and by the files it wrote projects, conversations, accounts or
// settings.
func noteHistory(d xdg.Dirs) func(history.Event) {
	below := func(p, dir string) bool { return strings.HasPrefix(p, dir+"/") }
	return func(e history.Event) {
		events.Note(events.ChangeHistory, e.ID)
		if strings.HasPrefix(e.Kind, "config.") {
			events.Note(events.ChangeSettings)
		}
		for _, f := range e.Files {
			switch {
			case below(f.Path, projectsDir(d)):
				events.Note(events.ChangeProject, strings.TrimSuffix(filepath.Base(f.Path), ".toml"))
			case below(f.Path, agentStore(d).CuratedDir()), below(f.Path, task.Dir(d)):
				events.Note(events.ChangeConv)
			case below(f.Path, account.RegistryDir(d)):
				events.Note(events.ChangeAccount)
			case f.Path == filepath.Join(d.Config, "cairn.toml"):
				events.Note(events.ChangeSettings)
			}
		}
	}
}

// newPokeCmd is "cairn system poke <kind> [<id>...]": bump the change bus
// by hand. The tmux hooks cairn installs run "cairn system poke tmux".
func newPokeCmd() *cobra.Command {
	return &cobra.Command{
		Use:       "poke <kind> [<id>...]",
		Short:     "Tell open cairn views that something changed",
		Example:   "  cairn system poke tmux   # also: project window conv account settings ...",
		Args:      cobra.MinimumNArgs(1),
		ValidArgs: events.ChangeKinds,
		RunE: func(cmd *cobra.Command, args []string) error {
			dirs, err := stateDirs()
			if err != nil {
				return err
			}
			if _, err = events.Bump(dirs.Runtime, args[0], args[1:]...); err != nil || args[0] != events.ChangeTmux {
				return err
			}
			return pokeAdopt(cmd)
		},
	}
}
