package cli

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// Every group command (subcommands, no run of its own) refuses an unknown
// subcommand with an error; alone it still shows its help.
func TestGroupCommandsRefuseUnknown(t *testing.T) {
	hostTestEnv(t)
	var groups [][]string
	var walk func(c *cobra.Command, path []string)
	walk = func(c *cobra.Command, path []string) {
		if c.Annotations[annGroup] != "" {
			groups = append(groups, path)
		}
		for _, sub := range c.Commands() {
			walk(sub, append(append([]string(nil), path...), sub.Name()))
		}
	}
	walk(NewRootCmd(), nil)
	for _, must := range []string{"project window", "config", "system", "task", "agent", "project", "system tmux"} {
		found := false
		for _, g := range groups {
			found = found || strings.Join(g, " ") == must
		}
		if !found {
			t.Errorf("%q is not a strict group", must)
		}
	}
	for _, g := range groups {
		name := strings.Join(g, " ")
		t.Run(name, func(t *testing.T) {
			out, err := runHost(t, "", append(g, "bogus-sub")...)
			if err == nil || !strings.Contains(err.Error(), `unknown command "bogus-sub"`) {
				t.Fatalf("%s bogus-sub: %v\n%s", name, err, out)
			}
			out, err = runHost(t, "", g...)
			if err != nil || !strings.Contains(out, "Usage:") {
				t.Fatalf("%s alone: %v\n%s", name, err, out)
			}
		})
	}
	for _, args := range [][]string{{"config", "apply"}, {"system", "nvim"}, {"task", "record"}, {"project", "window", "bogus"}} {
		if _, err := runHost(t, "", args...); err == nil || !strings.Contains(err.Error(), "unknown command") {
			t.Errorf("%q: %v", args, err)
		}
	}
}
