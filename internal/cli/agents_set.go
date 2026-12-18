package cli

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/agents/profile"
	"github.com/mrqwer/cairn/v4/internal/ui"
)

// newAgentsSetCmd is agent set (spec §3.4): a conversation's own profile
// and model, kept in its curated overlay (one undoable history event) and
// used from its next launch or resume on.
func newAgentsSetCmd() *cobra.Command {
	var prof, model string
	var revs []string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "set <id|name> [--profile P] [--model M]",
		Short: "Set a conversation's profile or model (from its next resume; undoable)",
		Example: "  cairn agent set 01J9 --profile careful\n" +
			"  cairn agent set \"fix login\" --model opus\n" +
			"  cairn agent set 01J9 --model ''   # back to the profile's model",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			setProf, setModel := cmd.Flags().Changed("profile"), cmd.Flags().Changed("model")
			if !setProf && !setModel {
				return errors.New("nothing to set: give --profile, --model or both")
			}
			if err := checkProfileFlag(prof); err != nil {
				return err
			}
			if model != "" {
				if err := profile.CheckValue(model); err != nil {
					return fmt.Errorf("--model %s", err)
				}
			}
			e, err := loadAgents()
			if err != nil {
				return err
			}
			cs, release, err := e.lockResolve(args, revs)
			if err != nil {
				return err
			}
			defer release()
			c := cs[0]
			if setProf && prof != "" {
				ps, _, err := e.loadProfiles()
				if err != nil {
					return err
				}
				if _, ok := ps[prof]; !ok {
					names := make([]string, 0, len(ps))
					for n := range ps {
						names = append(names, n)
					}
					sort.Strings(names)
					return fmt.Errorf("unknown profile %q (defined: %s in %s)", prof, orNone(strings.Join(names, ", ")), profile.Path(e.dirs))
				}
			}
			if setModel && model != "" {
				a, ok := e.adapter(c.Tool)
				if !ok {
					return fmt.Errorf("no adapter for tool %q", c.Tool)
				}
				if len(a.ProfileFlags["model"]) == 0 {
					return fmt.Errorf("%s takes no model setting (its adapter maps no model flag)", c.Tool)
				}
				if err := profile.Check(a, withModel(profile.Profile{Name: "--model"}, a.Name, model)); err != nil {
					return err
				}
			}
			ed, err := e.curatedEdit(c.ID, func(cu *conv.Curated) {
				if setProf {
					cu.Profile = &prof
				}
				if setModel {
					cu.Model = model
				}
			})
			if err != nil {
				return err
			}
			var parts []string
			if setProf {
				parts = append(parts, "profile "+orDefault(prof))
			}
			if setModel {
				parts = append(parts, "model "+orDefault(model))
			}
			what := strings.Join(parts, ", ")
			lastEvent = ""
			if err := commitEdits(e.dirs, "agents.set", fmt.Sprintf("set %s of agent %s", what, convTitle(c)), []fileEdit{ed}); err != nil {
				return err
			}
			if asJSON {
				got, _, _ := e.store.Get(c.ID)
				return writeJSON(cmd.OutOrStdout(), struct {
					ID      string `json:"id"`
					Profile string `json:"profile"`
					Model   string `json:"model"`
					Rev     string `json:"rev"`
					Event   string `json:"event,omitempty"`
				}{c.ID, got.Profile, got.Model, conv.Rev(got), lastEvent})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: %s; applies on its next resume (cairn agent open %s; cairn undo reverts)\n",
				convTitle(c), ui.SafeLine(what), c.ID)
			return err
		},
	}
	cmd.Flags().StringVar(&prof, "profile", "", "its own profile ('': the task's or project's)")
	cmd.Flags().StringVar(&model, "model", "", "its own model, over the profile's ('': none)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	_ = cmd.Flags().MarkHidden("json")
	addExpectRev(cmd, &revs)
	return cmd
}

func orDefault(s string) string {
	if s == "" {
		return "default"
	}
	return s
}
