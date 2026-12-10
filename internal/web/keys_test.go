package web

import (
	"regexp"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/view"
)

// keyRowRE is one row of cairn.js's key table: the help label of the
// view.WebKeys row it implements and the KeyboardEvent.key values it binds.
var keyRowRE = regexp.MustCompile(`\{ help: '([^']*)', keys: \[([^\]]*)\]`)

// TestJSKeysMatchView: cairn.js binds exactly the keys of view.WebKeys, in
// help order, each to at least one key value, so the help lists only keys
// that work (spec §7: the same keys in both surfaces).
func TestJSKeysMatchView(t *testing.T) {
	js := string(mustStatic("cairn.js"))
	rows := keyRowRE.FindAllStringSubmatch(js, -1)
	var got []string
	for _, r := range rows {
		got = append(got, r[1])
		if strings.TrimSpace(r[2]) == "" {
			t.Errorf("key %q binds no key value", r[1])
		}
	}
	var want []string
	for _, k := range view.WebKeys {
		want = append(want, k.Key)
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("cairn.js keys:\n %q\nview.WebKeys:\n %q", got, want)
	}
	// The web keeps every TUI key but quit: q closes the detail or help.
	if len(view.WebKeys) != len(view.GlobalKeys) {
		t.Errorf("web has %d keys, TUI %d", len(view.WebKeys), len(view.GlobalKeys))
	}
	for i, k := range view.GlobalKeys {
		w := view.WebKeys[i]
		if strings.HasPrefix(k.Key, "q") {
			if w.Key != "q" || strings.Contains(w.Label, "quit") {
				t.Errorf("web q: %+v", w)
			}
			continue
		}
		if w != k {
			t.Errorf("web key %+v differs from TUI %+v", w, k)
		}
	}
	for _, need := range []string{"'Tab'", "'J'", "'K'", "'q'", "data-action-key"} {
		if !strings.Contains(js, need) {
			t.Errorf("cairn.js lacks %s", need)
		}
	}
}

// TestHelpListsWebKeysAndActionKeys: ? lists view.WebKeys (no quit, no
// Ctrl-C) and the screen's action keys, which open their command block.
func TestHelpListsWebKeysAndActionKeys(t *testing.T) {
	l := start(t, Options{}, dataFake())
	_, body := l.get(t, "/history/000003")
	help := body[strings.Index(body, `<details class="help" id="help">`):]
	help = help[:strings.Index(help, "</details>")]
	for _, k := range view.WebKeys {
		if !strings.Contains(help, `<dt class="mono">`+esc(k.Key)+`</dt><dd>`+esc(k.Label)+`</dd>`) {
			t.Errorf("help lacks %q", k.Key)
		}
	}
	if strings.Contains(help, "Ctrl-C") || strings.Contains(help, ">quit<") {
		t.Errorf("help offers quit:\n%s", help)
	}
	for _, key := range []string{"u", "R"} {
		if !strings.Contains(body, `<li data-action-key="`+key+`">`) {
			t.Errorf("action %s has no key hook", key)
		}
	}
}
