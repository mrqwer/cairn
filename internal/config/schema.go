package config

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Field is one setting of the schema (cairn settings --schema, the web's
// Settings forms): what it holds, where it shows and its built-in value.
type Field struct {
	Key string `json:"key"`
	// Group is the Settings form it shows in: General, Agents,
	// Notifications, Web or Modules.
	Group string `json:"group"`
	// Module is the optional module the key belongs to ("" core).
	Module string `json:"module,omitempty"`
	// Type is string, bool, int, list (strings, written comma separated),
	// duration ("15min"), size ("1G"), percent ("85%") or tables (a list
	// of tables, edited in cairn.toml by hand).
	Type string `json:"type"`
	// Default is the value of the defaults layer as text ("" none).
	Default string   `json:"default"`
	Enum    []string `json:"enum,omitempty"`
	Doc     string   `json:"doc,omitempty"`
	// Editable: cairn settings sets and unsets it; Command is how.
	Editable bool   `json:"editable"`
	Command  string `json:"command"`
}

// The Settings groups, in display order.
var Groups = []string{"General", "Agents", "Notifications", "Web", "Modules"}

// enums are the values a key accepts, as Validate checks them.
var enums = map[string][]string{
	"ui.web.theme":                {"dark", "auto"},
	"tasks.default_isolation":     {"ask", "worktree", "here"},
	"agents.route":                {"suggest", "off"},
	"tasks.pr_tool":               {"", "gh", "glab"},
	"host.sleep.lid":              lidActions,
	"host.sleep.lid_ac":           lidActions,
	"host.sleep.critical_battery": {"hibernate", "hybrid-sleep", "poweroff"},
	"host.sleep.idle_battery":     {"hibernate", "suspend", "nothing"},
}

var lidActions = []string{"suspend-then-hibernate", "suspend", "hibernate", "ignore"}

// docs are the one-line help of the settings a newcomer sees (every key
// outside the Modules group has one; a test asserts it).
var docs = map[string]string{
	"profile":                        "named profile file (profiles/<name>.toml) layered over cairn.toml",
	"agents.max_running":             "most agents running at once; more starts queue (0 = no limit)",
	"agents.account.<tool>":          "account a tool launches on unless the project names one",
	"agents.route":                   "suggest: show the account with headroom on conversations at 90 % of a limit; off",
	"agents.auto_switch":             "move a conversation that hit its limit to the account with the most headroom (once per 5 h)",
	"agents.notify.enabled":          "desktop notifications when a conversation waits, finishes or fails",
	"agents.notify.min_interval":     "shortest time between two notifications of one conversation's state",
	"agents.notify.max_per_minute":   "cap on notifications per minute over all conversations",
	"notify.url":                     "phone push: ntfy topic URL or webhook that gets a POST per notification (labels only)",
	"notify.context":                 "one notification when a conversation's context use crosses 90%",
	"tasks.default_isolation":        "where a new task works: here, in a worktree, or ask",
	"tasks.branch_prefix":            "task branches are <prefix>/<slug>",
	"tasks.worktree_root":            "directory of task worktrees (empty = the state dir)",
	"tasks.diff_viewer":              "command of cairn task review, split on spaces (no shell)",
	"tasks.pr_tool":                  "tool that opens pull requests for task finish --pr: gh, glab or none",
	"tasks.pr_remote":                "remote task finish --pr pushes to",
	"tasks.gate_banned":              "extra filler phrases the finish record gate rejects",
	"ui.web.port":                    "loopback port of cairn web (0 = any free port)",
	"ui.web.theme":                   "dark, or auto (light when the browser prefers it)",
	"ui.web.origin":                  "https origin that fronts cairn web (tailscale serve), e.g. https://laptop.tail1234.ts.net; empty: loopback only",
	"tmux.socket":                    "tmux server outside tmux: cairn (its own), default (yours), or empty (cairn decides)",
	"sync.tmux_hooks":                "cairn sync sets tmux hooks (index 77) so hand changes show at once",
	"sync.adopt_tmux_renames":        "write a hand rename of a managed session or window into its project (off: drift)",
	"modules.<name>":                 "true or false turns the module on or off; unset, it is on when its own state exists",
	"knowledge.root":                 "directory of knowledge notes (empty = the data dir)",
	"knowledge.ignore":               "gitignore-style globs below the root the walk skips",
	"knowledge.stale_lines":          "line distance after which an anchor counts as moved",
	"confighub.tools":                "tools that receive hub items (empty = every tool found)",
	"confighub.follow_roots":         "directories outside which a symlinked target is never written through",
	"host.disk.cache":                "user caches trimmed oldest first ([[host.disk.cache]] tables)",
	"host.disk.tmp":                  "directories whose old entries are removed ([[host.disk.tmp]] tables)",
	"host.backup.target":             "backup destinations ([[host.backup.target]] tables)",
	"host.sleep.hibernate_after":     "suspend-then-hibernate: hibernate after this long asleep",
	"host.gpu.nvidia.manage":         "manage NVIDIA suspend (preserve video memory)",
	"host.disk.containers.manage":    "prune container build cache and images (never volumes)",
	"host.wip.enable":                "work-in-progress snapshots of repositories under the roots",
	"host.backup.min_battery":        "skip a backup below this battery percentage",
	"host.disk.watch.warn":           "warn when a disk is fuller than this",
	"host.disk.watch.critical":       "critical when a disk is fuller than this",
	"host.disk.package_cache.manage": "trim the package cache",
}

// moduleOf is the module whose state a key configures ("" core).
func moduleOf(key string) string {
	switch {
	case strings.HasPrefix(key, "host."):
		return "host"
	case strings.HasPrefix(key, "knowledge."):
		return "knowledge"
	case strings.HasPrefix(key, "confighub."):
		return "hub"
	case strings.HasPrefix(key, "modules."):
		return strings.TrimPrefix(key, "modules.")
	}
	return ""
}

// groupOf is the Settings group of key.
func groupOf(key string) string {
	switch {
	case moduleOf(key) != "":
		return "Modules"
	case strings.HasPrefix(key, "agents.notify.") || strings.HasPrefix(key, "notify."):
		return "Notifications"
	case strings.HasPrefix(key, "agents.") || strings.HasPrefix(key, "tasks."):
		return "Agents"
	case strings.HasPrefix(key, "ui."):
		return "Web"
	}
	return "General"
}

var (
	durationType = reflect.TypeFor[Duration]()
	sizeType     = reflect.TypeFor[Size]()
	percentType  = reflect.TypeFor[Percent]()
)

// typeName is the schema type of a Config field's Go type.
func typeName(t reflect.Type) string {
	switch t {
	case durationType:
		return "duration"
	case sizeType:
		return "size"
	case percentType:
		return "percent"
	}
	switch t.Kind() {
	case reflect.Bool:
		return "bool"
	case reflect.Int, reflect.Int64:
		return "int"
	case reflect.Slice:
		if t.Elem().Kind() == reflect.String {
			return "list"
		}
		return "tables"
	}
	return "string"
}

// keyTypes maps every leaf key of Config (by its toml tags) to its schema
// type; maps (open tables) are left out.
func keyTypes(prefix string, t reflect.Type, out map[string]string) {
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("toml"), ",")
		if name == "" || name == "-" {
			continue
		}
		key := name
		if prefix != "" {
			key = prefix + "." + name
		}
		ft := f.Type
		switch {
		case ft.Kind() == reflect.Map:
		case ft.Kind() == reflect.Struct && typeName(ft) == "string":
			keyTypes(key, ft, out)
		default:
			out[key] = typeName(ft)
		}
	}
}

// Schema is every setting: the known keys, one modules.<name> per module
// and the open agents.account.<tool>, sorted by group, then key.
func Schema() []Field {
	types := map[string]string{}
	keyTypes("", reflect.TypeFor[Config](), types)
	def, _ := Defaults()
	var out []Field
	for _, k := range Keys() {
		f := Field{Key: k, Group: groupOf(k), Module: moduleOf(k), Type: types[k], Enum: enums[k], Doc: docs[k]}
		if f.Type == "" {
			f.Type = "string"
		}
		if def != nil {
			f.Default, _ = def.Value(k)
		}
		if f.Type != "tables" {
			f.Editable, f.Command = true, "cairn settings "+k+" <value>"
		}
		out = append(out, f)
	}
	for _, m := range ModuleNames {
		out = append(out, Field{Key: "modules." + m, Group: "Modules", Module: m, Type: "bool", Doc: docs["modules.<name>"],
			Editable: true, Command: "cairn settings modules." + m + " true"})
	}
	out = append(out, Field{Key: "agents.account.<tool>", Group: "Agents", Type: "string", Doc: docs["agents.account.<tool>"],
		Command: "cairn account default <tool> <account>"})
	slices.SortStableFunc(out, func(a, b Field) int {
		if d := slices.Index(Groups, a.Group) - slices.Index(Groups, b.Group); d != 0 {
			return d
		}
		return strings.Compare(a.Key, b.Key)
	})
	return out
}

// FieldOf is the schema field of key: a known key, modules.<module> or
// agents.account.<tool> (as the field agents.account.<tool>).
func FieldOf(key string) (Field, bool) {
	if rest, ok := strings.CutPrefix(key, "agents.account."); ok && rest != "" && !strings.Contains(rest, ".") {
		key = "agents.account.<tool>"
	}
	for _, f := range Schema() {
		if f.Key == key {
			return f, true
		}
	}
	return Field{}, false
}

// Literal is raw (as typed on the command line) as the TOML literal of
// field f: a bool or int checked, a list split on commas (blanks dropped),
// anything else a string. Durations, sizes, percentages and enums are
// checked when the result is loaded.
func Literal(f Field, raw string) (string, error) {
	var v any = raw
	switch f.Type {
	case "bool":
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return "", fmt.Errorf("%s: %q is not true or false", f.Key, raw)
		}
		v = b
	case "int":
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return "", fmt.Errorf("%s: %q is not a whole number", f.Key, raw)
		}
		v = n
	case "duration":
		if _, err := ParseDuration(raw); err != nil && strings.TrimSpace(raw) != "0" {
			return "", fmt.Errorf("%s: %q is not a duration (e.g. 30s, 15min, 2h)", f.Key, raw)
		}
	case "size":
		if _, err := ParseSize(raw); err != nil {
			return "", fmt.Errorf("%s: %q is not a size (e.g. 500M, 1G)", f.Key, raw)
		}
	case "percent":
		if _, err := ParsePercent(raw); err != nil {
			return "", fmt.Errorf("%s: %q is not a percentage from 0%% to 100%% (e.g. 85%%)", f.Key, raw)
		}
	case "list":
		list := []string{}
		for _, e := range strings.Split(raw, ",") {
			if e = strings.TrimSpace(e); e != "" {
				list = append(list, e)
			}
		}
		v = list
	}
	if f.Enum != nil && !slices.Contains(f.Enum, raw) {
		return "", fmt.Errorf("%s: %q is not one of %s", f.Key, raw, strings.Join(f.Enum, ", "))
	}
	b, err := toml.Marshal(map[string]any{"v": v})
	if err != nil {
		return "", err
	}
	lit, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "v = ")
	if !ok {
		return "", fmt.Errorf("%s: cannot write %q", f.Key, raw)
	}
	return lit, nil
}
