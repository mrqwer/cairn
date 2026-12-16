package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/view"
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
	// The web keeps every TUI key but two (Rulings): q closes the detail
	// or help instead of quitting, and Tab / Shift-Tab are the browser's
	// focus keys (screens switch with 1–8 and [ ]).
	var tui []view.KeyHelp
	for _, k := range view.GlobalKeys {
		if k.Key != "Tab / Shift-Tab" {
			tui = append(tui, k)
		}
	}
	if len(tui) != len(view.GlobalKeys)-1 {
		t.Fatalf("GlobalKeys has no Tab / Shift-Tab row: %v", view.GlobalKeys)
	}
	if len(view.WebKeys) != len(tui) {
		t.Fatalf("web has %d keys, want %d", len(view.WebKeys), len(tui))
	}
	for i, k := range tui {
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
	for _, need := range []string{"'J'", "'K'", "'q'", "'['", "data-action-key"} {
		if !strings.Contains(js, need) {
			t.Errorf("cairn.js lacks %s", need)
		}
	}
	if strings.Contains(js, "'Tab'") {
		t.Error("cairn.js binds Tab: it is the browser's focus key")
	}
}

// TestJSSwapKeepsFocusAndShowsNotFound: a swap puts the focus back on
// the element that had it (by id, else by its data key or href), and a
// 404 that carries a <main> (an unknown id after a slow load) is shown
// instead of leaving the page loading.
func TestJSSwapKeepsFocusAndShowsNotFound(t *testing.T) {
	js := string(mustStatic("cairn.js"))
	for _, need := range []string{
		"function focusKey(el)",
		"function refocus(next, key)",
		"var key = focusKey(doc.activeElement);",
		"refocus(next, key);",
		"r.ok || r.status === 404",
	} {
		if !strings.Contains(js, need) {
			t.Errorf("cairn.js lacks %q", need)
		}
	}
	// The fragment of an unknown id is such a 404.
	l := start(t, Options{}, dataFake())
	resp, body := l.get(t, "/knowledge/gone.md?frag=main")
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(body, `id="main"`) {
		t.Fatalf("unknown id fragment: %d\n%s", resp.StatusCode, body)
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
	if strings.Contains(help, "Tab") {
		t.Errorf("help offers Tab, the browser's focus key:\n%s", help)
	}
	// The shared key map (view.KeyMap) keys a note's edit and archive.
	_, body = l.get(t, "/knowledge/api%2Fpool.md")
	for _, key := range []string{"e", "d"} {
		if !strings.Contains(body, `<li data-action-key="`+key+`">`) {
			t.Errorf("action %s has no key hook", key)
		}
	}
}
