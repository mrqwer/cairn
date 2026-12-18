package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/view"
)

// TestUIScreenRedacts: GET /ui/screen is the pane's text as the source
// made it (already redacted and safe) and live; bad ids are refused.
func TestUIScreenRedacts(t *testing.T) {
	f := dataFake()
	f.Screens = map[string]view.ScreenJSON{"01C1": {Text: "ok [redacted]", Live: true}}
	l := start(t, Options{}, f)
	resp, body := l.get(t, "/ui/screen?conv=01C1")
	var s view.ScreenJSON
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &s) != nil || !s.Live || s.Text != "ok [redacted]" {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if resp, body := l.get(t, "/ui/screen?conv=01C9"); resp.StatusCode != http.StatusOK || !strings.Contains(body, `"live": false`) {
		t.Errorf("no pane: %d %s", resp.StatusCode, body)
	}
	for _, q := range []string{"", "conv=../x", "conv=-x"} {
		if resp, _ := l.get(t, "/ui/screen?"+q); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%q: %d", q, resp.StatusCode)
		}
	}
}

// TestUIKeysFixedArgv: POST /ui/keys runs exactly cairn agent keys <id>
// <key> for an allowed key; anything else, read-only and a missing CSRF
// field run nothing.
func TestUIKeysFixedArgv(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "run", "ok")
	l := startActions(t, Options{}, needsFake(), f)
	resp, body := l.post(t, "/ui/keys", url.Values{"conv": {"01C1"}, "key": {"Enter"}})
	var job uiJob
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &job) != nil || job.Command != "cairn agent keys 01C1 Enter" {
		t.Fatalf("keys: %d %s", resp.StatusCode, body)
	}
	waitAppJob(t, l, job.ID)
	if runs := f.runs(); !slices.Equal(runs, []string{"agent keys 01C1 Enter"}) {
		t.Fatalf("ran %q", runs)
	}
	for name, form := range map[string]url.Values{
		"C-d":       {"conv": {"01C1"}, "key": {"C-d"}},
		"smuggled":  {"conv": {"01C1"}, "key": {"Enter;kill-server"}},
		"lowercase": {"conv": {"01C1"}, "key": {"enter"}},
		"two keys":  {"conv": {"01C1"}, "key": {"Enter", "Escape"}},
		"no key":    {"conv": {"01C1"}},
		"flag":      {"conv": {"01C1"}, "key": {"-t"}},
		"prefix id": {"conv": {"01C"}, "key": {"Enter"}},
		"unknown":   {"conv": {"01ZZ"}, "key": {"Enter"}},
		"no conv":   {"key": {"Enter"}},
	} {
		if resp, body := l.post(t, "/ui/keys", form); resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, resp.StatusCode, body)
		}
	}
	own := "http://" + l.addr
	resp, _ = l.do(t, http.MethodPost, "/ui/keys", "", merge(l.cookie(), map[string]string{"Origin": own, "Content-Type": formType}),
		strings.NewReader(url.Values{"conv": {"01C1"}, "key": {"Enter"}}.Encode()))
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("without csrf: %d", resp.StatusCode)
	}
	if runs := f.runs(); len(runs) != 1 {
		t.Fatalf("a refused key ran %q", runs)
	}
	ro := startActions(t, Options{ReadOnly: true}, needsFake(), f)
	if resp, _ := ro.post(t, "/ui/keys", url.Values{"conv": {"01C1"}, "key": {"Enter"}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("read-only: %d", resp.StatusCode)
	}
	if runs := f.runs(); len(runs) != 1 {
		t.Fatalf("read-only ran %q", runs)
	}
	_, _ = os.Stat(filepath.Join(f.dir, "ran"))
}
