package hubmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
	"github.com/mrqwer/cairn/v4/internal/hub/drafts"
	"github.com/mrqwer/cairn/v4/internal/hub/hubcli"
	"github.com/mrqwer/cairn/v4/internal/hub/hubtest"
	"github.com/mrqwer/cairn/v4/internal/mcp"
)

var ctx = context.Background()

func call(t *testing.T, env hubcli.Env, name string, args any) (string, error) {
	t.Helper()
	b, _ := json.Marshal(args)
	for _, tl := range Tools(env) {
		if tl.Name == name {
			return tl.Call(ctx, b)
		}
	}
	t.Fatalf("no tool %s", name)
	return "", nil
}

func must(t *testing.T, env hubcli.Env, name string, args any) string {
	t.Helper()
	out, err := call(t, env, name, args)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return out
}

func wantErr(t *testing.T, err error, sub string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), sub) {
		t.Fatalf("want error with %q, got %v", sub, err)
	}
}

func TestToolsListOverStdio(t *testing.T) {
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
`)
	var out bytes.Buffer
	if err := mcp.Serve(ctx, in, &out, Tools(hubcli.Env{})); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"handoff_draft", "handoff_inbox", "handoff_show", "handoff_reply", "Evidence = references only", "2-3 options"} {
		if !strings.Contains(out.String(), n) {
			t.Errorf("tools/list lacks %q", n)
		}
	}
}

func TestDraftNeverSends(t *testing.T) {
	h := hubtest.New(t)
	be := h.Join("be1", "backend")
	fe := h.Join("fe1", "frontend")

	out := must(t, be.Env, "handoff_draft", map[string]any{"to": "frontend", "title": "Cart badge", "kind": "spec",
		"spec": "# Context\nonly context", "ref": "SHOP-42", "verify_by": "qa", "due": "2026-12-30", "note": "check the field name"})
	if !strings.Contains(out, "Draft d-") || !strings.Contains(out, `missing section \"Acceptance criteria\"`) && !strings.Contains(out, `missing section "Acceptance criteria"`) {
		t.Fatalf("draft output: %s", out)
	}
	ds, _ := drafts.ForState(be.State).List()
	if len(ds) != 1 || ds[0].New.To != "frontend" || ds[0].New.Due == nil || ds[0].New.Ref != "SHOP-42" || ds[0].Note != "check the field name" {
		t.Fatalf("drafts: %+v", ds)
	}
	if vs, _ := fe.Person.List(ctx, "all"); len(vs) != 0 {
		t.Fatalf("a draft reached the hub: %+v", vs)
	}
	_, err := call(t, be.Env, "handoff_draft", map[string]any{"to": "be1", "title": "x", "spec": "s"})
	wantErr(t, err, "yourself")
	_, err = call(t, be.Env, "handoff_draft", map[string]any{"to": "frontend", "title": "x", "spec": "s", "kind": "chore"})
	wantErr(t, err, "unknown kind")
	_, err = call(t, be.Env, "handoff_draft", map[string]any{"to": "frontend", "title": "x", "spec": "s", "recipient": "y"})
	wantErr(t, err, "unknown field")
	_, err = call(t, be.Env, "handoff_draft", map[string]any{"to": "frontend", "title": "x", "spec": "s", "due": "tomorrow"})
	wantErr(t, err, "YYYY-MM-DD")
	notJoined := hubcli.Env{StateDir: func() (string, error) { return t.TempDir(), nil }}
	_, err = call(t, notJoined, "handoff_draft", map[string]any{"to": "frontend", "title": "x", "spec": "s"})
	wantErr(t, err, "not joined")
}

func TestInboxShow(t *testing.T) {
	h := hubtest.New(t)
	qa := h.Join("qa1", "qa")
	be := h.Join("be1", "backend")
	v, err := qa.Person.Create(ctx, client.NewHandoff{To: "backend", Title: "500 on /cart", Kind: handoff.KindBug, Spec: hubtest.Spec, Ref: "SHOP-42", Contract: "GET /cart -> 200"})
	if err != nil {
		t.Fatal(err)
	}
	var rows []inboxRow
	if err := json.Unmarshal([]byte(must(t, be.Env, "handoff_inbox", map[string]any{})), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != v.ID || rows[0].Kind != "bug" || rows[0].State != "submitted" || rows[0].WaitingOn != "backend" || rows[0].Ref != "SHOP-42" || rows[0].Mode != "facts-auto" || rows[0].WaitingFor == "" {
		t.Fatalf("inbox: %+v", rows)
	}
	var s showOut
	if err := json.Unmarshal([]byte(must(t, be.Env, "handoff_show", map[string]any{"id": "#" + v.ID})), &s); err != nil {
		t.Fatal(err)
	}
	if s.Spec != hubtest.Spec || s.Contract != "GET /cart -> 200" || s.Rev != 1 || s.From != "qa1" || len(s.Warnings) != 0 {
		t.Fatalf("show: %+v", s)
	}
	_, err = call(t, be.Env, "handoff_show", map[string]any{"id": "999"})
	wantErr(t, err, "no such handoff")
}

func TestReplyFactsAutoPostsWithAgentToken(t *testing.T) {
	h := hubtest.New(t)
	qa := h.Join("qa1", "qa")
	be := h.Join("be1", "backend")
	fe := h.Join("fe1", "frontend")
	v, err := qa.Person.Create(ctx, client.NewHandoff{To: "backend", Title: "500 on /cart", Kind: handoff.KindBug, Spec: hubtest.Spec})
	if err != nil {
		t.Fatal(err)
	}
	ev := []map[string]string{{"ref": "internal/cart/handler.go:42", "note": "returns 500 when the cart is empty"}}
	// Nobody of the role took it yet: the agent is told its owner takes it first.
	_, err = call(t, be.Env, "handoff_reply", map[string]any{"id": v.ID, "op": "open", "kind": "question", "class": "fact",
		"text": "Empty cart: 200 with [] or 404?", "evidence": ev})
	wantErr(t, err, "take it first")
	if _, err := be.Person.Post(ctx, v.ID, handoff.Message{Op: "claim"}); err != nil {
		t.Fatal(err)
	}
	out := must(t, be.Env, "handoff_reply", map[string]any{"id": v.ID, "op": "open", "kind": "question", "class": "fact",
		"text": "Empty cart: 200 with [] or 404?", "evidence": ev})
	if !strings.Contains(out, "Posted") || !strings.Contains(out, "1 open point") {
		t.Fatalf("reply: %s", out)
	}
	got, _ := qa.Person.Get(ctx, v.ID)
	if len(got.Points) != 1 || !got.Points[0].By.Agent || got.Points[0].By.Member != "be1" || got.Receiver != "be1" {
		t.Fatalf("point not posted by the agent: %+v", got.Points)
	}
	if ds, _ := drafts.ForState(be.State).List(); len(ds) != 0 {
		t.Fatalf("facts-auto made a draft: %+v", ds)
	}

	// The hub's refusals come back as tool errors with the hub's message.
	_, err = call(t, be.Env, "handoff_reply", map[string]any{"id": v.ID, "op": "open", "kind": "objection", "class": "fact", "text": "no evidence"})
	wantErr(t, err, "HTTP 4")
	_, err = call(t, fe.Env, "handoff_reply", map[string]any{"id": v.ID, "op": "note", "text": "hi"})
	wantErr(t, err, "not a side of this handoff (HTTP 403)")
	_, err = call(t, qa.Env, "handoff_reply", map[string]any{"id": v.ID, "op": "resolve", "point": 1, "evidence": ev})
	wantErr(t, err, "(HTTP 4") // only the raiser resolves

	// Person-only ops never leave the tool.
	for _, op := range []string{"accept", "decide", "reject", "cancel", "reopen", "call"} {
		_, err = call(t, be.Env, "handoff_reply", map[string]any{"id": v.ID, "op": op, "point": 1, "text": "x"})
		wantErr(t, err, "owner's")
	}
	_, err = call(t, be.Env, "handoff_reply", map[string]any{"id": v.ID, "op": "note", "text": "x", "evidence": []map[string]string{{"ref": "a.go:1", "note": "line1\nline2"}}})
	wantErr(t, err, "never paste file content")
}

func TestReplyStaleStopSurfaces(t *testing.T) {
	h := hubtest.New(t)
	qa := h.Join("qa1", "qa")
	be := h.Join("be1", "backend")
	v, _ := qa.Person.Create(ctx, client.NewHandoff{To: "be1", Title: "t", Kind: handoff.KindBug, Spec: hubtest.Spec})
	must(t, be.Env, "handoff_reply", map[string]any{"id": v.ID, "op": "note", "text": "looking"})
	out := must(t, be.Env, "handoff_reply", map[string]any{"id": v.ID, "op": "note", "text": "still looking"})
	if !strings.Contains(out, "agent exchange stopped") {
		t.Fatalf("stop not reported: %s", out)
	}
	_, err := call(t, be.Env, "handoff_reply", map[string]any{"id": v.ID, "op": "note", "text": "again"})
	wantErr(t, err, "the agent exchange stopped, waiting on a person (HTTP 409)")
	var s showOut
	_ = json.Unmarshal([]byte(must(t, be.Env, "handoff_show", map[string]any{"id": v.ID})), &s)
	if s.AgentsStop == "" {
		t.Fatalf("show lacks the stop: %+v", s)
	}
}

func TestReplyReviewModeDrafts(t *testing.T) {
	h := hubtest.New(t)
	qa := h.Join("qa1", "qa")
	be := h.Join("be1", "backend")
	v, err := qa.Person.Create(ctx, client.NewHandoff{To: "be1", Title: "t", Kind: handoff.KindBug, Spec: hubtest.Spec, Mode: handoff.ModeReview})
	if err != nil {
		t.Fatal(err)
	}
	ev := []map[string]string{{"ref": "api/cart.go:10"}}
	out := must(t, be.Env, "handoff_reply", map[string]any{"id": v.ID, "op": "open", "kind": "proposal", "class": "decision",
		"text": "Paginate the cart?", "evidence": ev, "options": []string{"yes: smaller payloads, frontend change", "no: keep it simple"}})
	if !strings.Contains(out, "Saved draft") || !strings.Contains(out, "review mode") {
		t.Fatalf("reply: %s", out)
	}
	got, _ := qa.Person.Get(ctx, v.ID)
	if len(got.Msgs) != 0 {
		t.Fatalf("review mode posted: %+v", got.Msgs)
	}
	st := drafts.ForState(be.State)
	ds, _ := st.List()
	if len(ds) != 1 || ds[0].Author != "be1" || ds[0].HandoffID != v.ID || ds[0].Msg.Op != "open" || len(ds[0].Msg.Options) != 2 {
		t.Fatalf("drafts: %+v", ds)
	}
	// A reply the hub would refuse is refused now, not at send time.
	_, err = call(t, be.Env, "handoff_reply", map[string]any{"id": v.ID, "op": "answer", "point": 7, "text": "x"})
	wantErr(t, err, "no point 7")
	if ds, _ := st.List(); len(ds) != 1 {
		t.Fatalf("refused reply drafted: %+v", ds)
	}
	// The owner sends the draft as a person.
	nv, err := st.Send(ctx, be.Person, ds[0].ID, drafts.SendOptions{Member: be.Name})
	if err != nil || len(nv.Points) != 1 || nv.Points[0].By.Agent || nv.Points[0].Status != "needs-person" {
		t.Fatalf("send: %+v %v", nv.Points, err)
	}
	var s showOut
	_ = json.Unmarshal([]byte(must(t, be.Env, "handoff_show", map[string]any{"id": v.ID})), &s)
	if s.MyDrafts != 0 {
		t.Fatalf("drafts count after send: %d", s.MyDrafts)
	}

	// In facts-auto, a revise is still a draft.
	v2, _ := be.Person.Create(ctx, client.NewHandoff{To: "qa1", Title: "t2", Kind: handoff.KindSpec, Spec: hubtest.Spec})
	out = must(t, be.Env, "handoff_reply", map[string]any{"id": v2.ID, "op": "revise", "text": hubtest.Spec + "\nmore"})
	if !strings.Contains(out, "always the owner's") {
		t.Fatalf("revise: %s", out)
	}
	_ = json.Unmarshal([]byte(must(t, be.Env, "handoff_show", map[string]any{"id": v2.ID})), &s)
	if s.MyDrafts != 1 || s.Rev != 1 {
		t.Fatalf("revise posted or not counted: %+v", s)
	}
}
