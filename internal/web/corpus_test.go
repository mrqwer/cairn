package web

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/mrqwer/cairn/v3/internal/testenv"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/run"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
)

var hrefRE = regexp.MustCompile(`\shref="([^"]*)"`)

// checkBody fails when a page or fragment shows a leak, holds an escape
// or a control character, or has an element, attribute or link that did
// not come from the templates.
func checkBody(t *testing.T, what, body string) {
	t.Helper()
	if !utf8.ValidString(body) {
		t.Errorf("%s: invalid UTF-8", what)
	}
	for _, leak := range viewtest.Leaks() {
		if strings.Contains(body, leak) || strings.Contains(html.UnescapeString(body), leak) {
			t.Errorf("%s: %q reached the page", what, leak)
		}
	}
	for _, bad := range []string{"\x1b", "\u009b", "\u0085", "\u202e", "\u2066", "\x00", "\x07", "<script>alert", "<img"} {
		if strings.Contains(body, bad) {
			t.Errorf("%s: %q reached the page", what, bad)
		}
	}
	for _, m := range tagRE.FindAllStringSubmatch(body, -1) {
		if !allowedTags[strings.ToLower(m[2])] {
			t.Errorf("%s: element <%s> from data", what, m[2])
		}
		for _, a := range attrRE.FindAllStringSubmatch(m[3], -1) {
			name := strings.ToLower(a[1])
			if !allowedAttrs[name] {
				t.Errorf("%s: attribute %s in %s", what, name, m[0])
			}
			if (name == "href" || name == "src" || name == "action") && !sameOrigin(html.UnescapeString(strings.Trim(a[2], `"'`))) {
				t.Errorf("%s: %s=%s does not stay on this origin", what, name, a[2])
			}
		}
	}
}

// corpusCLI is a runner whose cairn is the real CLI over the fixture's
// home, on a private tmux socket with no server (nothing reaches the
// default one).
func corpusCLI(t *testing.T, fx viewtest.Fixture) *run.Runner {
	t.Helper()
	bin, err := run.ResolveBinary()
	if err != nil {
		t.Fatal(err)
	}
	tmp := testenv.SocketDir(t)
	env := append(childEnv(t, fx.Dir), "CAIRN_WEB_CHILD=cli", "TMUX_TMPDIR="+tmp,
		fmt.Sprintf("CAIRN_TMUX_SOCKET=cairn-test-corpus-%d", os.Getpid()))
	return run.NewRunner(bin, "web", "web", "", env)
}

// TestCorpusWeb serves the corpus fixture (the real Source over a temp
// home) with the real CLI behind its previews and visits every page,
// detail, fragment and preview it links to, and every /api/v1 response.
func TestCorpusWeb(t *testing.T) {
	fx := viewtest.NewFixture(t, viewtest.Small)
	r := corpusCLI(t, fx)
	l := startWith(t, Options{}, fx.Source(), func(s *Server) { s.d.Runner, s.d.Tools = r, testTools })
	t.Cleanup(l.s.stopJobs)

	queue := []string{}
	for _, id := range view.Screens {
		queue = append(queue, entry(id))
	}
	seen := map[string]bool{}
	var pages, previews int
	var all strings.Builder
	for len(queue) > 0 && len(seen) < 600 {
		p := queue[0]
		queue = queue[1:]
		if seen[p] {
			continue
		}
		seen[p] = true
		resp, body := l.get(t, p)
		if resp.StatusCode >= 500 {
			t.Errorf("%s: %d", p, resp.StatusCode)
		}
		checkBody(t, p, body)
		all.WriteString(body)
		if strings.HasPrefix(p, "/actions/") {
			previews++
			continue // a preview's links lead back to the pages
		}
		pages++
		u, err := url.Parse(p)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		q.Set("frag", "main")
		_, frag := l.get(t, u.Path+"?"+q.Encode())
		checkBody(t, p+" (fragment)", frag)
		for _, m := range hrefRE.FindAllStringSubmatch(body, -1) {
			h := html.UnescapeString(m[1])
			if strings.HasPrefix(h, "/") && !strings.HasPrefix(h, "/static/") && !strings.HasPrefix(h, "/events") && !seen[h] {
				queue = append(queue, h)
			}
		}
	}
	t.Logf("%d pages and %d previews", pages, previews)
	if previews == 0 || pages < 20 {
		t.Fatalf("the crawl reached %d pages and %d previews", pages, previews)
	}
	// The fixture reached the pages: rows, the corpus as text, the masks.
	for _, want := range []string{"project-01", "conversation 1", "mcp.corpus", esc("<script>alert(1)</script>"), "[redacted]"} {
		if !strings.Contains(all.String(), want) {
			t.Errorf("no page shows %q", want)
		}
	}

	for name := range apis {
		path := "/api/v1/" + name
		resp, body := l.do(t, http.MethodGet, path, "", l.bearer(), nil)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("%s: %d %s", path, resp.StatusCode, body)
		}
		viewtest.CheckJSON(t, path, []byte(body))
	}
}

// TestCorpusWebJob: a job whose output holds the secrets and the corpus
// shows neither on its page, its fragment or the command log.
func TestCorpusWebJob(t *testing.T) {
	fx := viewtest.NewFixture(t, viewtest.Small)
	f := newFakeCLI(t)
	f.write(t, "run", "corpus")
	f.write(t, "preview", `{"ops":[],"load_errors":[],"notes":[]}`+"\n")
	l := startActions(t, Options{}, fx.Source(), f)
	form, _ := l.preview(t, "ws.apply", "project=project-00")
	job := l.confirm(t, "ws.apply", form)
	body := l.waitJob(t, job)
	if !strings.Contains(body, "token [redacted]") {
		t.Fatalf("the job's output is not on its page:\n%s", body)
	}
	checkBody(t, job, body)
	_, frag := l.get(t, job+"?frag=main")
	checkBody(t, job+" (fragment)", frag)
	for _, id := range view.Screens {
		_, page := l.get(t, entry(id))
		checkBody(t, entry(id)+" after the job", page)
	}
	if b, err := os.ReadFile(filepath.Join(f.dir, "ran")); err != nil || !strings.Contains(string(b), "sync project-00 --yes") {
		t.Fatalf("ran %q (%v)", b, err)
	}
}
