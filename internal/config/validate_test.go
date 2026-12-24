package config_test

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/config"
	"github.com/mrqwer/cairn/v4/internal/fsx"
)

func loadUser(t *testing.T, body string) *config.Config {
	t.Helper()
	root := fsx.Root{Dir: t.TempDir()}
	write(t, root, "/home/u/.config/cairn/cairn.toml", body)
	cfg, _, err := config.Load(root, testDirs, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func keys(errs []config.FieldError) map[string]bool {
	m := map[string]bool{}
	for _, e := range errs {
		m[e.Key] = true
	}
	return m
}

func TestValidate(t *testing.T) {
	cfg := loadUser(t, `[tasks]
default_isolation = "maybe"
worktree_root = "rel"
[agents]
route = "always"
`)
	got := keys(cfg.Validate())
	for _, k := range []string{"tasks.default_isolation", "tasks.worktree_root", "agents.route"} {
		if !got[k] {
			t.Errorf("missing FieldError for %s (got %v)", k, got)
		}
	}
	if len(got) != 3 {
		t.Errorf("unexpected extra errors: %v", got)
	}
}

func TestValidateNotifyURL(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	tests := []struct {
		name string
		toml string
		key  string
		not  string // text that must not appear in the message
	}{
		{"notify url scheme", "[notify]\nurl = \"ftp://h/topicSECRET\"\n", "notify.url", "topicSECRET"},
		{"notify url bare", "[notify]\nurl = \"ntfy.sh/topicSECRET\"\n", "notify.url", "topicSECRET"},
		{"notify url plain http", "[notify]\nurl = \"http://ntfy.sh/topicSECRET\"\n", "notify.url", "topicSECRET"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			errs := loadUser(t, tc.toml).Validate()
			if len(errs) == 0 {
				t.Fatal("accepted")
			}
			if tc.key != "" && !keys(errs)[tc.key] {
				t.Errorf("no error for %s: %v", tc.key, errs)
			}
			for _, e := range errs {
				if tc.not != "" && strings.Contains(e.Error(), tc.not) {
					t.Errorf("message leaks %q: %v", tc.not, e)
				}
			}
		})
	}
}

func TestValidateWebOrigin(t *testing.T) {
	for origin, bad := range map[string]bool{
		"": false, "https://a.b.ts.net": false, "https://a.b.ts.net:8443": false,
		"http://x": true, "https://x/path": true, "https://x?q": true, "ftp://x": true, "https://x/": true, "https://Box.ts.net": true,
	} {
		c := &config.Config{}
		c.UI.Web.Origin = origin
		if got := keys(c.Validate())["ui.web.origin"]; got != bad {
			t.Errorf("%q: error %v, want %v", origin, got, bad)
		}
	}
}

// hub.digest and hub.quiet take notifypolicy's formats; hub.mode a handoff mode. Empty is fine.
func TestValidateHub(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	for toml, bad := range map[string]string{
		"[hub]\ndigest = \"9am\"\n":            "hub.digest",
		"[hub]\ndigest = \"09:00,25:00\"\n":    "hub.digest",
		"[hub]\nquiet = \"19:00\"\n":           "hub.quiet",
		"[hub]\nquiet = \"19:00-24:30\"\n":     "hub.quiet",
		"[hub]\nmode = \"auto\"\n":             "hub.mode",
		"[hub]\ndigest = \"\"\nquiet = \"\"\n": "",
		"[hub]\ndigest = \"08:30, 17:00\"\nmode = \"manual\"\nquiet = \"22:00-07:00\"\n": "",
	} {
		errs := loadUser(t, toml).Validate()
		if bad == "" && len(errs) > 0 || bad != "" && (len(errs) != 1 || !keys(errs)[bad]) {
			t.Errorf("%q: %v, want an error for %q only", toml, errs, bad)
		}
	}
}
