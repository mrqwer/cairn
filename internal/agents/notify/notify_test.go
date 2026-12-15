package notify

import (
	"context"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/execx"
	"github.com/mrqwer/cairn/internal/fsx"
)

var t0 = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

func rec(id, state string) conv.Conversation {
	return conv.Conversation{ID: id, Name: "n-" + id, Project: "demo", State: state}
}

func recorded(c conv.Conversation) string { return c.State }

var on = Config{Enabled: true, MinInterval: 30 * time.Second, MaxPerMinute: 6}

func seeded(cs ...conv.Conversation) *Ledger {
	l := &Ledger{}
	Decide(l, cs, recorded, on, t0)
	return l
}

func TestDecideFirstRunSeeds(t *testing.T) {
	l := &Ledger{}
	out, sup := Decide(l, []conv.Conversation{rec("a", conv.StateWaiting), rec("b", conv.StateDone)}, recorded, on, t0)
	if len(out) != 0 || sup != 0 {
		t.Fatalf("first run notified %v (suppressed %d)", out, sup)
	}
	if !l.Seeded || l.Seen["a"].State != conv.StateWaiting || l.Seen["b"].State != conv.StateDone {
		t.Fatalf("ledger %+v", l)
	}
}

func TestDecideTransitionOnly(t *testing.T) {
	l := seeded(rec("a", conv.StateIdle), rec("b", conv.StateWorking))
	out, _ := Decide(l, []conv.Conversation{rec("a", conv.StateWaiting), rec("b", conv.StateWorking)}, recorded, on, t0.Add(time.Minute))
	if len(out) != 1 || out[0].ID != "a" || out[0].State != conv.StateWaiting || out[0].Name != "n-a" {
		t.Fatalf("notices %+v", out)
	}
	out, _ = Decide(l, []conv.Conversation{rec("a", conv.StateWaiting), rec("b", conv.StateWorking)}, recorded, on, t0.Add(2*time.Minute))
	if len(out) != 0 {
		t.Fatalf("repeat notified %+v", out)
	}
	// working is not a notify state.
	out, _ = Decide(l, []conv.Conversation{rec("a", conv.StateWorking), rec("b", conv.StateIdle)}, recorded, on, t0.Add(3*time.Minute))
	if len(out) != 0 {
		t.Fatalf("non-notify states notified %+v", out)
	}
	// A conversation new since the seed that is already done notifies.
	out, _ = Decide(l, []conv.Conversation{rec("c", conv.StateDone)}, recorded, on, t0.Add(4*time.Minute))
	if len(out) != 1 || out[0].ID != "c" {
		t.Fatalf("new record %+v", out)
	}
}

func TestDecideMinInterval(t *testing.T) {
	l := seeded(rec("a", conv.StateWorking))
	step := func(state string, at time.Duration) int {
		out, _ := Decide(l, []conv.Conversation{rec("a", state)}, recorded, on, t0.Add(at))
		return len(out)
	}
	n := step(conv.StateWaiting, time.Second) + step(conv.StateWorking, 2*time.Second) + step(conv.StateWaiting, 3*time.Second)
	if n != 1 {
		t.Fatalf("flapping within min_interval notified %d times", n)
	}
	step(conv.StateWorking, 40*time.Second)
	if step(conv.StateWaiting, 41*time.Second) != 1 {
		t.Fatal("after min_interval a new transition must notify")
	}
}

func TestDecideGlobalCap(t *testing.T) {
	var before, after []conv.Conversation
	for i := range 10 {
		id := string(rune('a' + i))
		before = append(before, rec(id, conv.StateWorking))
		after = append(after, rec(id, conv.StateDone))
	}
	l := seeded(before...)
	out, sup := Decide(l, after, recorded, on, t0.Add(time.Second))
	if len(out) != 6 || sup != 4 {
		t.Fatalf("got %d notices, %d suppressed; want 6, 4", len(out), sup)
	}
	// The suppressed ones are not sent later: the transition is past.
	out, sup = Decide(l, after, recorded, on, t0.Add(2*time.Minute))
	if len(out) != 0 || sup != 0 {
		t.Fatalf("later: %d notices, %d suppressed", len(out), sup)
	}
	// The cap is per minute: a minute later there is room again.
	l.Seen["a"] = Entry{State: conv.StateWorking}
	out, _ = Decide(l, after, recorded, on, t0.Add(3*time.Minute))
	if len(out) != 1 {
		t.Fatalf("after a minute: %d notices", len(out))
	}
}

func TestDecideDisabled(t *testing.T) {
	l := seeded(rec("a", conv.StateWorking))
	off := on
	off.Enabled = false
	out, sup := Decide(l, []conv.Conversation{rec("a", conv.StateWaiting)}, recorded, off, t0.Add(time.Second))
	if len(out) != 0 || sup != 0 || l.Seen["a"].State != conv.StateWaiting {
		t.Fatalf("disabled: %v %d %+v", out, sup, l.Seen)
	}
}

func TestDecideForgetsGone(t *testing.T) {
	l := seeded(rec("a", conv.StateWorking), rec("b", conv.StateIdle))
	Decide(l, []conv.Conversation{rec("a", conv.StateWorking)}, recorded, on, t0.Add(time.Second))
	if _, ok := l.Seen["b"]; ok {
		t.Fatalf("removed record kept: %+v", l.Seen)
	}
}

func TestDecideEffectiveState(t *testing.T) {
	l := seeded(rec("a", conv.StateWorking))
	stopped := func(conv.Conversation) string { return conv.StateStopped }
	out, _ := Decide(l, []conv.Conversation{rec("a", conv.StateWaiting)}, stopped, on, t0.Add(time.Second))
	if len(out) != 0 || l.Seen["a"].State != conv.StateStopped {
		t.Fatalf("a dead record notified: %v %+v", out, l.Seen)
	}
}

func TestSendArgvSafe(t *testing.T) {
	n := Notice{ID: "01ABC", Name: "-x <b>&\x1b[31mred", Project: "<i>demo", State: conv.StateFailed, Reason: "line1\nline2"}
	args := Args(n)
	i := slices.Index(args, "--")
	if i < 0 || i != len(args)-3 {
		t.Fatalf("argv %q: summary and body must follow --", args)
	}
	if !slices.Contains(args, "--app-name=cairn") || !slices.Contains(args, "--urgency=critical") {
		t.Fatalf("argv %q", args)
	}
	if strings.ContainsAny(args[i+1], "\x1b") || !strings.Contains(args[i+1], "-x <b>&red") {
		t.Fatalf("summary %q", args[i+1])
	}
	if strings.ContainsAny(args[i+2], "\x1b<>") || !strings.Contains(args[i+2], "&lt;i&gt;demo") ||
		!strings.Contains(args[i+2], "cairn agent open 01ABC") {
		t.Fatalf("body %q", args[i+2])
	}
	if strings.Contains(args[i+2], "line1\nline2") {
		t.Fatalf("reason kept its newline: %q", args[i+2])
	}
	w := Args(Notice{ID: "x", State: conv.StateWaiting})
	if !slices.Contains(w, "--urgency=normal") {
		t.Fatalf("waiting urgency %q", w)
	}
	r := &execx.FakeRunner{Responses: map[string]execx.Response{
		strings.Join(append([]string{"/fake/notify-send"}, args...), " "): {},
	}}
	if err := Send(context.Background(), r, "/fake/notify-send", n); err != nil {
		t.Fatal(err)
	}
	if len(r.Calls) != 1 || r.Calls[0][0] != "/fake/notify-send" {
		t.Fatalf("calls %q", r.Calls)
	}
}

func TestLedgerRoundTrip(t *testing.T) {
	dir := t.TempDir()
	root := fsx.Root{Dir: "/"}
	p := filepath.Join(dir, "agents", "notify.json")
	l, err := LoadLedger(root, p)
	if err != nil || l.Seeded {
		t.Fatalf("missing ledger: %+v %v", l, err)
	}
	l = *seeded(rec("a", conv.StateWaiting))
	l.Sent = []time.Time{t0}
	if err := SaveLedger(root, p, l); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v %v", fi, err)
	}
	got, err := LoadLedger(root, p)
	if err != nil || !got.Seeded || got.Seen["a"].State != conv.StateWaiting || len(got.Sent) != 1 {
		t.Fatalf("round trip %+v %v", got, err)
	}
	// A corrupt ledger starts over (seeded again), it is not an error.
	if err := os.WriteFile(p, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err = LoadLedger(root, p); err != nil || got.Seeded {
		t.Fatalf("corrupt: %+v %v", got, err)
	}
}

// Review 1: free text is redacted before it reaches the notification server.
func TestMessageRedactsSecrets(t *testing.T) {
	tok := "ghp_0123456789abcdefABCDEF0123456789abcd"
	n := Notice{ID: "01ABC", Name: "deploy " + tok, Project: "demo", State: conv.StateWaiting,
		Reason: "Allow curl -H 'Authorization: Bearer " + tok + "'?"}
	summary, body := Message(n)
	if strings.Contains(summary, tok) || strings.Contains(body, tok) {
		t.Fatalf("token leaked:\n%s\n%s", summary, body)
	}
}

// Review 6: the summary is plain text (servers show it as is); only the
// body, which servers read as markup, is escaped.
func TestSummaryNotEscaped(t *testing.T) {
	summary, body := Message(Notice{ID: "01ABC", Name: "a & b <x>", Project: "r&d", State: conv.StateDone})
	if !strings.Contains(summary, "a & b <x>") {
		t.Fatalf("summary escaped: %q", summary)
	}
	if !strings.Contains(body, "r&amp;d") {
		t.Fatalf("body not escaped: %q", body)
	}
}

// TestPushLabelsOnly: the push to notify.url is a POST of labels (name,
// state, project, the open command) with the title in its header; the
// tool's reason (which may name a command) is never in it, and an error
// never shows the URL, which may hold a token.
func TestPushLabelsOnly(t *testing.T) {
	var got struct{ method, title, body, ctype string }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.method, got.title, got.body, got.ctype = r.Method, r.Header.Get("Title"), string(b), r.Header.Get("Content-Type")
		if strings.Contains(r.URL.Path, "fail") {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	n := Notice{ID: "01J9", Name: "fix <login>", Project: "api", State: conv.StateWaiting, Reason: "Bash: rm -rf /tmp/x"}
	if err := Push(t.Context(), srv.Client(), srv.URL+"/topicSECRET", n); err != nil {
		t.Fatal(err)
	}
	if got.method != http.MethodPost || got.title != "cairn: fix <login> is waiting for you" || got.body != "api\ncairn agent open 01J9" ||
		!strings.HasPrefix(got.ctype, "text/plain") {
		t.Fatalf("push %+v", got)
	}
	if strings.Contains(got.title+got.body, "rm -rf") {
		t.Fatalf("the reason leaked: %+v", got)
	}
	err := Push(t.Context(), srv.Client(), srv.URL+"/failSECRET", n)
	if err == nil || strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), "500") {
		t.Fatalf("error %v", err)
	}
	// A Russian label goes as RFC 2047 (a header is not UTF-8).
	if err := Push(t.Context(), srv.Client(), srv.URL+"/topicSECRET", Notice{ID: "01J9", Name: "пул", State: conv.StateWaiting}); err != nil {
		t.Fatal(err)
	}
	if dec, err := new(mime.WordDecoder).DecodeHeader(got.title); !strings.HasPrefix(got.title, "=?utf-8?q?") || err != nil || dec != "cairn: пул is waiting for you" {
		t.Fatalf("title %q (%q, %v)", got.title, dec, err)
	}
	srv.Close()
	err = Push(context.Background(), http.DefaultClient, srv.URL+"/goneSECRET", n)
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("error %v", err)
	}
}

// TestPushAllCapsTheWait: pushes to a host that never answers end
// together within the cap, so a watch tick never stalls on them.
func TestPushAllCapsTheWait(t *testing.T) {
	hang := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-hang }))
	defer srv.Close()
	defer close(hang)
	ns := make([]Notice, 6)
	for i := range ns {
		ns[i] = Notice{ID: "01J" + strconv.Itoa(i), Name: "n", State: conv.StateWaiting}
	}
	start := time.Now()
	errs := pushAll(t.Context(), srv.Client(), srv.URL+"/topicSECRET", ns, 200*time.Millisecond)
	if d := time.Since(start); d > time.Second || len(errs) != 6 {
		t.Fatalf("%d errors after %v", len(errs), d)
	}
}
