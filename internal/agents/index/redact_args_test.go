package index_test

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
)

// A secret flag and its value as separate elements of an argv array (a
// TOML or JSON args list, on one line or one element per line as a
// rendered diff shows it) mask the value as "--password value" does.
func TestRedactSplitArgvFlag(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{`args = ["psql", "--password", "hunter2pass9"]`, `args = ["psql", "--password", [redacted]]`},
		{`run = ['psql','--token','abc']`, `run = ['psql','--token',[redacted]]`},
		{"+     \"--password\",\n+     \"hunter2pass9\"\n", "+     \"--password\",\n+     [redacted]\n"},
		{"      \"-p\",\n      \"x\"", "      \"-p\",\n      \"x\""}, // -p alone is no secret flag
		{`["--api-key", "k1"]`, `["--api-key", [redacted]]`},
		// Not flags: a plain word that names a secret, and a weak key.
		{`["token", "budget"]`, `["token", "budget"]`},
		{`["--keyboard", "us"]`, `["--keyboard", "us"]`},
		{`["--password", ""]`, `["--password", ""]`},
	} {
		if got := index.Redact(c.in); got != c.want {
			t.Errorf("Redact(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
		if again := index.Redact(index.Redact(c.in)); again != index.Redact(c.in) {
			t.Errorf("not idempotent on %q: %q", c.in, again)
		}
	}
}

// An error chain whose words name a tmux command is prose: "tmux
// list-sessions: signal: interrupt" keeps every word.
func TestRedactKeepsErrorChains(t *testing.T) {
	for _, in := range []string{
		"tmux list-sessions: signal: interrupt",
		"tmux list-sessions: exit status 1: no server running on /tmp/tmux-1000/default",
		"read session: context canceled",
		"needs a session: check inside an agy session",
		"needs a session: check with codex mcp list",
		"token: not set",
		"session: failed: exit status 1",
	} {
		if got := index.Redact(in); got != in {
			t.Errorf("Redact(%q) = %q", in, got)
		}
	}
	// A secret after a colon is still masked, prose after it or not.
	for _, in := range []string{"session: abc123def456", "password: hunter2", "token: sk-abcdefghijklmnop",
		"api_key: swordfish now", "auth: letmein please", "token: hunterpass more text", "session: abcdefghijkl next",
		"token: hunter:", "export TOKEN: opensesame and"} {
		if got := index.Redact(in); !strings.Contains(got, index.Mask) {
			t.Errorf("Redact(%q) = %q, want masked", in, got)
		}
	}
}

// RedactArgv masks each argument as Redact does and an argument that is
// the value of the secret flag before it, whatever it holds.
func TestRedactArgv(t *testing.T) {
	got := index.RedactArgv([]string{"psql", "--password", "two words", "--keyboard", "us", "-u", "me", "--token", "", "ghp_" + strings.Repeat("Ab1", 8)})
	want := []string{"psql", "--password", index.Mask, "--keyboard", "us", "-u", "me", "--token", "", index.Mask}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	if index.RedactArgv(nil) != nil {
		t.Fatal("nil in, nil out")
	}
}

// The literal pre-checks never skip a pattern that would match: a key
// spelled with the runes (?i) folds to ASCII is still masked.
func TestRedactFoldedKeyStillMasked(t *testing.T) {
	for _, in := range []string{"paſsword=hunter2x", "api_Key=abc123def", "Bearer abcdef123456"} {
		if got := index.Redact(in); !strings.Contains(got, index.Mask) {
			t.Errorf("Redact(%q) = %q", in, got)
		}
	}
}

// A secret after an error-prose word is masked with the rest of its line.
func TestRedactSecretAfterProseWord(t *testing.T) {
	for _, in := range []string{"api_key: failed: hunter2", "auth: no letmein", "token: not hunter2pass xyz"} {
		got := index.Redact(in)
		for _, secret := range []string{"hunter2", "letmein", "hunter2pass"} {
			if strings.Contains(got, secret) {
				t.Errorf("Redact(%q) = %q, secret kept", in, got)
			}
		}
	}
}

// TestRedactKeepsJSONStructure: an opener that is only structure (ending
// its line, or a run of openers before a quote) stays, so a settings diff
// reads; any value after an opener is masked, a quoted string in a list
// and a one-line object included.
func TestRedactKeepsJSONStructure(t *testing.T) {
	for in, want := range map[string]string{
		`"SessionEnd": [`:                `"SessionEnd": [`,
		"+     \"SessionEnd\": [  \n+ x": "+     \"SessionEnd\": [  \n+ x",
		`{"SessionEnd":[{"hooks":[]}]}`:  `{"SessionEnd":[{"hooks":[]}]}`,
		`"token": "abc123def"`:           `"token": [redacted]`,
		`auth=hunter22`:                  `auth=[redacted]`,
		`token={{ secrets.GH }}`:         `token=[redacted]`, // a value under a secret name, masked to its closer
	} {
		if got := index.Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
	// Must mask: the secret never shows.
	for in, secret := range map[string]string{
		`DB_PASSWORD=[P@ssw0rd123]`:                "P@ssw0rd123",
		`DB_PASSWORD=[P@ssw0rd123] ./run`:          "P@ssw0rd123",
		`password=[Hunter2!x]`:                     "Hunter2!x",
		`export API_KEY={Xy9kLmN0pQ}`:              "Xy9kLmN0pQ",
		`secret: {Zq8wErTy12}`:                     "Zq8wErTy12",
		`api_key: [Zq8wErTy12]`:                    "Zq8wErTy12",
		`--password [Pa55word!]`:                   "Pa55word!",
		`client_secret=[c1ientS3cret]`:             "c1ientS3cret",
		`session=[s3ssionV4lue]`:                   "s3ssionV4lue",
		`auth=[user:Pa55word1]`:                    "Pa55word1",
		`cookie: {sid=Qw3rTy9Xz}`:                  "Qw3rTy9Xz",
		`"password": ["hunter2xyz"]`:               "hunter2xyz",
		`"password":["hunter2xyz","b"]`:            "hunter2xyz",
		`"api_key": {"value": "Kq7Lm2Np9R"}`:       "Kq7Lm2Np9R",
		`"claude@session": {"state": "Zz9Yy8Xx7"}`: "Zz9Yy8Xx7",
		`"password": [{"value":"Vv5Ww6Xx7"}]`:      "Vv5Ww6Xx7",
		`"token": [[ "Tt3Uu4Vv5" ]]`:               "Tt3Uu4Vv5",
		`"secret": {"a":{"b":"Ss1Rr2Qq3"}}`:        "Ss1Rr2Qq3",
	} {
		if got := index.Redact(in); strings.Contains(got, secret) {
			t.Errorf("Redact(%q) = %q: %s shows", in, got, secret)
		}
	}
}
