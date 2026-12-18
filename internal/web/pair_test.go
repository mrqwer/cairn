package web

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// postPair posts code to /pair as the server's own page would.
func postPair(t *testing.T, l *live, code string, hdr map[string]string) (*http.Response, string) {
	t.Helper()
	h := map[string]string{"Origin": "http://" + l.addr, "Sec-Fetch-Site": "same-origin",
		"Content-Type": "application/x-www-form-urlencoded"}
	for k, v := range hdr {
		h[k] = v
	}
	return l.do(t, http.MethodPost, "/pair", "", h, strings.NewReader(url.Values{"code": {code}}.Encode()))
}

func TestPairRightCodeSetsCookie(t *testing.T) {
	l := start(t, Options{}, nil)
	if err := WritePair(l.s.d.Dirs, "123456", time.Now()); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(PairFile(l.s.d.Dirs))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("pair file: %v %v", fi, err)
	}
	resp, body := postPair(t, l, "123 456", nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/" {
		t.Fatalf("%d %v %s", resp.StatusCode, resp.Header, body)
	}
	ref, _ := l.do(t, http.MethodGet, "/?t="+l.s.token, "", nil, nil)
	if got, want := resp.Header.Get("Set-Cookie"), ref.Header.Get("Set-Cookie"); got == "" || got != want {
		t.Errorf("cookie %q, want %q", got, want)
	}
	if _, err := os.Stat(PairFile(l.s.d.Dirs)); !os.IsNotExist(err) {
		t.Errorf("pair file kept: %v", err)
	}
	if resp, _ := postPair(t, l, "123456", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("code spent twice: %d", resp.StatusCode)
	}
}

func TestPairAllowedReadOnly(t *testing.T) {
	l := start(t, Options{ReadOnly: true}, nil)
	_ = WritePair(l.s.d.Dirs, "123456", time.Now())
	if resp, _ := postPair(t, l, "123456", nil); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("read-only: %d", resp.StatusCode)
	}
}

func TestPairVoidAfterFiveWrong(t *testing.T) {
	l := start(t, Options{}, nil)
	_ = WritePair(l.s.d.Dirs, "123456", time.Now())
	for i := 0; i < PairTries; i++ {
		if resp, _ := postPair(t, l, "000000", nil); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("wrong %d: %d", i, resp.StatusCode)
		}
	}
	if resp, _ := postPair(t, l, "123456", nil); resp.StatusCode != http.StatusUnauthorized || len(resp.Cookies()) != 0 {
		t.Errorf("right after five wrong: %d", resp.StatusCode)
	}
	if _, err := os.Stat(PairFile(l.s.d.Dirs)); !os.IsNotExist(err) {
		t.Errorf("pair file kept: %v", err)
	}
}

func TestPairExpired(t *testing.T) {
	l := start(t, Options{}, nil)
	now := time.Now().Add(-PairTTL - time.Second)
	_ = WritePair(l.s.d.Dirs, "123456", now)
	if resp, _ := postPair(t, l, "123456", nil); resp.StatusCode != http.StatusUnauthorized || len(resp.Cookies()) != 0 {
		t.Errorf("expired: %d", resp.StatusCode)
	}
	if _, err := os.Stat(PairFile(l.s.d.Dirs)); !os.IsNotExist(err) {
		t.Errorf("expired file kept: %v", err)
	}
}

func TestPairNoFile(t *testing.T) {
	l := start(t, Options{}, nil)
	if resp, _ := postPair(t, l, "123456", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no file: %d", resp.StatusCode)
	}
}

func TestPairCrossOrigin(t *testing.T) {
	l := start(t, Options{}, nil)
	_ = WritePair(l.s.d.Dirs, "123456", time.Now())
	for _, h := range []map[string]string{{"Origin": "https://evil"}, {"Sec-Fetch-Site": "cross-site"}} {
		if resp, _ := postPair(t, l, "123456", h); resp.StatusCode != http.StatusForbidden || len(resp.Cookies()) != 0 {
			t.Errorf("%v: %d", h, resp.StatusCode)
		}
	}
	if _, err := os.Stat(PairFile(l.s.d.Dirs)); err != nil {
		t.Errorf("a foreign post spent the code: %v", err)
	}
}

func TestPairBodyLimit(t *testing.T) {
	l := start(t, Options{}, nil)
	_ = WritePair(l.s.d.Dirs, "123456", time.Now())
	resp, _ := postPair(t, l, strings.Repeat("1", 4096), nil)
	if resp.StatusCode == http.StatusSeeOther || resp.StatusCode == http.StatusOK {
		t.Errorf("4 KB body: %d", resp.StatusCode)
	}
}

func TestUnauthorizedPageHasCodeForm(t *testing.T) {
	l := start(t, Options{}, nil)
	resp, body := l.do(t, http.MethodGet, "/", "", nil, nil)
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, `<form method="post" action="/pair"`) ||
		!strings.Contains(body, `inputmode="numeric"`) {
		t.Errorf("%d %s", resp.StatusCode, body)
	}
}

func TestPairCodeNeverLogged(t *testing.T) {
	l := start(t, Options{}, nil)
	_ = WritePair(l.s.d.Dirs, "123456", time.Now())
	postPair(t, l, "654321", nil)
	postPair(t, l, "123456", nil)
	if strings.Contains(l.stderr.String(), "123456") || strings.Contains(l.stderr.String(), "654321") {
		t.Errorf("code in stderr: %s", l.stderr.String())
	}
}

func TestPairFailsClosedWhenCountCannotBeKept(t *testing.T) {
	l := start(t, Options{}, nil)
	_ = WritePair(l.s.d.Dirs, "123456", time.Now())
	dir := filepath.Dir(PairFile(l.s.d.Dirs))
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if f, err := os.CreateTemp(dir, "probe"); err == nil { // root ignores modes
		_ = f.Close()
		t.Skip("directory stays writable")
	}
	if resp, _ := postPair(t, l, "000000", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong: %d", resp.StatusCode)
	}
	if resp, _ := postPair(t, l, "123456", nil); resp.StatusCode != http.StatusUnauthorized || len(resp.Cookies()) != 0 {
		t.Errorf("right code after an unkept count: %d", resp.StatusCode)
	}
}

// TestPairFileIgnoresRuntimeDir: the code is kept in the state dir, so a
// CLI and a server whose runtime dirs differ (launchd gives its jobs
// another $TMPDIR on macOS) still meet.
func TestPairFileIgnoresRuntimeDir(t *testing.T) {
	l := start(t, Options{}, nil)
	cli := l.s.d.Dirs
	cli.Runtime = t.TempDir()
	if err := WritePair(cli, "123456", time.Now()); err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(cli.State, "web", "pair.json"); PairFile(cli) != want {
		t.Errorf("pair file %s, want %s", PairFile(cli), want)
	}
	if resp, body := postPair(t, l, "123456", nil); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
}
