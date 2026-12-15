package harness

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var claudeEvents = []string{"Notification", "PreToolUse", "Stop"}

// A settings.json of the user's, with formatting, unknown keys and a hook
// of their own that must survive install and uninstall byte for byte.
const userSettings = `{
    "model": "opus",
    "hooks": {
        "Stop": [
            { "hooks": [ { "type": "command", "command": "notify-send done" } ] }
        ]
    },
    "futureKey": {"x": [1, 2.50]}
}
`

func selfBin(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "my cairn's bin")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClaudeInstallUninstallRoundTrip(t *testing.T) {
	self := selfBin(t)
	for name, doc := range map[string]string{"user": userSettings, "empty": "", "bare": "{}\n", "crlf": "{\r\n  \"a\": 1\r\n}\r\n"} {
		t.Run(name, func(t *testing.T) {
			out, err := ClaudeInstall([]byte(doc), self, claudeEvents)
			if err != nil {
				t.Fatal(err)
			}
			if st := ClaudeStatus(out, self, claudeEvents); st.State != StateInstalled {
				t.Fatalf("status %+v\n%s", st, out)
			}
			if strings.Contains(doc, "notify-send") && !strings.Contains(string(out), `{ "hooks": [ { "type": "command", "command": "notify-send done" } ] }`) {
				t.Fatalf("user hook changed:\n%s", out)
			}
			again, err := ClaudeInstall(out, self, claudeEvents)
			if err != nil || string(again) != string(out) {
				t.Fatalf("second install changed the file: %v\n%s", err, again)
			}
			back, err := ClaudeUninstall(out)
			if err != nil {
				t.Fatal(err)
			}
			if name == "user" || name == "crlf" {
				if string(back) != doc {
					t.Fatalf("uninstall did not give the file back:\n%q\nwant\n%q", back, doc)
				}
			}
			if st := ClaudeStatus(back, self, claudeEvents); st.State != StateNone {
				t.Fatalf("after uninstall %+v", st)
			}
		})
	}
}

func TestClaudeStatusOutdatedBrokenAndMoved(t *testing.T) {
	self := selfBin(t)
	moved := selfBin(t)
	doc, _ := ClaudeInstall([]byte("{}"), self, claudeEvents)
	if st := ClaudeStatus(doc, moved, claudeEvents); st.State != StateOutdated {
		t.Fatalf("moved cairn: %+v", st)
	}
	if err := os.Remove(self); err != nil {
		t.Fatal(err)
	}
	if st := ClaudeStatus(doc, moved, claudeEvents); st.State != StateBroken {
		t.Fatalf("cairn gone: %+v", st)
	}
	if st := ClaudeStatus(doc, moved, append(claudeEvents, "SessionEnd")); st.State != StateBroken {
		t.Fatalf("gone wins over a new event: %+v", st)
	}
	// Reinstall replaces in place and drops an event no longer hooked.
	out, err := ClaudeInstall(doc, moved, claudeEvents[:2])
	if err != nil {
		t.Fatal(err)
	}
	if st := ClaudeStatus(out, moved, claudeEvents[:2]); st.State != StateInstalled || strings.Contains(string(out), `"Stop"`) {
		t.Fatalf("reinstall %+v\n%s", st, out)
	}
	if st := ClaudeStatus([]byte("{ // comment\n}"), self, claudeEvents); st.State != StateBroken {
		t.Fatalf("JSONC: %+v", st)
	}
}

func TestClaudeRefusesWhatItCannotEditSurgically(t *testing.T) {
	self := selfBin(t)
	for _, doc := range []string{"{ // c\n}", `{"hooks": []}`, `{"hooks": {"Stop": {}}}`, `{"a":1,"a":2}`, `[1]`, `{"hooks":{"Stop":[]},}`} {
		if out, err := ClaudeInstall([]byte(doc), self, claudeEvents); err == nil {
			t.Errorf("%s: installed:\n%s", doc, out)
		}
	}
}

func TestFirstWord(t *testing.T) {
	for in, want := range map[string]string{
		claudeCommand("/a b/it's"): "/a b/it's",
		"/usr/bin/x y":             "/usr/bin/x",
		"'/unterminated":           "/unterminated",
	} {
		if got := firstWord(in); got != want {
			t.Errorf("firstWord(%q) = %q, want %q", in, got, want)
		}
	}
}

const codexUserConfig = `# my codex
model = "o4"   # pinned

[mcp_servers.gh]
command = "gh-mcp"
`

func TestCodexInstallUninstall(t *testing.T) {
	self := selfBin(t)
	out, err := CodexInstall([]byte(codexUserConfig), self)
	if err != nil {
		t.Fatal(err)
	}
	if st := CodexStatus(out, self); st.State != StateInstalled {
		t.Fatalf("%+v\n%s", st, out)
	}
	if !strings.HasPrefix(string(out), "# my codex\nmodel = \"o4\"   # pinned\nnotify = [") {
		t.Fatalf("notify not a top-level key after model:\n%s", out)
	}
	again, err := CodexInstall(out, self)
	if err != nil || string(again) != string(out) {
		t.Fatalf("second install: %v\n%s", err, again)
	}
	back, err := CodexUninstall(out)
	if err != nil || string(back) != codexUserConfig {
		t.Fatalf("uninstall: %v\n%q", err, back)
	}
	if st := CodexStatus(out, selfBin(t)); st.State != StateOutdated {
		t.Fatalf("moved: %+v", st)
	}
}

func TestCodexRefusesTheUsersNotify(t *testing.T) {
	self := selfBin(t)
	doc := []byte("notify = [\"my-notifier\", \"--x\"]\n")
	if _, err := CodexInstall(doc, self); !errors.Is(err, ErrForeign) {
		t.Fatalf("foreign notify: %v", err)
	}
	if out, err := CodexUninstall(doc); err != nil || string(out) != string(doc) {
		t.Fatalf("uninstall touched the user's notify: %v %q", err, out)
	}
	if st := CodexStatus(doc, self); st.State != StateNone || st.Detail == "" {
		t.Fatalf("status %+v", st)
	}
	if _, err := CodexInstall([]byte("notify = \"x\"\n"), self); !errors.Is(err, ErrForeign) {
		t.Fatalf("string notify: %v", err)
	}
	if _, err := CodexInstall([]byte("a = [\n"), self); err == nil {
		t.Fatal("malformed TOML installed")
	}
	if _, err := CodexInstall([]byte("[x]\nnotify = 1\n"), self); err != nil {
		t.Fatalf("a table's notify is not codex's: %v", err)
	}
}

// TestClaudeCommandIsTheMarker: cairn's group carries no marker member; a
// group is cairn's only when it is exactly cairn's one hook (any path), and
// a group of the legacy "_cairn" marker is still removed.
func TestClaudeCommandIsTheMarker(t *testing.T) {
	self := selfBin(t)
	out, err := ClaudeInstall([]byte("{}"), self, claudeEvents)
	if err != nil || strings.Contains(string(out), "_cairn") {
		t.Fatalf("%v\n%s", err, out)
	}
	cmd, _ := json.Marshal(claudeCommand("/old/cairn"))
	hook := `{"type":"command","command":` + string(cmd) + `,"timeout":5}`
	foreign := map[string]string{
		"extra key":     `{"matcher":"Bash","hooks":[` + hook + `]}`,
		"second hook":   `{"hooks":[` + hook + `,{"type":"command","command":"notify-send"}]}`,
		"extra in hook": `{"hooks":[` + strings.TrimSuffix(hook, "}") + `,"async":true}]}`,
		"other args":    `{"hooks":[{"type":"command","command":"'/old/cairn' system event --from-hook --tool claude --x"}]}`,
	}
	for name, g := range foreign {
		doc := `{"hooks":{"Stop":[` + g + `]}}`
		if back, err := ClaudeUninstall([]byte(doc)); err != nil || string(back) != doc {
			t.Errorf("%s: treated as cairn's: %v\n%s", name, err, back)
		}
	}
	for name, g := range map[string]string{"older path": `{"hooks":[` + hook + `]}`, "legacy": `{"_cairn":1,"hooks":[{"type":"command","command":"x"}]}`} {
		doc := `{"a":1,"hooks":{"Stop":[` + g + `]}}`
		if back, err := ClaudeUninstall([]byte(doc)); err != nil || string(back) != `{"a":1}` {
			t.Errorf("%s: not removed: %v\n%s", name, err, back)
		}
	}
}
