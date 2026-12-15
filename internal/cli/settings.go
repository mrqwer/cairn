package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/config"
	"github.com/mrqwer/cairn/internal/history"
	"github.com/mrqwer/cairn/internal/modules"
	"github.com/mrqwer/cairn/internal/rev"
	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/xdg"
)

// settingJSON is one setting in cairn settings --json: config explain's
// fields plus the schema's default and group.
type settingJSON struct {
	view.SettingJSON
	Default string `json:"default"`
	Group   string `json:"group"`
	Module  string `json:"module,omitempty"`
}

// settingsJSON is cairn settings --json: the user's cairn.toml (the file
// settings writes) and its revision, for --expect-rev, with every setting
// (list) or the one asked for (get, set).
type settingsJSON struct {
	File     string        `json:"file"`
	Rev      string        `json:"rev"`
	Settings []settingJSON `json:"settings,omitempty"`
	Setting  *settingJSON  `json:"setting,omitempty"`
}

func newSettingsCmd() *cobra.Command {
	var unset, asJSON, schema bool
	var revs []string
	cmd := &cobra.Command{
		Use:   "settings [<key> [<value>]]",
		Short: "List, show or change settings in cairn.toml (comments kept; undoable)",
		Example: `  cairn settings ui.web.port 8080
  cairn settings modules.servers true
  cairn settings ui.web.port --unset`,
		Args: cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			switch {
			case schema && len(args) > 0:
				return errors.New("--schema takes no key")
			case unset && len(args) != 1:
				return errors.New("--unset takes one key and no value")
			case schema:
				return printSchema(cmd, asJSON)
			case len(args) == 0:
				return listSettings(cmd, asJSON)
			case len(args) == 1 && !unset:
				return getSetting(cmd, args[0], asJSON)
			}
			raw := ""
			if len(args) == 2 {
				raw = args[1]
			}
			return writeSetting(cmd, args[0], raw, unset, revs, asJSON)
		},
	}
	cmd.Flags().BoolVar(&unset, "unset", false, "remove the key from cairn.toml (the default applies again)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	cmd.Flags().BoolVar(&schema, "schema", false, "list every setting with its type, default, group and command")
	addExpectRev(cmd, &revs) // of cairn.toml
	return cmd
}

func printSchema(cmd *cobra.Command, asJSON bool) error {
	s := config.Schema()
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), s)
	}
	out := cmd.OutOrStdout()
	group := ""
	for i, f := range s {
		if f.Group != group {
			if group = f.Group; i > 0 {
				_, _ = fmt.Fprintln(out)
			}
			_, _ = fmt.Fprintf(out, "%s:\n", group)
		}
		def := f.Default
		if def == "" {
			def = `""`
		}
		_, _ = fmt.Fprintf(out, "  %s  %s  default %s", ui.Pad(f.Key, 40), ui.Pad(f.Type, 8), def)
		if f.Doc != "" {
			_, _ = fmt.Fprintf(out, "  # %s", f.Doc)
		}
		_, _ = fmt.Fprintln(out)
	}
	return nil
}

// settingsState is what the settings commands read: the merged config with
// provenance, the modules as resolved and the user's cairn.toml.
type settingsState struct {
	cfg  *config.Config
	prov config.Provenance
	mods modules.Set
	file string
	rev  string
}

func loadSettings() (settingsState, error) {
	cfg, prov, err := loadConfig()
	if err != nil {
		return settingsState{}, err
	}
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return settingsState{}, err
	}
	file := config.UserFile(dirs)
	data, err := wsRoot.ReadFile(file)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return settingsState{}, err
	}
	return settingsState{cfg: cfg, prov: prov, mods: moduleSet(), file: file, rev: rev.Of(data)}, nil
}

// entry is key as set now. A module left unset shows how it resolves
// (detected, kept from v2, else off by default).
func (s settingsState) entry(f config.Field, key string) settingJSON {
	e := settingJSON{SettingJSON: view.Setting(s.cfg, s.prov, key), Default: f.Default, Group: f.Group, Module: f.Module}
	name, isModule := strings.CutPrefix(key, "modules.")
	tool, isAccount := strings.CutPrefix(key, "agents.account.")
	switch {
	case isModule:
		if v, ok := s.cfg.Modules[name]; ok {
			e.Value = strconv.FormatBool(v)
		} else if st := s.mods[name]; st.On {
			e.Value, e.Layer, e.File = "true", st.How, ""
		} else {
			e.Value, e.Layer, e.File = "false", "defaults", "embedded"
		}
	case isAccount:
		e.Value = view.Safe(s.cfg.Agents.Account[tool])
	}
	e.Changed = e.Layer != "defaults" && e.Layer != "detected" && e.Layer != "kept from v2"
	return e
}

// all is every setting: the schema's fields, with agents.account.<tool>
// as one row per tool set. The keys of a module that is off are left out
// (its modules.<name> row stays); get and set still take them.
func (s settingsState) all() []settingJSON {
	var out []settingJSON
	for _, f := range config.Schema() {
		if f.Module != "" && !strings.HasPrefix(f.Key, "modules.") && !s.mods.On(f.Module) {
			continue
		}
		if f.Key != "agents.account.<tool>" {
			out = append(out, s.entry(f, f.Key))
			continue
		}
		tools := make([]string, 0, len(s.cfg.Agents.Account))
		for t := range s.cfg.Agents.Account {
			tools = append(tools, t)
		}
		slices.Sort(tools)
		for _, t := range tools {
			out = append(out, s.entry(f, "agents.account."+t))
		}
	}
	return out
}

func listSettings(cmd *cobra.Command, asJSON bool) error {
	s, err := loadSettings()
	if err != nil {
		return err
	}
	all := s.all()
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), settingsJSON{File: s.file, Rev: s.rev, Settings: all})
	}
	out := cmd.OutOrStdout()
	for _, e := range all {
		line := e.Key + " = " + e.Value
		if e.Layer != "defaults" {
			line = ui.Pad(line, 48) + "  # " + e.Layer
		}
		_, _ = fmt.Fprintln(out, line)
	}
	return nil
}

// fieldOf is the schema field of key, or an error naming where to look.
func fieldOf(key string) (config.Field, error) {
	f, ok := config.FieldOf(key)
	if !ok || key == "agents.account.<tool>" {
		return config.Field{}, fmt.Errorf("unknown setting %q (see: cairn settings --schema)", ui.SafeLine(key))
	}
	return f, nil
}

func getSetting(cmd *cobra.Command, key string, asJSON bool) error {
	f, err := fieldOf(key)
	if err != nil {
		return err
	}
	s, err := loadSettings()
	if err != nil {
		return err
	}
	e := s.entry(f, key)
	if asJSON {
		return writeJSON(cmd.OutOrStdout(), settingsJSON{File: s.file, Rev: s.rev, Setting: &e})
	}
	_, _ = fmt.Fprintln(cmd.OutOrStdout(), e.Value)
	return nil
}

// writeSetting sets key to raw (or removes it with unset) in the user's
// cairn.toml: the text is edited in place, what it loads is checked, and
// the change is written and recorded as one history event.
func writeSetting(cmd *cobra.Command, key, raw string, unset bool, revs []string, asJSON bool) error {
	f, err := fieldOf(key)
	if err != nil {
		return err
	}
	switch {
	case f.Type == "tables":
		return fmt.Errorf("%s is a list of tables ([[%s]]): edit it in cairn.toml by hand", key, key)
	case !f.Editable:
		return fmt.Errorf("%s is not set here; run: %s", ui.SafeLine(key), f.Command)
	}
	lit := ""
	if !unset {
		if lit, err = config.Literal(f, raw); err != nil {
			return err
		}
	}
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return err
	}
	unlock, err := lockApply(cmd)
	if err != nil {
		return err
	}
	defer unlock()
	path := config.UserFile(dirs)
	if err := checkFileRev(path, "cairn.toml", revs); err != nil {
		return err
	}
	before, err := wsRoot.ReadFile(path)
	existed := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	after, err := config.EditKeyText(string(before), key, lit)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	out := cmd.OutOrStdout()
	summary := "settings: " + key + " = " + view.Safe(raw)
	if unset {
		summary = "settings: unset " + key
	}
	if after != string(before) {
		// What the file would load: refused when the key does not decode or
		// fails validation (other keys' problems are config validate's).
		cfg, _, err := config.LoadWithUser(wsRoot, dirs, func(string) string { return "" }, []byte(after))
		if err != nil {
			return err
		}
		for _, fe := range cfg.Validate() {
			if fe.Key == key {
				return fe
			}
		}
		edit := fileEdit{path: path, before: before, beforeExists: existed, after: []byte(after), afterExists: true, perm: 0o644}
		if err := commitEdits(dirs, "settings", summary, []fileEdit{edit}); err != nil {
			return err
		}
	} else if unset {
		summary = key + " is not set in " + path
	} else {
		summary = key + " is already " + view.Safe(raw)
	}
	s, err := loadSettings()
	if err != nil {
		return err
	}
	e := s.entry(f, key)
	if asJSON {
		return writeJSON(out, settingsJSON{File: s.file, Rev: s.rev, Setting: &e})
	}
	_, _ = fmt.Fprintln(out, summary)
	if e.Layer == "env" || e.Layer == "profile" {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "note: the %s layer (%s) overrides it: %s = %s\n", e.Layer, e.File, key, e.Value)
	}
	return nil
}

// settingsHooks lets undo and restore of settings events write cairn.toml,
// and nothing else of the config directory.
func settingsHooks(h *history.Store, d xdg.Dirs) {
	file := config.UserFile(d)
	h.KindRoots["settings"] = func() ([]string, error) { return []string{d.Config}, nil }
	h.KindGuards["settings"] = func() func(string) error {
		return func(p string) error {
			if p == file {
				return nil
			}
			return fmt.Errorf("%s: a settings change writes only %s", p, file)
		}
	}
}
