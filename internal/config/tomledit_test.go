package config

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

func TestEditKeyTextKeepsCommentsAndLayout(t *testing.T) {
	const mine = `# my settings
profile = "" # none

[agents]
# how many
max_running = 4   # keep low

[ui.web]
port = 8080

# hub
[confighub]
tools = [
  "claude", # main
  "codex",
]
`
	cases := []struct{ name, key, lit, want string }{
		{"replace keeps comment", "agents.max_running", "2", strings.Replace(mine, "max_running = 4   # keep low", "max_running = 2   # keep low", 1)},
		{"replace multi-line array", "confighub.tools", "['claude']", strings.Replace(mine, "tools = [\n  \"claude\", # main\n  \"codex\",\n]\n", "tools = ['claude']\n", 1)},
		{"new key ends its table", "ui.web.theme", "'auto'", strings.Replace(mine, "port = 8080\n", "port = 8080\ntheme = 'auto'\n", 1)},
		{"new key before the next table's comment", "agents.notify.enabled", "false", mine + "\n[agents.notify]\nenabled = false\n"},
		{"top-level key before the first table", "profile", "'work'", strings.Replace(mine, `profile = "" # none`, `profile = 'work' # none`, 1)},
		{"unset", "ui.web.port", "", strings.Replace(mine, "port = 8080\n", "", 1)},
		{"unset missing is no change", "tasks.pr_tool", "", mine},
		{"new table", "modules.servers", "true", mine + "\n[modules]\nservers = true\n"},
	}
	for _, c := range cases {
		got, err := EditKeyText(mine, c.key, c.lit)
		if err != nil || got != c.want {
			t.Errorf("%s: %v\n%s\nwant:\n%s", c.name, err, got, c.want)
		}
	}
}

func TestEditKeyTextForms(t *testing.T) {
	cases := []struct{ in, key, lit, want string }{
		{"", "agents.max_running", "2", "[agents]\nmax_running = 2\n"},
		{"", "profile", "'x'", "profile = 'x'\n"},
		{"[agents]\nmax_running = 1", "agents.max_running", "3", "[agents]\nmax_running = 3\n"},
		{"[ui]\nweb.port = 1\n", "ui.web.port", "2", "[ui]\nweb.port = 2\n"},
		{"[ui.web]\nport = 1#c\r\n", "ui.web.port", "2", "[ui.web]\nport = 2#c\r\n"},
		{"ui.web.port = 1\n", "ui.web.port", "", ""},
		{"[tasks]\nbranch_prefix = \"a # b\" # c\n", "tasks.branch_prefix", "'x'", "[tasks]\nbranch_prefix = 'x' # c\n"},
		{"[tasks]\ndiff_viewer = '''\nx\n'''\npr_remote = 'o'\n", "tasks.diff_viewer", "'y'", "[tasks]\ndiff_viewer = 'y'\npr_remote = 'o'\n"},
		// A key of a list of tables is not the table's key.
		{"[[host.disk.cache]]\nname = 'a'\n", "host.disk.cache.name", "'b'", ""},
		// A comment right above the first table describes it: the key goes above.
		{"# only a comment\n[agents]\nmax_running = 1\n", "profile", "'p'", "profile = 'p'\n# only a comment\n[agents]\nmax_running = 1\n"},
		{"# mine\n\n# agents\n[agents]\n", "profile", "'p'", "# mine\nprofile = 'p'\n\n# agents\n[agents]\n"},
		// Line endings follow the file.
		{"[agents]\r\nmax_running = 1\r\n", "agents.notify.enabled", "true", "[agents]\r\nmax_running = 1\r\n\r\n[agents.notify]\r\nenabled = true\r\n"},
		// The table only defined by dotted keys: the key joins them.
		{"agents.notify.enabled = true\n[ui]\n", "agents.max_running", "2", "agents.notify.enabled = true\nagents.max_running = 2\n[ui]\n"},
		{"[agents]\nnotify.enabled = true\n", "agents.notify.max_per_minute", "2", "[agents]\nnotify.enabled = true\nnotify.max_per_minute = 2\n"},
		// The last key of a table cairn added takes its header along; a
		// table of the user's stays.
		{"[agents]\nmax_running = 1\n\n[ui.web]\nport = 1\n", "ui.web.port", "", "[agents]\nmax_running = 1\n"},
		{"[agents]\nmax_running = 1\n\n[ui.web]\nport = 1\n\n[x]\n", "ui.web.port", "", "[agents]\nmax_running = 1\n\n[x]\n"},
		{"[agents]\nmax_running = 1\n# web\n[ui.web]\nport = 1\n", "ui.web.port", "", "[agents]\nmax_running = 1\n# web\n[ui.web]\n"},
		{"[ui.web] # mine\nport = 1\n", "ui.web.port", "", "[ui.web] # mine\n"},
		// Escaped quotes in a multi-line basic string (review I-1).
		{"[tasks]\ndiff_viewer = \"\"\"x\\\"\"\"y\"\"\"\n  # note\n", "tasks.diff_viewer", "'d'", "[tasks]\ndiff_viewer = 'd'\n  # note\n"},
		{"[tasks]\ndiff_viewer = \"\"\"x\\\"\"\"y\"\"\"\n  # note\n", "tasks.diff_viewer", "", "[tasks]\n  # note\n"},
	}
	for _, c := range cases {
		got, err := EditKeyText(c.in, c.key, c.lit)
		if c.want == "" && c.lit != "" {
			if err == nil {
				t.Errorf("%q %s: accepted:\n%s", c.in, c.key, got)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%q %s=%s: %v\n%q\nwant %q", c.in, c.key, c.lit, err, got, c.want)
		}
	}
}

func TestEditKeyTextRefusesWhatItCannotEditInPlace(t *testing.T) {
	for _, c := range []struct{ in, key, lit string }{
		{"ui = { web = { port = 1 } }\n", "ui.web.port", "2"},
		{"ui = { web = { port = 1 } }\n", "ui.web.port", ""},
		{"[agents\n", "agents.max_running", "1"},
	} {
		if got, err := EditKeyText(c.in, c.key, c.lit); err == nil {
			t.Errorf("%q: accepted:\n%s", c.in, got)
		}
	}
}

// reviewRepro is valid TOML on which the first scanner ran past the value
// and dropped the comments and the [ui] table (review I-1).
const reviewRepro = `[tasks]
diff_viewer = """sh -c "delta \"$1\"""""

# --- optional modules, uncomment to use ---
# [host.sleep]
# lid = "suspend"

[ui]
`

func TestEditKeyTextReviewRepro(t *testing.T) {
	got, err := EditKeyText(reviewRepro, "tasks.diff_viewer", "'delta'")
	want := strings.Replace(reviewRepro, `diff_viewer = """sh -c "delta \"$1\"""""`, "diff_viewer = 'delta'", 1)
	if err != nil || got != want {
		t.Fatalf("%v\n%s", err, got)
	}
}

var fuzzKeys = []string{"tasks.diff_viewer", "agents.max_running", "ui.web.port", "profile", "agents.notify.enabled", "modules.servers", "ui.web.theme"}
var fuzzLits = []string{"", "2", "'x'", "true", "['a', 'b']", `"q\"q"`}

// FuzzEditKeyText: an edit is refused, or it changes the key alone: the
// lines that differ from the input, cut out of it, take exactly the key
// with them (no other key, no table, and not more lines than the key's
// value), and every other line is byte-identical.
func FuzzEditKeyText(f *testing.F) {
	for _, s := range []string{reviewRepro, "[tasks]\ndiff_viewer = \"\"\"x\\\"\"\"y\"\"\"\n  # note\n",
		"# my settings\nprofile = \"\" # none\n\n[agents]\n# how many\nmax_running = 4   # keep low\n\n[ui.web]\nport = 8080\n",
		"ui.web.port = 1\n[tasks]\ndiff_viewer = '''\n[ui]\nport = 2\n'''\n", "[agents]\r\nnotify.enabled = true\r\n"} {
		for k := range fuzzKeys {
			f.Add(s, uint8(k), uint8(k%len(fuzzLits)))
		}
	}
	f.Fuzz(func(t *testing.T, in string, ki, li uint8) {
		key, lit := fuzzKeys[int(ki)%len(fuzzKeys)], fuzzLits[int(li)%len(fuzzLits)]
		var beforeTree map[string]any
		if toml.Unmarshal([]byte(in), &beforeTree) != nil {
			return
		}
		out, err := EditKeyText(in, key, lit)
		if err != nil {
			return
		}
		before := flatten("", beforeTree, nil)
		var afterTree map[string]any
		if err := toml.Unmarshal([]byte(out), &afterTree); err != nil {
			t.Fatalf("result does not parse: %v\n%q", err, out)
		}
		after := flatten("", afterTree, nil)
		delete(after, key)
		without := maps.Clone(before)
		delete(without, key)
		if !reflect.DeepEqual(after, without) {
			t.Fatalf("other keys changed:\n%q\n->\n%q", in, out)
		}
		a, b := splitLines(in), splitLines(out)
		trim := func(s string) string { return strings.TrimRight(s, "\r\n") }
		p := 0
		for p < len(a) && p < len(b) && trim(a[p]) == trim(b[p]) {
			p++
		}
		q := 0
		for q < len(a)-p && q < len(b)-p && trim(a[len(a)-1-q]) == trim(b[len(b)-1-q]) {
			q++
		}
		cut := a[p : len(a)-q]
		if len(cut) == 0 {
			return
		}
		rest := strings.Join(slices.Concat(a[:p], a[len(a)-q:]), "")
		var restTree map[string]any
		if err := toml.Unmarshal([]byte(rest), &restTree); err != nil {
			t.Fatalf("input without the changed lines does not parse: %v\n%q\n->\n%q", err, in, out)
		}
		if !reflect.DeepEqual(flatten("", restTree, nil), without) {
			t.Fatalf("changed lines held more than %s:\n%q\n->\n%q", key, in, out)
		}
		restTables := tablesOf("", restTree)
		for tb := range tablesOf("", beforeTree) {
			if !restTables[tb] && !tableWithin(tb, tableOf(key)) {
				t.Fatalf("changed lines held table %s:\n%q\n->\n%q", tb, in, out)
			}
		}
		if len(cut) > 1 {
			// Not longer than the value: without the last changed line
			// the key's value is incomplete or gone.
			var m map[string]any
			shorter := strings.Join(slices.Concat(a[:p], a[p:len(a)-q-1], a[len(a)-q:]), "")
			if toml.Unmarshal([]byte(shorter), &m) == nil {
				if _, ok := flatten("", m, nil)[key]; ok && reflect.DeepEqual(flatten("", m, nil)[key], before[key]) {
					t.Fatalf("changed lines run past %s's value:\n%q\n->\n%q", key, in, out)
				}
			}
		}
	})
}
