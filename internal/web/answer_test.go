package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/view"
	"github.com/mrqwer/cairn/v4/internal/view/viewtest"
	"github.com/mrqwer/cairn/v4/internal/workspace"
)

// needsFake is dataFake with a permission prompt (01C4, on another
// account) besides the waiting login (input) and the working cache; both
// waiting ones run in panes, so they can be answered (the terminal UI's
// sectionsModel).
func needsFake() *viewtest.Fake {
	f := dataFake()
	f.TasksData.Convs = append(f.TasksData.Convs, conv.Conversation{ID: "01C4", Name: "deploy", Tool: "claude", Account: "work", Project: "web",
		WaitingReason: "Claude needs your permission to use Bash", LastActivityAt: time.Date(2026, 12, 9, 11, 0, 0, 0, time.UTC)})
	f.TasksData.States["01C4"] = conv.StateWaiting
	f.WS.WS.Projects[1].Windows = append(f.WS.WS.Projects[1].Windows, workspace.Window{Key: workspace.ConvWindowPrefix + "01C4",
		Panes: []workspace.Pane{{Role: workspace.RoleAgent, Agent: "01C4"}}})
	f.WS.WS.Projects[0].Windows = append(f.WS.WS.Projects[0].Windows, workspace.Window{Key: workspace.ConvWindowPrefix + "01C1",
		Panes: []workspace.Pane{{Role: workspace.RoleAgent, Agent: "01C1"}}})
	return f
}

const testToken = "3f9c2a1b7d4e5f60"

// pendingOut is what cairn agent approve|deny <id> --json prints for a
// prompt (cli pendingJSON); no approve when approve is false.
func pendingOut(id string, approve bool) string {
	j := map[string]any{"id": id, "tool": "claude", "command": "go test ./...", "option": "Yes", "fp": testToken,
		"deny": []string{"cairn", "agent", "deny", id, "--prompt", testToken}}
	if approve {
		j["approve"] = []string{"cairn", "agent", "approve", id, "--prompt", testToken}
	}
	b, _ := json.Marshal(j)
	return string(b) + "\n"
}

// TestAppStateNeedsYou: /ui/state carries home's two sections in the view
// model's order (permission, then input; working) and, per Needs you row,
// what it waits on and the answers it takes.
func TestAppStateNeedsYou(t *testing.T) {
	l := start(t, Options{}, needsFake())
	_, body := l.get(t, "/ui/state")
	var st uiState
	if err := json.Unmarshal([]byte(body), &st); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.Needs, []string{"01C4", "01C1"}) || !slices.Equal(st.Working, []string{"01C3"}) {
		t.Fatalf("needs %v working %v", st.Needs, st.Working)
	}
	by := map[string]uiConv{}
	for _, c := range st.Convs {
		by[c.ID] = c
	}
	if c := by["01C4"]; c.ToolAt != "claude@work" || c.Waiting != view.WaitingPermission || c.Need != "permission: Bash" ||
		!slices.Equal(c.Answers, []string{view.ActionApprove, view.ActionDeny}) {
		t.Errorf("01C4: %+v", c)
	}
	if c := by["01C1"]; c.Need != "waiting for input" || !slices.Equal(c.Answers, []string{view.ActionReply}) {
		t.Errorf("01C1: %+v", c)
	}
	if c := by["01C3"]; c.ToolAt != "claude" || c.Need != "" || c.Answers != nil {
		t.Errorf("01C3: %+v", c)
	}
}

// postPrompt is POST /ui/prompt for conv and verb.
func postPrompt(t *testing.T, l *live, id, verb string) (int, uiPromptDoc, string) {
	t.Helper()
	resp, body := l.post(t, "/ui/prompt", url.Values{"conv": {id}, "verb": {verb}})
	var doc uiPromptDoc
	_ = json.Unmarshal([]byte(body), &doc)
	return resp.StatusCode, doc, body
}

// TestAppAnswerRunsTheArgvTheCLIPrinted: the prompt read runs the CLI's
// read (agent approve <id> --json) and names the conversation, the command
// on screen and the exact command the answer runs; the answer runs that
// argv once. A token or verb that was not read, and a replay, run nothing.
func TestAppAnswerRunsTheArgvTheCLIPrinted(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "run", "ok")
	f.write(t, "preview", pendingOut("01C4", true))
	l := startActions(t, Options{}, needsFake(), f)
	code, doc, body := postPrompt(t, l, "01C4", "approve")
	if code != http.StatusOK || doc.Runs != "cairn agent approve 01C4 --prompt "+testToken || doc.Command != "go test ./..." ||
		doc.Label != "deploy" || doc.Tool != "claude@work" || doc.Project != "web" || doc.Prompt != testToken {
		t.Fatalf("read: %d %s", code, body)
	}
	if ran := f.ran(); !slices.Equal(ran, []string{"agent approve 01C4 --json"}) {
		t.Fatalf("the read ran %q", ran)
	}
	for _, bad := range []url.Values{
		{"conv": {"01C4"}, "verb": {"approve"}, "prompt": {strings.Repeat("a", 16)}}, // not read
		{"conv": {"01C4"}, "verb": {"deny"}, "prompt": {testToken}},                  // read for approve
		{"conv": {"01C1"}, "verb": {"approve"}, "prompt": {testToken}},               // another conversation
		{"conv": {"01C4"}, "verb": {"approve"}, "prompt": {"--yes"}},
		{"conv": {"01C4"}, "verb": {"approve"}},
		{"conv": {"01C4"}, "verb": {"always"}, "prompt": {testToken}},
	} {
		if resp, body := l.post(t, "/ui/answer", bad); resp.StatusCode != http.StatusConflict && resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%v: %d %s", bad, resp.StatusCode, body)
		}
	}
	answer := url.Values{"conv": {"01C4"}, "verb": {"approve"}, "prompt": {testToken}}
	resp, body := l.post(t, "/ui/answer", answer)
	var job uiJob
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &job) != nil || job.Command != "cairn agent approve 01C4 --prompt "+testToken {
		t.Fatalf("answer: %d %s", resp.StatusCode, body)
	}
	waitAppJob(t, l, job.ID)
	if resp, body := l.post(t, "/ui/answer", answer); resp.StatusCode != http.StatusConflict || !strings.Contains(body, view.WebPromptUnread) {
		t.Errorf("replay: %d %s", resp.StatusCode, body)
	}
	if runs := f.runs(); !slices.Equal(runs, []string{"agent approve 01C4 --prompt " + testToken}) {
		t.Fatalf("ran %q", runs)
	}
}

// TestAppPromptRefusals: an approve the CLI does not print (deny only),
// a read the CLI refuses (its reason), an answer for another
// conversation, and a conversation not waiting for permission: 409, no
// answer can follow.
func TestAppPromptRefusals(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "run", "ok")
	l := startActions(t, Options{}, needsFake(), f)
	f.write(t, "preview", pendingOut("01C4", false))
	if code, _, body := postPrompt(t, l, "01C4", "approve"); code != http.StatusConflict || !strings.Contains(body, view.ApproveOff) {
		t.Errorf("approve off: %d %s", code, body)
	}
	if resp, body := l.post(t, "/ui/answer", url.Values{"conv": {"01C4"}, "verb": {"approve"}, "prompt": {testToken}}); resp.StatusCode != http.StatusConflict {
		t.Errorf("approve after a refused read: %d %s", resp.StatusCode, body)
	}
	if code, doc, body := postPrompt(t, l, "01C4", "deny"); code != http.StatusOK || doc.Runs != "cairn agent deny 01C4 --prompt "+testToken {
		t.Errorf("deny: %d %s", code, body)
	}
	f.write(t, "preview", pendingOut("01C9", true))
	if code, _, body := postPrompt(t, l, "01C4", "approve"); code != http.StatusConflict || !strings.Contains(body, view.PromptGone) {
		t.Errorf("another conversation's answer: %d %s", code, body)
	}
	f.write(t, "preview", "cairn: prompt changed — open it\n")
	f.write(t, "preview.exit", "3")
	if code, _, body := postPrompt(t, l, "01C4", "approve"); code != http.StatusConflict || !strings.Contains(body, "prompt changed") {
		t.Errorf("CLI refusal: %d %s", code, body)
	}
	n := len(f.ran())
	if code, _, body := postPrompt(t, l, "01C1", "approve"); code != http.StatusConflict || !strings.Contains(body, view.PromptGone) {
		t.Errorf("input wait: %d %s", code, body)
	}
	if len(f.ran()) != n {
		t.Errorf("a conversation not waiting for permission was read: %q", f.ran())
	}
	if runs := f.runs(); len(runs) != 0 {
		t.Fatalf("ran %q", runs)
	}
}

// TestAppAnswerWritesRefused: the prompt read, the answer, the reply and
// the read mark are writes: another origin, a cross-site fetch or no CSRF
// field is 403, and a read-only server refuses them all; nothing runs.
func TestAppAnswerWritesRefused(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "run", "ok")
	f.write(t, "preview", pendingOut("01C4", true))
	src := needsFake()
	l := startActions(t, Options{}, src, f)
	own := "http://" + l.addr
	forms := map[string]url.Values{
		"/ui/prompt":                     {"conv": {"01C4"}, "verb": {"approve"}},
		"/ui/answer":                     {"conv": {"01C4"}, "verb": {"approve"}, "prompt": {testToken}},
		"/ui/seen":                       {"conv": {"01C1"}},
		"/ui/action/" + view.ActionReply: {"conv": {"01C1"}, "text": {"yes"}, "digest": {strings.Repeat("0", 64)}},
	}
	for path, form := range forms {
		for _, hdr := range []map[string]string{
			{"Origin": "https://evil.example", "Content-Type": formType},
			{"Origin": "http://127.0.0.1:" + strconv.Itoa(l.port%60000+1), "Content-Type": formType},
			{"Origin": own, "Sec-Fetch-Site": "cross-site", "Content-Type": formType},
			{"Content-Type": formType},
		} {
			v := url.Values{}
			for k, vs := range form {
				v[k] = vs
			}
			v.Set("csrf", CSRF(l.s.token))
			if resp, body := l.do(t, http.MethodPost, path, "", merge(l.cookie(), hdr), strings.NewReader(v.Encode())); resp.StatusCode != http.StatusForbidden {
				t.Errorf("%s %v: %d %s", path, hdr, resp.StatusCode, body)
			}
		}
		resp, _ := l.do(t, http.MethodPost, path, "", merge(l.cookie(), map[string]string{"Origin": own, "Content-Type": formType}),
			strings.NewReader(form.Encode()))
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s without csrf: %d", path, resp.StatusCode)
		}
	}
	if ran := f.ran(); len(ran) != 1 || ran[0] != "" || len(src.Marked) != 0 {
		t.Fatalf("a refused POST ran %q, marked %v", ran, src.Marked)
	}
	ro := start(t, Options{ReadOnly: true}, needsFake())
	for path, form := range forms {
		if resp, _ := ro.post(t, path, form); resp.StatusCode != http.StatusForbidden {
			t.Errorf("read-only %s: %d", path, resp.StatusCode)
		}
	}
}

// TestAppReply: a reply to a conversation waiting for input in its pane
// previews and runs cairn agent send <id> -- <text>, the text never read
// as a flag; one waiting for permission is refused.
func TestAppReply(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "run", "ok")
	l := startActions(t, Options{}, needsFake(), f)
	doc := appPreview(t, l, view.ActionReply, "conv=01C1&text=-rf+yes")
	if doc.Command != `cairn agent send 01C1 -- "-rf yes"` || doc.Digest == "" || doc.Refuse != "" {
		t.Fatalf("preview: %+v", doc)
	}
	resp, body := l.post(t, "/ui/action/"+view.ActionReply, url.Values{"conv": {"01C1"}, "text": {"-rf yes"}, "digest": {doc.Digest}})
	var job uiJob
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &job) != nil {
		t.Fatalf("run: %d %s", resp.StatusCode, body)
	}
	waitAppJob(t, l, job.ID)
	if runs := f.runs(); !slices.Equal(runs, []string{"agent send 01C1 -- -rf yes"}) {
		t.Fatalf("ran %q", runs)
	}
	if doc := appPreview(t, l, view.ActionReply, "conv=01C4&text=yes"); doc.Refuse != view.ReplyOff || doc.Digest != "" {
		t.Errorf("reply to a permission prompt: %+v", doc)
	}
	if doc := appPreview(t, l, view.ActionReply, "conv=01C1"); !slices.Equal(doc.Missing, []string{"text"}) {
		t.Errorf("no text: %+v", doc)
	}
}

// TestAppSeen: POST /ui/seen marks the conversation read; an id that is
// not exact is 400.
func TestAppSeen(t *testing.T) {
	src := needsFake()
	l := start(t, Options{}, src)
	if resp, body := l.post(t, "/ui/seen", url.Values{"conv": {"01C1"}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("seen: %d %s", resp.StatusCode, body)
	}
	if resp, _ := l.post(t, "/ui/seen", url.Values{"conv": {"01C"}}); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("prefix: %d", resp.StatusCode)
	}
	if !slices.Equal(src.Marked, []string{"01C1"}) {
		t.Fatalf("marked %v", src.Marked)
	}
}

// TestAppAnswerRefusalSaysWhy: an answer the CLI refuses (exit 3, the
// prompt changed) shows the CLI's reason, never "differences found".
func TestAppAnswerRefusalSaysWhy(t *testing.T) {
	f := newFakeCLI(t)
	f.write(t, "run", "changed")
	f.write(t, "preview", pendingOut("01C4", true))
	l := startActions(t, Options{}, needsFake(), f)
	if code, _, body := postPrompt(t, l, "01C4", "approve"); code != http.StatusOK {
		t.Fatalf("read: %d %s", code, body)
	}
	resp, body := l.post(t, "/ui/answer", url.Values{"conv": {"01C4"}, "verb": {"approve"}, "prompt": {testToken}})
	var job uiJob
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &job) != nil {
		t.Fatalf("answer: %d %s", resp.StatusCode, body)
	}
	if j := waitAppJob(t, l, job.ID); j.Word != "prompt changed — open it" || j.Tone != string(view.ToneWarn) {
		t.Fatalf("job word %q tone %q", j.Word, j.Tone)
	}
}
