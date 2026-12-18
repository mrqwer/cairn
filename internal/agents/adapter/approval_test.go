package adapter_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// loadUser loads one user adapter file with an [approval] table body.
func loadUser(t *testing.T, approval string) []adapter.LoadError {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "cfg/tools"), 0o700); err != nil {
		t.Fatal(err)
	}
	body := "name = \"x\"\n[capabilities]\npreassign_id = true\n[commands]\nstart = [\"x\"]\n[approval]\n" + approval
	if err := os.WriteFile(filepath.Join(dir, "cfg/tools/x.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_, lerrs, err := adapter.Load(fsx.Root{Dir: dir}, xdg.Dirs{Config: "/cfg"})
	if err != nil {
		t.Fatal(err)
	}
	return lerrs
}

const okApproval = `prompt_regex = 'Allow\?'
approve_keys = ["1"]
approve_option = '^Yes$'
deny_keys = ["Escape"]
`

// TestApprovalNoAlwaysAllow is acceptance #8: no adapter can define keys
// that choose "always allow"; each such table is a load error.
func TestApprovalNoAlwaysAllow(t *testing.T) {
	if lerrs := loadUser(t, okApproval); len(lerrs) != 0 {
		t.Fatalf("valid table refused: %v", lerrs)
	}
	for name, tc := range map[string]struct{ body, want string }{
		"always keys table":  {okApproval + "always_keys = [\"2\"]\n", "unknown key approval.always_keys"},
		"dont ask keys":      {okApproval + "dont_ask_keys = [\"a\"]\n", "unknown key"},
		"letter key":         {strings.Replace(okApproval, `["1"]`, `["a"]`, 1), "approve_keys"},
		"shift-tab":          {strings.Replace(okApproval, `["1"]`, `["BTab"]`, 1), "approve_keys"},
		"two digits":         {strings.Replace(okApproval, `["1"]`, `["1", "2"]`, 1), "approve_keys"},
		"three keys":         {strings.Replace(okApproval, `["1"]`, `["1", "Enter", "Enter"]`, 1), "approve_keys"},
		"catch-all option":   {strings.Replace(okApproval, `'^Yes$'`, `'.'`, 1), "standing-permission"},
		"dont ask option":    {strings.Replace(okApproval, `'^Yes$'`, `"don't ask again"`, 1), "standing-permission"},
		"always option":      {strings.Replace(okApproval, `'^Yes$'`, `'(?i)always'`, 1), "standing-permission"},
		"session option":     {strings.Replace(okApproval, `'^Yes$'`, `'session'`, 1), "standing-permission"},
		"no option":          {strings.Replace(okApproval, "approve_option = '^Yes$'\n", "", 1), "approve_option"},
		"deny digit":         {strings.Replace(okApproval, `["Escape"]`, `["2"]`, 1), "deny_keys"},
		"bad regex":          {strings.Replace(okApproval, `'Allow\?'`, `'('`, 1), "prompt_regex"},
		"old command_regex":  {okApproval + "command_regex = ['x']\n", "unknown key approval.command_regex"},
		"bad footer":         {okApproval + "footer_regex = ['(']\n", "footer_regex[0]"},
		"approve no regex":   {"approve = true\n", "prompt_regex"},
		"keys without regex": {"approve_keys = [\"1\"]\n", "prompt_regex"},
	} {
		lerrs := loadUser(t, tc.body)
		if len(lerrs) != 1 || !strings.Contains(lerrs[0].Error(), tc.want) {
			t.Errorf("%s: %v (want %q)", name, lerrs, tc.want)
		}
	}
}

func TestAlwaysAllowLabel(t *testing.T) {
	for _, l := range []string{"Yes, and don't ask again for rm commands", "Yes, allow all edits during this session (shift+tab)",
		"Always allow", "Yes, and don't ask again for this command (a)", "Approve for session", "Yes, permanently",
		"Yes, for all files", "Yes, every time"} {
		if !adapter.AlwaysAllowLabel(l) {
			t.Errorf("%q not flagged", l)
		}
	}
	for _, l := range []string{"Yes", "Yes, proceed (y)"} {
		if adapter.AlwaysAllowLabel(l) {
			t.Errorf("%q flagged", l)
		}
	}
}
