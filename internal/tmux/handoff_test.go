package tmux

import (
	"context"
	"errors"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/execx"
)

func TestLastClientSwitchAndOpenWindow(t *testing.T) {
	ctx := context.Background()
	list := "tmux -u -L s list-clients -F #{client_activity}\t#{client_name}\t#{session_id}"
	f := &execx.FakeRunner{Responses: map[string]execx.Response{
		list: {Out: []byte("100\t/dev/pts/1\t$1\n300\t/dev/pts/7\t$4\n200\t/dev/pts/2\t$2\n")},
		"tmux -u -L s switch-client -c /dev/pts/7 -t $4":                                             {},
		"tmux -u -L s new-window -t $4: -n login work -c /h -e A=1 -- cairn accounts login claude w": {},
	}}
	c := Client{R: f, Socket: "s"}
	name, sid, err := c.LastClient(ctx)
	if err != nil || name != "/dev/pts/7" || sid != "$4" {
		t.Fatalf("LastClient = %q %q %v", name, sid, err)
	}
	if err := c.SwitchClient(ctx, name, sid); err != nil {
		t.Fatal(err)
	}
	if err := c.OpenWindow(ctx, sid, "login work", "/h", []string{"A=1"}, []string{"cairn", "accounts", "login", "claude", "w"}); err != nil {
		t.Fatal(err)
	}
	if err := c.OpenWindow(ctx, "demo", "x", "", nil, []string{"vi"}); err == nil {
		t.Fatal("a session name was accepted")
	}
	f = &execx.FakeRunner{Responses: map[string]execx.Response{list: {}}}
	if _, _, err := (Client{R: f, Socket: "s"}).LastClient(ctx); !errors.Is(err, ErrNoClient) {
		t.Fatalf("no client: %v", err)
	}
	f = &execx.FakeRunner{Responses: map[string]execx.Response{list: {Out: []byte("no server running on /tmp/x\n"), Err: errors.New("exit status 1")}}}
	if _, _, err := (Client{R: f, Socket: "s"}).LastClient(ctx); !errors.Is(err, ErrNoClient) {
		t.Fatalf("no server: %v", err)
	}
}
