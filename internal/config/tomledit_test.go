package config

import (
	"strings"
	"testing"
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
		{"# only a comment\n[agents]\nmax_running = 1\n", "profile", "'p'", "# only a comment\nprofile = 'p'\n[agents]\nmax_running = 1\n"},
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
