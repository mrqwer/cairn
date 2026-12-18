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

	"github.com/mrqwer/cairn/v3/internal/agents/approval"
)

// TestUISendRunsFixedArgv: POST /ui/send runs exactly
// cairn agent send <id> --stdin with the text as the job's stdin (a
// browser's CRLF line ends become LF); bad text, an id that is not exact,
// read-only and a missing CSRF field run nothing.
func TestUISendRunsFixedArgv(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "run", "ok")
	l := startActions(t, Options{}, needsFake(), f)
	text := "line one\r\n\tline \"two\"; ünï\r\n--yes"
	resp, body := l.post(t, "/ui/send", url.Values{"conv": {"01C1"}, "text": {text}})
	var job uiJob
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &job) != nil || job.Command != "cairn agent send 01C1 --stdin" {
		t.Fatalf("send: %d %s", resp.StatusCode, body)
	}
	waitAppJob(t, l, job.ID)
	if runs := f.runs(); !slices.Equal(runs, []string{"agent send 01C1 --stdin"}) {
		t.Fatalf("ran %q", runs)
	}
	if b, _ := os.ReadFile(filepath.Join(f.dir, "stdin")); string(b) != "line one\n\tline \"two\"; ünï\n--yes" {
		t.Fatalf("stdin %q", b)
	}
	for name, form := range map[string]url.Values{
		"empty":       {"conv": {"01C1"}, "text": {" \n "}},
		"no text":     {"conv": {"01C1"}},
		"two texts":   {"conv": {"01C1"}, "text": {"a", "b"}},
		"escape":      {"conv": {"01C1"}, "text": {"a\x1b[2Jb"}},
		"lone CR":     {"conv": {"01C1"}, "text": {"a\rb"}},
		"over 32 KiB": {"conv": {"01C1"}, "text": {strings.Repeat("x", approval.MaxText+1)}},
		"prefix id":   {"conv": {"01C"}, "text": {"hi"}},
		"unknown id":  {"conv": {"01ZZ"}, "text": {"hi"}},
		"no conv":     {"text": {"hi"}},
	} {
		if resp, body := l.post(t, "/ui/send", form); resp.StatusCode != http.StatusBadRequest && resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Errorf("%s: %d %s", name, resp.StatusCode, body)
		}
	}
	own := "http://" + l.addr
	resp, _ = l.do(t, http.MethodPost, "/ui/send", "", merge(l.cookie(), map[string]string{"Origin": own, "Content-Type": formType}),
		strings.NewReader(url.Values{"conv": {"01C1"}, "text": {"hi"}}.Encode()))
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("without csrf: %d", resp.StatusCode)
	}
	if runs := f.runs(); len(runs) != 1 {
		t.Fatalf("a refused send ran %q", runs)
	}
	ro := startActions(t, Options{ReadOnly: true}, needsFake(), f)
	if resp, _ := ro.post(t, "/ui/send", url.Values{"conv": {"01C1"}, "text": {"hi"}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("read-only: %d", resp.StatusCode)
	}
	if runs := f.runs(); len(runs) != 1 {
		t.Fatalf("read-only ran %q", runs)
	}
}
