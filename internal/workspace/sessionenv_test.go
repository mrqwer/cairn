package workspace

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/execx"
)

func TestSessionEnvFromUserManager(t *testing.T) {
	r := &execx.FakeRunner{Responses: map[string]execx.Response{"systemctl --user show-environment": {Out: []byte(
		"HOME=/home/u\nWAYLAND_DISPLAY=wayland-0\nDISPLAY=:0\nXDG_SESSION_TYPE=wayland\nXDG_CURRENT_DESKTOP=GNOME\nHYPRLAND_INSTANCE_SIGNATURE=$'a\\nb'\n")}}}
	got := SessionEnv(context.Background(), r, func(string) (string, bool) { return "from-process", true })
	want := map[string]string{"WAYLAND_DISPLAY": "wayland-0", "DISPLAY": ":0", "XDG_SESSION_TYPE": "wayland", "XDG_CURRENT_DESKTOP": "GNOME"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("env %v", got)
	}
}

func TestSessionEnvFallsBackToProcess(t *testing.T) {
	r := &execx.FakeRunner{Responses: map[string]execx.Response{"systemctl --user show-environment": {Err: errors.New("no bus")}}}
	got := SessionEnv(context.Background(), r, func(k string) (string, bool) {
		if k == "DISPLAY" {
			return ":1", true
		}
		return "", k == "WAYLAND_DISPLAY"
	})
	if !reflect.DeepEqual(got, map[string]string{"DISPLAY": ":1"}) {
		t.Fatalf("env %v", got)
	}
}
