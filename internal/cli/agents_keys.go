package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/agents/approval"
	"github.com/mrqwer/cairn/v4/internal/view"
)

// newAgentsKeysCmd is "agent keys": press one allowed key (view.KeyAllow)
// in a conversation's live pane, for a prompt menu or an interrupt.
func newAgentsKeysCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "keys <id|name> <key>",
		Short:   "Press one key (" + strings.Join(view.KeyAllow, " ") + ") in a conversation's pane",
		Example: "  cairn agent keys 01J9 Enter\n  cairn agent keys 01J9 2",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			key := args[1]
			// Before anything else: a key outside the list never reaches tmux.
			if !view.PaneKeyOK(key) {
				return fmt.Errorf("key %q: want one of %s", view.Safe(key), strings.Join(view.KeyAllow, " "))
			}
			e, err := loadAgents()
			if err != nil {
				return err
			}
			c, err := e.resolve(args[0])
			if err != nil {
				return err
			}
			pane, err := livePane(cmd, c.ID)
			if errors.Is(err, approval.ErrChanged) {
				return refuse(cmd, err)
			}
			if err != nil {
				return err
			}
			g := approval.Guard{Dir: e.store.Root.Path(e.store.Dir + "/approve"), ID: c.ID}
			err = g.Locked(ctxOf(cmd), func() error { return pane.Keys(ctxOf(cmd), key) })
			if errors.Is(err, approval.ErrChanged) {
				return refuse(cmd, err)
			}
			if err != nil {
				return err
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "sent %s to %s\n", key, view.Safe(convTitle(c)))
			return nil
		},
	}
}
