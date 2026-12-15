package cli

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Annotations the command tree uses for its few verbs (spec ux-v2 §6).
const (
	// annNow marks a hidden old spelling: the value is the current one of
	// this node ("agent" for "agents", "open" for "jump").
	annNow = "cairn.now"
	// annSilent marks a node machines run (tool hooks, agent panes, the
	// login unit): an old spelling there prints no deprecation note.
	annSilent = "cairn.silent"
	// annFooter is printed under a command's help.
	annFooter = "cairn.footer"
	// annModule names the optional module a command belongs to: help
	// lists it only while the module is on (it runs either way).
	annModule = "cairn.module"
)

// annotate sets annotation k of c to v.
func annotate(c *cobra.Command, k, v string) *cobra.Command {
	if c.Annotations == nil {
		c.Annotations = map[string]string{}
	}
	c.Annotations[k] = v
	return c
}

// renamed makes c the name it is now known by; its other words stay.
func renamed(c *cobra.Command, name string) *cobra.Command {
	c.Use = name + strings.TrimPrefix(c.Use, c.Name())
	return c
}

// oldSpelling turns c into a hidden old spelling name of the command now
// spelled now (relative to the same parent; may hold flags such as
// "project import --print"). It keeps working and notes the new spelling.
func oldSpelling(c *cobra.Command, name, now string) *cobra.Command {
	renamed(c, name)
	c.Aliases, c.Hidden = nil, true
	return annotate(c, annNow, now)
}

// silent marks c as run by machines (no deprecation note).
func silent(c *cobra.Command) *cobra.Command { return annotate(c, annSilent, "1") }

// currentSpelling is cmd's command path with every old word replaced by its
// current spelling, and whether any word was old.
func currentSpelling(cmd *cobra.Command) (string, bool) {
	var parts []string
	old := false
	for c := cmd; c != nil; c = c.Parent() {
		name := c.Name()
		if now, ok := c.Annotations[annNow]; ok {
			name, old = now, true
			// "cairn.now --write": the current spelling when that flag is set.
			c.Flags().Visit(func(f *pflag.Flag) {
				if alt, ok := c.Annotations[annNow+" --"+f.Name]; ok {
					name = alt
				}
			})
		}
		parts = append([]string{name}, parts...)
	}
	return strings.Join(parts, " "), old
}

// noteTerminal reports whether w is a terminal: the deprecation note is for
// a person, not for scripts and tmux bindings (run-shell would show it).
var noteTerminal = func(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && isTerminal(f)
}

// noteDeprecated prints one line on stderr when cmd was reached through an
// old spelling, except for machine-run commands, --json/--quiet output and
// a stderr that is no terminal.
func noteDeprecated(cmd *cobra.Command) {
	now, old := currentSpelling(cmd)
	if !old || !noteTerminal(cmd.ErrOrStderr()) {
		return
	}
	for c := cmd; c != nil; c = c.Parent() {
		if _, ok := c.Annotations[annSilent]; ok {
			return
		}
	}
	for _, f := range []string{"json", "quiet"} {
		if v, err := cmd.Flags().GetBool(f); err == nil && v {
			return
		}
	}
	_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "note: %q is now %q (the old spelling keeps working)\n", cmd.CommandPath(), now)
}

// hideAllBut hides every subcommand of c not named in keep.
func hideAllBut(c *cobra.Command, keep ...string) {
	for _, s := range c.Commands() {
		if !contains(keep, s.Name()) {
			s.Hidden = true
		}
	}
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if x == y {
			return true
		}
	}
	return false
}

// moreList lists the hidden, current subcommands of c (old spellings and
// machine-run ones left out), one "  name  short" line each.
func moreList(c *cobra.Command, skip ...string) string {
	var cs []*cobra.Command
	w := 0
	for _, s := range c.Commands() {
		_, old := s.Annotations[annNow]
		_, machine := s.Annotations[annSilent]
		if !s.Hidden || old || machine || contains(skip, s.Name()) {
			continue
		}
		cs = append(cs, s)
		w = max(w, len(s.Name()))
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i].Name() < cs[j].Name() })
	var b strings.Builder
	for _, s := range cs {
		fmt.Fprintf(&b, "  %-*s  %s\n", w, s.Name(), s.Short)
	}
	return b.String()
}

// newMoreCmd is "<parent> more": the help of the parent's hidden verbs.
func newMoreCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:    "more",
		Short:  "List the less used verbs",
		Args:   cobra.NoArgs,
		Hidden: true,
	}
	show := func(c *cobra.Command) {
		p := c.Parent()
		_, _ = fmt.Fprintf(c.OutOrStdout(), "More %s verbs (each has --help):\n\n%s\nUsage:\n  %s <verb> ...\n",
			p.Name(), moreList(p, "more"), p.CommandPath())
	}
	cmd.Run = func(c *cobra.Command, _ []string) { show(c) }
	cmd.SetHelpFunc(func(c *cobra.Command, _ []string) { show(c) })
	return cmd
}

// delegate runs sub as a hidden child of cmd (so it sees the root's
// persistent flags such as --socket, cmd's context and writers) with the
// given flag arguments and positional args.
func delegate(cmd, sub *cobra.Command, flags, args []string) error {
	sub.Hidden = true
	cmd.AddCommand(sub)
	sub.SetContext(cmd.Context())
	if err := sub.ParseFlags(flags); err != nil {
		return err
	}
	return sub.RunE(sub, args)
}

// boolFlag is "--name" when v, else nothing.
func boolFlag(name string, v bool) []string {
	if v {
		return []string{"--" + name}
	}
	return nil
}
