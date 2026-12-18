package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/view"
)

func TestUIChatParams(t *testing.T) {
	l := start(t, Options{}, dataFake())
	for _, q := range []string{"", "conv=../x", "conv=-x", "conv=01C1&n=0", "conv=01C1&n=500", "conv=01C1&n=x",
		"conv=01C1&before=-1", "conv=01C1&before=x"} {
		resp, body := l.get(t, "/ui/chat?"+q)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, `"error"`) || !strings.Contains(body, `"fix"`) {
			t.Errorf("%q: %d %s", q, resp.StatusCode, body)
		}
	}
	if resp, _ := l.get(t, "/ui/chat?conv=01C1&n=200&before=0"); resp.StatusCode != http.StatusOK {
		t.Errorf("bounds: %d", resp.StatusCode)
	}
}

func TestUIChatPages(t *testing.T) {
	f := dataFake()
	f.Chats = map[string]view.ChatJSON{"01C1": {ID: "01C1", Full: true, Prev: 4242,
		Msgs: []view.ChatMsg{{Role: "user", Kind: "text", Text: "hi"}}}}
	l := start(t, Options{}, f)
	resp, body := l.get(t, "/ui/chat?conv=01C1")
	var c view.ChatJSON
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &c) != nil || c.Prev != 4242 || len(c.Msgs) != 1 || !c.Full {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	resp, body = l.get(t, "/ui/chat?conv=01C1&before=4242")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	resp, body = l.get(t, "/ui/chat?conv=01C2")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `"msgs": []`) {
		t.Errorf("unknown conv in fake: %d %s", resp.StatusCode, body)
	}
	f.ChatErr = errors.New("boom")
	if resp, _ := l.get(t, "/ui/chat?conv=01C1"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("error: %d", resp.StatusCode)
	}
}
