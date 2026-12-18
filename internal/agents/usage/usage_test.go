package usage

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/events"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

const secret = "sk-ant-oat01-SECRET-TOKEN-never-shown"

var now = time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

func write(t *testing.T, p, s string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

// noSecret fails when the token shows anywhere in a's JSON.
func noSecret(t *testing.T, a any) {
	t.Helper()
	b, _ := json.Marshal(a)
	if strings.Contains(string(b), "SECRET") {
		t.Fatalf("the token leaked: %s", b)
	}
}

// claudeServer is a fake usage endpoint (TLS) answering status and body,
// recording the headers of the last request.
func claudeServer(t *testing.T, status int, body string) (*httptest.Server, *atomic.Value, *atomic.Int32) {
	t.Helper()
	var hdr atomic.Value
	var hits atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		hdr.Store(r.Header.Clone())
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(s.Close)
	return s, &hdr, &hits
}

func claudeTarget(t *testing.T, name string) Target {
	home := t.TempDir()
	dir := filepath.Join(home, ".claude")
	if name != "main" {
		dir = filepath.Join(home, "accounts", name)
	}
	return Target{Tool: "claude", Name: name, Source: SourceClaudeOAuth, Dir: dir, Home: home}
}

func creds(t *testing.T, tg Target, expires int64, mode os.FileMode) {
	write(t, filepath.Join(tg.Dir, ".credentials.json"),
		`{"claudeAiOauth":{"accessToken":"`+secret+`","refreshToken":"r-SECRET","expiresAt":`+strconv.FormatInt(expires, 10)+`,"subscriptionType":"max"}}`, mode)
}

func TestClaudeFetchesWithTheAccountsToken(t *testing.T) {
	s, hdr, _ := claudeServer(t, 200, `{"limits":[{"kind":"session","percent":52,"resets_at":"2026-12-15T14:14:00Z"},
		{"kind":"weekly_all","percent":15.5,"resets_at":"2026-12-19T00:00:00Z"},
		{"kind":"weekly_model","percent":92,"scope":{"model":{"display_name":"Opus"}}},{"kind":"x","percent":null}]}`)
	tg := claudeTarget(t, "work")
	creds(t, tg, now.Add(time.Hour).UnixMilli(), 0o600)
	write(t, filepath.Join(tg.Dir, ".claude.json"), `{"oauthAccount":{"emailAddress":"w@example.com"},"projects":{}}`, 0o644)
	f := Fetcher{Client: s.Client(), ClaudeURL: s.URL, Now: func() time.Time { return now }}
	a := f.Fetch(context.Background(), tg)
	if a.State != StateOK || a.Email != "w@example.com" || a.Plan != "max" || len(a.Windows) != 3 {
		t.Fatalf("%+v", a)
	}
	if w := a.Windows[0]; w.Label != "5h" || w.Percent != 52 || !w.ResetsAt.Equal(time.Date(2026, 12, 15, 14, 14, 0, 0, time.UTC)) {
		t.Fatalf("%+v", w)
	}
	if a.Windows[1].Label != "7d" || a.Windows[2].Label != "7d Opus" || a.Worst() != 92 {
		t.Fatalf("%+v", a.Windows)
	}
	h := hdr.Load().(http.Header)
	if h.Get("Authorization") != "Bearer "+secret || h.Get("User-Agent") != "cairn" || h.Get("anthropic-beta") != "oauth-2025-04-20" {
		t.Fatalf("headers %v", h)
	}
	noSecret(t, a)
}

func TestClaudeMainReadsTheHomeClaudeJSON(t *testing.T) {
	s, _, _ := claudeServer(t, 200, `{"five_hour":{"utilization":10,"resets_at":"2026-12-15T13:00:00Z"},"seven_day":{"utilization":40},"seven_day_opus":{"utilization":null},"seven_day_sonnet":{"utilization":5},"extra_usage":{"utilization":99}}`)
	tg := claudeTarget(t, "main")
	creds(t, tg, 0, 0o600)
	write(t, filepath.Join(tg.Home, ".claude.json"), `{"oauthAccount":{"emailAddress":"m@example.com"}}`, 0o600)
	a := Fetcher{Client: s.Client(), ClaudeURL: s.URL, Now: func() time.Time { return now }}.Fetch(context.Background(), tg)
	if a.State != StateOK || a.Email != "m@example.com" {
		t.Fatalf("%+v", a)
	}
	var got []string
	for _, w := range a.Windows {
		got = append(got, w.Label+"="+strconv.FormatFloat(w.Percent, 'f', -1, 64))
	}
	if strings.Join(got, " ") != "5h=10 7d=40 7d sonnet=5" {
		t.Fatalf("%v", got)
	}
}

func TestClaudeExpiredAndRefused(t *testing.T) {
	s, _, hits := claudeServer(t, 401, `{"error":"x"}`)
	f := Fetcher{Client: s.Client(), ClaudeURL: s.URL, Now: func() time.Time { return now }}
	// Past its own expiry: idle (the tool renews it when it runs), not
	// expired; nothing is asked.
	tg := claudeTarget(t, "work")
	creds(t, tg, now.Add(-time.Minute).UnixMilli(), 0o600)
	a := f.Fetch(context.Background(), tg)
	if a.State != StateIdle || a.Note != "token renews when claude next runs on work" || hits.Load() != 0 {
		t.Fatalf("%+v hits %d", a, hits.Load())
	}
	// Refused by the endpoint.
	creds(t, tg, now.Add(time.Hour).UnixMilli(), 0o600)
	if a = f.Fetch(context.Background(), tg); a.State != StateExpired || a.Note != "login expired — cairn account login claude work" || hits.Load() != 1 {
		t.Fatalf("%+v", a)
	}
	noSecret(t, a)
	// Readable by others, or a link: refused, nothing asked.
	creds(t, tg, now.Add(time.Hour).UnixMilli(), 0o640)
	if a = f.Fetch(context.Background(), tg); a.State != StateError || !strings.Contains(a.Note, "owner-only") || hits.Load() != 1 {
		t.Fatalf("%+v", a)
	}
	other := claudeTarget(t, "x")
	creds(t, other, now.Add(time.Hour).UnixMilli(), 0o600)
	p := filepath.Join(tg.Dir, ".credentials.json")
	_ = os.Remove(p)
	if err := os.Symlink(filepath.Join(other.Dir, ".credentials.json"), p); err != nil {
		t.Fatal(err)
	}
	if a = f.Fetch(context.Background(), tg); a.State != StateError || hits.Load() != 1 {
		t.Fatalf("link followed: %+v", a)
	}
	// No login file.
	if a = f.Fetch(context.Background(), claudeTarget(t, "new")); a.State != StateLoggedOut || hits.Load() != 1 {
		t.Fatalf("%+v", a)
	}
	// A server error and a plain-HTTP endpoint.
	s5, _, _ := claudeServer(t, 500, ``)
	creds(t, tg2(t, &tg), now.Add(time.Hour).UnixMilli(), 0o600)
	if a = (Fetcher{Client: s5.Client(), ClaudeURL: s5.URL, Now: f.Now}).Fetch(context.Background(), tg); a.State != StateError || !strings.Contains(a.Note, "500") {
		t.Fatalf("%+v", a)
	}
	if a = (Fetcher{ClaudeURL: "http://127.0.0.1:1/x", Now: f.Now}).Fetch(context.Background(), tg); a.State != StateError || !strings.Contains(a.Note, "https") {
		t.Fatalf("%+v", a)
	}
}

// tg2 makes tg a fresh account (its credentials replaced).
func tg2(t *testing.T, tg *Target) Target {
	*tg = claudeTarget(t, "work")
	return *tg
}

// fakeCodex writes a codex that answers app-server on stdio: initialize,
// then answer2 to id 2; it records CODEX_HOME and its argv in log.
func fakeCodex(t *testing.T, answer2 string) (bin, log string) {
	t.Helper()
	d := t.TempDir()
	log = filepath.Join(d, "log")
	bin = filepath.Join(d, "codex")
	write(t, bin, `#!/bin/sh
echo "argv=$*" > "`+log+`"
echo "home=${CODEX_HOME-unset}" >> "`+log+`"
while IFS= read -r line; do
  case "$line" in
    *'"id":1'*) echo 'note: not json'; echo '{"id":1,"result":{"userAgent":"x"}}' ;;
    *'"id":2'*) echo '{"method":"other","params":{}}'; echo '`+answer2+`' ;;
  esac
done
`, 0o755)
	return bin, log
}

func idToken(claims string) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"none"}`)) + "." + enc([]byte(claims)) + ".SECRET-sig"
}

func codexTarget(t *testing.T, bin, name string) Target {
	dir := filepath.Join(t.TempDir(), name)
	tg := Target{Tool: "codex", Name: name, Source: SourceCodexAppServer, Dir: dir, LoggedIn: "auth.json", Binary: "codex", EnvVar: "CODEX_HOME"}
	if name != "main" {
		tg.Env = []string{"CODEX_HOME=" + dir}
	}
	return tg
}

func lookAt(bin string) func(string) (string, error) {
	return func(n string) (string, error) {
		if n != "codex" {
			return "", errors.New("no " + n)
		}
		return bin, nil
	}
}

func TestCodexAsksAppServerOnTheAccount(t *testing.T) {
	bin, log := fakeCodex(t, `{"id":2,"result":{"rateLimits":{"primary":{"usedPercent":1}},"rateLimitsByLimitId":{"codex":{"primary":{"usedPercent":61,"windowDurationMins":300,"resetsAt":1797343200},"secondary":{"usedPercent":93.5,"windowDurationMins":10080},"planType":"pro"}}}}`)
	tg := codexTarget(t, bin, "work")
	write(t, filepath.Join(tg.Dir, "auth.json"), `{"tokens":{"id_token":"`+idToken(`{"email":"c@example.com","https://api.openai.com/auth":{"chatgpt_plan_type":"plus"}}`)+`","access_token":"SECRET"}}`, 0o600)
	f := Fetcher{LookPath: lookAt(bin), Environ: []string{"PATH=/usr/bin:/bin", "CODEX_HOME=/inherited"}}
	a := f.Fetch(context.Background(), tg)
	if a.State != StateOK || a.Email != "c@example.com" || a.Plan != "pro" || len(a.Windows) != 2 {
		t.Fatalf("%+v", a)
	}
	if w := a.Windows[0]; w.Label != "5h" || w.Percent != 61 || w.ResetsAt.Unix() != 1797343200 || a.Windows[1].Label != "7d" {
		t.Fatalf("%+v", a.Windows)
	}
	b, _ := os.ReadFile(log)
	if string(b) != "argv=app-server --stdio\nhome="+tg.Dir+"\n" {
		t.Fatalf("log %q", b)
	}
	noSecret(t, a)
	// main: the inherited variable is removed.
	tm := codexTarget(t, bin, "main")
	write(t, filepath.Join(tm.Dir, "auth.json"), `{}`, 0o600)
	if a := f.Fetch(context.Background(), tm); a.State != StateOK {
		t.Fatalf("%+v", a)
	}
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "home=unset") {
		t.Fatalf("log %q", b)
	}
}

func TestCodexStates(t *testing.T) {
	bin, _ := fakeCodex(t, `{"id":2,"error":{"code":-1,"message":"not logged in: auth required"}}`)
	tg := codexTarget(t, bin, "work")
	f := Fetcher{LookPath: lookAt(bin), Environ: []string{}}
	if a := f.Fetch(context.Background(), tg); a.State != StateLoggedOut {
		t.Fatalf("%+v", a)
	}
	write(t, filepath.Join(tg.Dir, "auth.json"), `{}`, 0o600)
	if a := f.Fetch(context.Background(), tg); a.State != StateExpired || a.Note != "login expired — cairn account login codex work" {
		t.Fatalf("%+v", a)
	}
	if a := (Fetcher{LookPath: lookAt("")}).Fetch(context.Background(), Target{Tool: "codex", Name: "main", Source: SourceCodexAppServer, Dir: tg.Dir, Binary: "nope"}); a.State != StateError || !strings.Contains(a.Note, "not on PATH") {
		t.Fatalf("%+v", a)
	}
	// A codex that never answers is cut at the timeout.
	d := t.TempDir()
	slow := filepath.Join(d, "codex")
	write(t, slow, "#!/bin/sh\nexec sleep 30\n", 0o755)
	old := Timeouts[SourceCodexAppServer]
	Timeouts[SourceCodexAppServer] = 300 * time.Millisecond
	defer func() { Timeouts[SourceCodexAppServer] = old }()
	start := time.Now()
	if a := (Fetcher{LookPath: lookAt(slow)}).Fetch(context.Background(), tg); a.State != StateError || !strings.Contains(a.Note, "in time") || time.Since(start) > 3*time.Second {
		t.Fatalf("%+v after %v", a, time.Since(start))
	}
}

func TestAgy(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != agyPath {
			w.WriteHeader(404)
			return
		}
		_, _ = w.Write([]byte(`{"response":{"groups":[{"buckets":[{"bucketId":"claude-x","remainingFraction":0.1}]},
			{"buckets":[{"bucketId":"gemini-weekly","window":"weekly","remainingFraction":0.75},{"bucketId":"gemini-5h","window":"5h","remainingFraction":0.995,"resetTime":"2026-12-15T15:00:00Z"}]}]}}`))
	}))
	defer s.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(s.URL, "http://"))
	p, _ := strconv.Atoi(port)
	tg := Target{Tool: "agy", Name: "main", Source: SourceAgyLanguageServer, Home: "/h"}
	f := Fetcher{AgyPorts: func(home string) []int {
		if home != "/h" {
			t.Errorf("home %q", home)
		}
		return []int{1, p}
	}}
	a := f.Fetch(context.Background(), tg)
	if a.State != StateOK || len(a.Windows) != 2 || a.Windows[0].Label != "5h" || a.Windows[1].Label != "7d" || a.Windows[1].Percent != 25 {
		t.Fatalf("%+v", a)
	}
	if a := (Fetcher{AgyPorts: func(string) []int { return nil }}).Fetch(context.Background(), tg); a.State != StateNotRunning {
		t.Fatalf("%+v", a)
	}
}

func TestProcPorts(t *testing.T) {
	proc := t.TempDir()
	mk := func(pid, comm, env string, inodes ...string) {
		write(t, filepath.Join(proc, pid, "comm"), comm+"\n", 0o644)
		write(t, filepath.Join(proc, pid, "environ"), env, 0o644)
		if err := os.MkdirAll(filepath.Join(proc, pid, "fd"), 0o700); err != nil {
			t.Fatal(err)
		}
		for i, n := range inodes {
			if err := os.Symlink("socket:["+n+"]", filepath.Join(proc, pid, "fd", strconv.Itoa(i))); err != nil {
				t.Fatal(err)
			}
		}
	}
	mk("10", "agy", "A=1\x00HOME=/h\x00", "111", "222", "333")
	mk("11", "agy", "HOME=/other\x00", "444")
	mk("12", "bash", "HOME=/h\x00", "555")
	mk("self", "agy", "HOME=/h\x00", "666")
	head := "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	write(t, filepath.Join(proc, "net/tcp"), head+
		"   0: 0100007F:9C40 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 111 1\n"+
		"   1: 0100007F:9C41 00000000:0000 01 00000000:00000000 00:00000000 00000000  1000        0 222 1\n"+
		"   2: 00000000:9C42 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 333 1\n"+
		"   3: 0100007F:9C43 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 444 1\n"+
		"   4: 0100007F:9C44 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 555 1\n", 0o644)
	if got := ProcPorts(proc, "agy", "/h"); len(got) != 1 || got[0] != 0x9C40 {
		t.Fatalf("%v", got)
	}
	if got := ProcPorts(filepath.Join(proc, "none"), "agy", "/h"); got != nil {
		t.Fatalf("%v", got)
	}
}

func TestCountTokens(t *testing.T) {
	d := t.TempDir()
	local := time.Now()
	y, m, dd := local.Date()
	today := time.Date(y, m, dd, 0, 30, 0, 0, time.Local).UTC().Format(time.RFC3339)
	yesterday := time.Date(y, m, dd-1, 12, 0, 0, 0, time.Local).UTC().Format(time.RFC3339)
	old := local.Add(-9 * 24 * time.Hour).UTC().Format(time.RFC3339)
	cl := filepath.Join(d, "c.jsonl")
	write(t, cl, strings.Join([]string{
		`{"timestamp":"` + today + `","message":{"id":"m1","usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":100,"cache_creation_input_tokens":1}}}`,
		`{"timestamp":"` + today + `","message":{"id":"m1","usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":100,"cache_creation_input_tokens":1}}}`,
		`{"timestamp":"` + yesterday + `","message":{"id":"m2","usage":{"input_tokens":1000}}}`,
		`{"timestamp":"` + old + `","message":{"id":"m3","usage":{"input_tokens":99999}}}`,
		`not json "usage"`,
		`{"timestamp":"` + today + `","type":"user","message":{"content":"x"}}`,
	}, "\n")+"\n", 0o600)
	cx := filepath.Join(d, "x.jsonl")
	tc := func(ts string, total int) string {
		return `{"timestamp":"` + ts + `","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":` + strconv.Itoa(total) + `}}}}`
	}
	write(t, cx, strings.Join([]string{
		`{"timestamp":"` + yesterday + `","type":"event_msg","payload":{"type":"token_count","info":null}}`,
		tc(yesterday, 300), tc(yesterday, 300), tc(today, 1000), `{"type":"other","payload":{"type":"token_count"}}`,
	}, "\n"), 0o600)
	stale := filepath.Join(d, "old.jsonl")
	write(t, stale, `{"timestamp":"`+today+`","message":{"usage":{"input_tokens":7}}}`, 0o600)
	_ = os.Chtimes(stale, local.Add(-10*24*time.Hour), local.Add(-10*24*time.Hour))
	got := CountTokens([]Transcript{
		{Key: "claude/main", Path: cl, Parser: "claude-jsonl@1"},
		{Key: "claude/main", Path: cl, Parser: "claude-jsonl@1"}, // once
		{Key: "claude/work", Path: stale, Parser: "claude-jsonl@1"},
		{Key: "codex/main", Path: cx, Parser: "codex-jsonl@1"},
		{Key: "agy/main", Path: cx, Parser: "agy-history@1"},
		{Key: "x/y", Path: filepath.Join(d, "missing"), Parser: "claude-jsonl@1"},
	}, local)
	if got["claude/main"] != (Tokens{Today: 116, Week: 1116}) || got["codex/main"] != (Tokens{Today: 700, Week: 1000}) || len(got) != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestRefreshCachesWithoutSecretsAndKeepsStaleFigures(t *testing.T) {
	dirs := xdg.Dirs{State: filepath.Join(t.TempDir(), "state")}
	s, _, _ := claudeServer(t, 200, `{"five_hour":{"utilization":95}}`)
	tg := claudeTarget(t, "main")
	creds(t, tg, 0, 0o600)
	f := Fetcher{Client: s.Client(), ClaudeURL: s.URL, Now: func() time.Time { return now }, AgyPorts: func(string) []int { return nil }}
	agy := Target{Tool: "agy", Name: "main", Source: SourceAgyLanguageServer}
	r, err := Refresh(context.Background(), dirs, f, []Target{tg, agy}, func() map[string]Local {
		return map[string]Local{"claude/main": {Running: 2, Waiting: 1, Tokens: Tokens{Today: 5, Week: 9}}}
	}, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if a := r.Accounts[0]; a.Running != 2 || a.Waiting != 1 || a.TokensToday != 5 || a.Tokens7d != 9 || !a.FetchedAt.Equal(now) {
		t.Fatalf("%+v", a)
	}
	if w, at := r.Worst(); w != 95 || at.Name != "main" || Tone(w) != "crit" || Tone(70) != "warn" || Tone(69.9) != "ok" {
		t.Fatalf("%v %+v", w, at)
	}
	fi, err := os.Stat(Path(dirs))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", fi, err)
	}
	b, _ := os.ReadFile(Path(dirs))
	if strings.Contains(string(b), "SECRET") {
		t.Fatalf("cache holds the token: %s", b)
	}
	// The endpoint fails: the last figures stay, marked stale.
	s.Close()
	r2, err := Refresh(context.Background(), dirs, Fetcher{Client: s.Client(), ClaudeURL: s.URL, Now: func() time.Time { return now.Add(time.Hour) }}, []Target{tg}, nil, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if a := r2.Accounts[0]; a.State != StateError || !a.Stale || len(a.Windows) != 1 || !a.FetchedAt.Equal(now) || a.Plan != "max" {
		t.Fatalf("%+v", a)
	}
	if got, ok := Load(dirs); !ok || !got.UpdatedAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("%+v %v", got, ok)
	}
	// One refresh at a time.
	unlock, err := Lock(dirs, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Refresh(context.Background(), dirs, f, nil, nil, 0, true); !errors.Is(err, ErrBusy) {
		t.Fatalf("%v", err)
	}
	unlock()
	if f := (Fetcher{}).Fetch(context.Background(), Target{Source: "nope@1"}); f.State != StateError {
		t.Fatalf("%+v", f)
	}
}

// TestClaudeNeverFollowsARedirect: a 302 (here to plain HTTP on the same
// host) is an answer; the token never reaches the target.
func TestClaudeNeverFollowsARedirect(t *testing.T) {
	var plainHits atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plainHits.Add(1)
		if strings.Contains(r.Header.Get("Authorization"), "SECRET") {
			t.Error("the token reached the redirect target")
		}
		_, _ = w.Write([]byte(`{"five_hour":{"utilization":1}}`))
	}))
	defer plain.Close()
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/x", http.StatusFound)
	}))
	defer s.Close()
	tg := claudeTarget(t, "main")
	creds(t, tg, 0, 0o600)
	a := Fetcher{Client: s.Client(), ClaudeURL: s.URL}.Fetch(context.Background(), tg)
	if a.State != StateError || !strings.Contains(a.Note, "302") || plainHits.Load() != 0 {
		t.Fatalf("%+v plain hits %d", a, plainHits.Load())
	}
	if a := (Fetcher{ClaudeURL: plain.URL}).Fetch(context.Background(), tg); a.State != StateError || !strings.Contains(a.Note, "https") || plainHits.Load() != 0 {
		t.Fatalf("http endpoint: %+v", a)
	}
}

// TestScrubsTokenShapedStrings: an answer echoing the token, or anything
// token-shaped, never reaches the account.
func TestScrubsTokenShapedStrings(t *testing.T) {
	s, _, _ := claudeServer(t, 200, `{"limits":[{"kind":"`+secret+`","percent":5},{"kind":"x","percent":6,"scope":{"model":{"display_name":"abcdefghijklmnopqrstuvwxyz0123456789"}}},{"kind":"session","percent":7}]}`)
	tg := claudeTarget(t, "main")
	creds(t, tg, 0, 0o600)
	a := Fetcher{Client: s.Client(), ClaudeURL: s.URL}.Fetch(context.Background(), tg)
	noSecret(t, a)
	if a.State != StateOK || a.Windows[0].Label != "5h" || a.Windows[1].Label != "?" || a.Windows[2].Label != "?" {
		t.Fatalf("%+v", a)
	}
}

// TestIdleKeepsTheLastFiguresAndUnforcedRefreshIsSingleFlight.
func TestIdleKeepsTheLastFiguresAndUnforcedRefreshIsSingleFlight(t *testing.T) {
	dirs := xdg.Dirs{State: filepath.Join(t.TempDir(), "state")}
	s, _, hits := claudeServer(t, 200, `{"five_hour":{"utilization":20}}`)
	tg := claudeTarget(t, "work")
	creds(t, tg, now.Add(time.Hour).UnixMilli(), 0o600)
	at := now
	f := Fetcher{Client: s.Client(), ClaudeURL: s.URL, Now: func() time.Time { return at }}
	if _, err := Refresh(context.Background(), dirs, f, []Target{tg}, nil, 0, false); err != nil || hits.Load() != 1 {
		t.Fatal(err, hits.Load())
	}
	// A second unforced refresh right after returns the cache as it is.
	at = now.Add(5 * time.Second)
	if _, err := Refresh(context.Background(), dirs, f, []Target{tg}, nil, 0, false); err != nil || hits.Load() != 1 {
		t.Fatal(err, hits.Load())
	}
	if _, err := Refresh(context.Background(), dirs, f, []Target{tg}, nil, 0, true); err != nil || hits.Load() != 2 {
		t.Fatal(err, hits.Load())
	}
	// Hours later the token is past its expiry: idle, last figures stale.
	at = now.Add(3 * time.Hour)
	r, err := Refresh(context.Background(), dirs, f, []Target{tg}, nil, 0, false)
	if a := r.Accounts[0]; err != nil || a.State != StateIdle || !a.Stale || len(a.Windows) != 1 || !a.FetchedAt.Equal(now.Add(5*time.Second)) || hits.Load() != 2 {
		t.Fatalf("%v %+v", err, a)
	}
}

// TestTokenCounterReadsOnlyWhatWasAppended.
func TestTokenCounterReadsOnlyWhatWasAppended(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.jsonl")
	ts := time.Now().UTC().Format(time.RFC3339)
	line := func(id string, n int) string {
		return `{"timestamp":"` + ts + `","message":{"id":"` + id + `","usage":{"input_tokens":` + strconv.Itoa(n) + `}}}` + "\n"
	}
	write(t, p, line("a", 10)+line("a", 10)+`{"timestamp":"`+ts+`","message":{"id":"b","usa`, 0o600)
	c := NewTokenCounter()
	tr := []Transcript{{Key: "claude/main", Path: p, Parser: "claude-jsonl@1"}}
	if got := c.Count(tr, time.Now()); got["claude/main"] != (Tokens{Today: 10, Week: 10}) {
		t.Fatalf("%+v", got)
	}
	// The incomplete line is finished and one more appended: only those
	// are read (the first lines are not counted again).
	f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(`ge":{"input_tokens":5}}}` + "\n" + line("c", 1))
	_ = f.Close()
	if got := c.Count(tr, time.Now()); got["claude/main"] != (Tokens{Today: 16, Week: 16}) {
		t.Fatalf("%+v", got)
	}
	// Rewritten shorter: read again from the start.
	write(t, p, line("z", 3), 0o600)
	if got := c.Count(tr, time.Now()); got["claude/main"] != (Tokens{Today: 3, Week: 3}) {
		t.Fatalf("%+v", got)
	}
	if c.Count(nil, time.Now()); len(c.files) != 0 {
		t.Fatal("a transcript no longer listed is remembered")
	}
}

func TestSaveBumpsBus(t *testing.T) {
	d := t.TempDir()
	dirs := xdg.Dirs{State: filepath.Join(d, "state"), Runtime: filepath.Join(d, "run")}
	if err := Save(dirs, Report{}); err != nil {
		t.Fatal(err)
	}
	cs, _, err := events.Since(dirs.Runtime, 0)
	if err != nil || len(cs) != 1 || cs[0].Kind != events.ChangeUsage {
		t.Fatalf("bus %+v %v", cs, err)
	}
}

// TestClaudeNoNetwork: no network is a one-line note on the account (the
// cached figures stay, marked stale), never an error of the command.
func TestClaudeNoNetwork(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := l.Addr().String()
	_ = l.Close()
	f := Fetcher{ClaudeURL: "https://" + closed + "/usage", Now: func() time.Time { return now }}
	tg := claudeTarget(t, "work")
	creds(t, tg, now.Add(time.Hour).UnixMilli(), 0o600)
	a := f.Fetch(context.Background(), tg)
	if a.State != StateError || !strings.HasPrefix(a.Note, "cannot reach the usage endpoint: ") || strings.Contains(a.Note, "\n") {
		t.Fatalf("%+v", a)
	}
	noSecret(t, a)
}
