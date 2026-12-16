// Package harness reads what each AI tool is set up with (spec §8.3:
// memory files, skills, plugins, slash commands, MCP servers, cairn's
// hooks) and edits the one thing cairn may add to a tool's own settings:
// its marked event hooks (spec §8.2). Every edit is surgical (jsonedit,
// tomledit): bytes outside cairn's entries stay as they were, and a file
// cairn cannot edit that way is refused, never rewritten.
package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/mrqwer/cairn/v3/internal/confighub/jsonedit"
	"github.com/mrqwer/cairn/v3/internal/confighub/tomledit"
)

// legacyMarker marked cairn's claude hook groups before the command
// itself became the marker; uninstall still removes such groups.
const legacyMarker = "_cairn"

// FromHook is the flag of the event command an installed hook runs. The
// command is the marker of cairn's entries: no extra member, which a tool
// could reject, or drop when it writes its settings back.
const FromHook = "--from-hook"

// Hook states (status).
const (
	StateNone      = "not installed"
	StateInstalled = "installed"
	StateOutdated  = "outdated"
	StateBroken    = "broken"
)

// hookTimeout bounds one hook run, in seconds (the event command returns
// at once).
const hookTimeout = 10

// ErrForeign: the setting cairn would write is already set by the user;
// cairn refuses rather than replace it.
var ErrForeign = errors.New("already set by you")

// EventArgv is the command an installed hook of tool runs.
func EventArgv(self, tool string) []string {
	return []string{self, "system", "event", FromHook, "--tool", tool}
}

// shQuote makes s one shell word: claude runs hook commands through sh.
func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// claudeCommand is the shell line of an installed claude hook.
func claudeCommand(self string) string {
	argv := EventArgv(self, "claude")
	return shQuote(argv[0]) + " " + strings.Join(argv[1:], " ")
}

type hookCmd struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

type hookGroup struct {
	Hooks []hookCmd `json:"hooks"`
}

// claudeGroup is the hook group cairn adds to each event.
func claudeGroup(self string) []byte {
	b, _ := json.Marshal(hookGroup{Hooks: []hookCmd{{Type: "command", Command: claudeCommand(self), Timeout: hookTimeout}}}) // cannot fail
	return b
}

// cairnGroup reports whether a hook group is cairn's, and its command: a
// group of exactly one hook {type: command, command: '<any path>' system
// event --from-hook --tool claude, timeout} and no other member (the path
// may differ: an older cairn's hooks are still found). A group carrying
// the legacy marker member is cairn's too.
func cairnGroup(g json.RawMessage) (string, bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(g, &m) != nil {
		return "", false
	}
	var hs []map[string]json.RawMessage
	_ = json.Unmarshal(m["hooks"], &hs)
	cmd := ""
	if len(hs) > 0 {
		_ = json.Unmarshal(hs[0]["command"], &cmd)
	}
	if _, legacy := m[legacyMarker]; legacy {
		return cmd, true
	}
	if len(m) != 1 || len(hs) != 1 || cmd == "" || cmd != claudeCommand(firstWord(cmd)) {
		return "", false
	}
	var typ string
	_ = json.Unmarshal(hs[0]["type"], &typ)
	for k := range hs[0] {
		if k != "type" && k != "command" && k != "timeout" {
			return "", false
		}
	}
	return cmd, typ == "command"
}

// marked is one cairn group found in a settings.json.
type marked struct {
	event, hash, command string
}

// claudeMarked lists cairn's groups of doc by event (sorted), and the
// events doc has. A document that is not strict JSON, or whose hooks are
// not an object of arrays, is an error.
func claudeMarked(doc []byte) ([]marked, error) {
	if len(bytes.TrimSpace(bytes.TrimPrefix(doc, []byte("\xef\xbb\xbf")))) == 0 {
		return nil, nil
	}
	raw, ok, err := jsonedit.Get(doc, "/hooks")
	if err != nil || !ok {
		return nil, err
	}
	var events map[string]json.RawMessage
	if err := json.Unmarshal(raw, &events); err != nil {
		return nil, fmt.Errorf("hooks is not an object")
	}
	names := make([]string, 0, len(events))
	for n := range events {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []marked
	for _, n := range names {
		var groups []json.RawMessage
		if err := json.Unmarshal(events[n], &groups); err != nil {
			return nil, fmt.Errorf("hooks.%s is not a list", n)
		}
		for _, g := range groups {
			if cmd, ok := cairnGroup(g); ok {
				out = append(out, marked{event: n, hash: jsonedit.ValueHash(g), command: cmd})
			}
		}
	}
	return out, nil
}

// ptr is the JSON pointer of an event's list (RFC 6901 escapes).
func ptr(event string) string {
	return "/hooks/" + strings.ReplaceAll(strings.ReplaceAll(event, "~", "~0"), "/", "~1")
}

// ClaudeInstall adds cairn's marked group to each of events in the
// settings.json doc, replacing an outdated one in place and removing
// cairn's groups of events no longer hooked. Nothing else of doc changes.
// Already as wanted: doc unchanged.
func ClaudeInstall(doc []byte, self string, events []string) ([]byte, error) {
	have, err := claudeMarked(doc)
	if err != nil {
		return nil, err
	}
	want := claudeGroup(self)
	wantHash := jsonedit.ValueHash(json.RawMessage(want))
	out := doc
	for _, ev := range events {
		var mine []marked
		for _, m := range have {
			if m.event == ev {
				mine = append(mine, m)
			}
		}
		switch {
		case len(mine) == 0:
			e, err := jsonedit.AppendElemEdit(out, ptr(ev), want)
			if err != nil {
				return nil, fmt.Errorf("hooks.%s: %w", ev, err)
			}
			out = e.Out
		default:
			if mine[0].hash != wantHash {
				e, err := jsonedit.ReplaceElemEdit(out, ptr(ev), mine[0].hash, nil, want)
				if err != nil {
					return nil, fmt.Errorf("hooks.%s: %w", ev, err)
				}
				out = e.Out
			}
			for _, m := range mine[1:] { // a copy left by hand: one is enough
				if out, err = jsonedit.DeleteElem(out, ptr(ev), m.hash); err != nil {
					return nil, fmt.Errorf("hooks.%s: %w", ev, err)
				}
			}
		}
	}
	var stale []marked
	for _, m := range have {
		if !slices.Contains(events, m.event) {
			stale = append(stale, m)
		}
	}
	return claudeRemove(out, stale)
}

// ClaudeUninstall removes every cairn group of doc (and an event list or
// hooks object left empty by that, even one that was empty before install:
// cairn undo restores exact bytes); nothing else changes.
func ClaudeUninstall(doc []byte) ([]byte, error) {
	have, err := claudeMarked(doc)
	if err != nil {
		return nil, err
	}
	return claudeRemove(doc, have)
}

func claudeRemove(doc []byte, ms []marked) ([]byte, error) {
	out := doc
	var err error
	for _, m := range ms {
		if out, err = jsonedit.DeleteElem(out, ptr(m.event), m.hash); err != nil {
			return nil, fmt.Errorf("hooks.%s: %w", m.event, err)
		}
		if raw, ok, _ := jsonedit.Get(out, ptr(m.event)); ok && isEmpty(raw, '[') {
			if out, err = jsonedit.Delete(out, ptr(m.event)); err != nil {
				return nil, err
			}
		}
	}
	if len(ms) > 0 {
		if raw, ok, _ := jsonedit.Get(out, "/hooks"); ok && isEmpty(raw, '{') {
			if out, err = jsonedit.Delete(out, "/hooks"); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func isEmpty(raw []byte, open byte) bool {
	s := bytes.TrimSpace(raw)
	return len(s) >= 2 && s[0] == open && len(bytes.TrimSpace(s[1:len(s)-1])) == 0
}

// Status is the state of cairn's hooks in one file, with why.
type Status struct {
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
	// Hooked: the file holds cairn's entries (a broken file that does
	// not parse may hold them or not).
	Hooked bool `json:"hooked"`
}

// ClaudeStatus reads doc: installed (every event hooked, running self),
// outdated (cairn moved, or the event set changed), broken (the file does
// not parse, or the cairn a hook runs is gone) or not installed.
func ClaudeStatus(doc []byte, self string, events []string) Status {
	have, err := claudeMarked(doc)
	if err != nil {
		return Status{State: StateBroken, Detail: "cannot read it: " + err.Error()}
	}
	if len(have) == 0 {
		return Status{State: StateNone}
	}
	want := claudeCommand(self)
	var got []string
	for _, m := range have {
		got = append(got, m.event)
		if m.command == want {
			continue
		}
		if p := firstWord(m.command); !executable(p) {
			return Status{StateBroken, "hooks." + m.event + " runs " + p + ", which is not there", true}
		}
		return Status{StateOutdated, "hooks." + m.event + " runs " + firstWord(m.command) + ", not " + self, true}
	}
	slices.Sort(got)
	got = slices.Compact(got)
	w := slices.Sorted(slices.Values(events))
	if !slices.Equal(got, w) {
		return Status{StateOutdated, "hooks " + strings.Join(got, ",") + ", want " + strings.Join(w, ","), true}
	}
	return Status{State: StateInstalled, Hooked: true}
}

// firstWord is the program of a hook's shell line: one single-quoted word
// as cairn writes it, else up to the first space.
func firstWord(cmd string) string {
	if strings.HasPrefix(cmd, "'") {
		var b strings.Builder
		for s := cmd[1:]; s != ""; {
			i := strings.IndexByte(s, '\'')
			if i < 0 {
				return b.String() + s
			}
			b.WriteString(s[:i])
			s = s[i+1:]
			if !strings.HasPrefix(s, `\''`) {
				return b.String()
			}
			b.WriteByte('\'')
			s = s[3:]
		}
		return b.String()
	}
	w, _, _ := strings.Cut(cmd, " ")
	return w
}

func executable(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0
}

// codexNotify reads the top-level notify of a codex config.toml: the argv
// (nil when absent), whether it is cairn's, and an error for a document
// that is not TOML or a notify that is not a list of strings.
func codexNotify(doc []byte) (argv []string, set, mine bool, err error) {
	var v struct {
		Notify any `toml:"notify"`
	}
	if err := toml.Unmarshal(doc, &v); err != nil {
		return nil, false, false, fmt.Errorf("not TOML: %w", err)
	}
	if v.Notify == nil {
		return nil, false, false, nil
	}
	list, ok := v.Notify.([]any)
	if !ok {
		return nil, true, false, nil
	}
	for _, x := range list {
		s, ok := x.(string)
		if !ok {
			return nil, true, false, nil
		}
		argv = append(argv, s)
	}
	mine = len(argv) >= 4 && argv[1] == "system" && argv[2] == "event" && argv[3] == FromHook
	return argv, true, mine, nil
}

// tomlArray renders argv as a TOML inline array of basic strings (JSON
// string escapes are valid TOML).
func tomlArray(argv []string) []byte {
	parts := make([]string, len(argv))
	for i, a := range argv {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(a) // a string cannot fail
		parts[i] = strings.TrimSpace(buf.String())
	}
	return []byte("[" + strings.Join(parts, ", ") + "]")
}

// CodexInstall sets notify in a codex config.toml to cairn's event argv.
// A notify of the user's own is ErrForeign: codex runs one notify
// program, and cairn does not replace it.
func CodexInstall(doc []byte, self string) ([]byte, error) {
	_, set, mine, err := codexNotify(doc)
	if err != nil {
		return nil, err
	}
	if set && !mine {
		return nil, fmt.Errorf("notify is %w (codex runs one notify program): remove or chain it by hand, then install again", ErrForeign)
	}
	out, err := tomledit.SetTopKey(doc, "notify", tomlArray(EventArgv(self, "codex")))
	if errors.Is(err, tomledit.ErrUnchanged) {
		return doc, nil
	}
	return out, err
}

// CodexUninstall removes notify when it is cairn's; another notify stays.
func CodexUninstall(doc []byte) ([]byte, error) {
	_, _, mine, err := codexNotify(doc)
	if err != nil || !mine {
		return doc, err
	}
	return tomledit.DeleteTopKey(doc, "notify")
}

// CodexStatus reads doc as ClaudeStatus does.
func CodexStatus(doc []byte, self string) Status {
	argv, set, mine, err := codexNotify(doc)
	switch {
	case err != nil:
		return Status{State: StateBroken, Detail: "cannot read it: " + err.Error()}
	case !set:
		return Status{State: StateNone}
	case !mine:
		return Status{State: StateNone, Detail: "notify is your own program; cairn leaves it"}
	case slices.Equal(argv, EventArgv(self, "codex")):
		return Status{State: StateInstalled, Hooked: true}
	case !executable(argv[0]):
		return Status{StateBroken, "notify runs " + argv[0] + ", which is not there", true}
	}
	return Status{StateOutdated, "notify runs " + argv[0] + ", not " + self, true}
}
