package keychain

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/execx"
)

func TestClaudeService(t *testing.T) {
	if got := ClaudeService(""); got != "Claude Code-credentials" {
		t.Errorf("default: %q", got)
	}
	// sha256sum of the path (printf, no newline) starts 39ae2174.
	got := ClaudeService("/Users/u/.local/share/cairn/accounts/claude/work")
	if got != "Claude Code-credentials-39ae2174" {
		t.Errorf("config dir: %q", got)
	}
	if got == ClaudeService("/Users/u/other") {
		t.Error("two config dirs share a service")
	}
}

func TestFindArgvAndSecrecy(t *testing.T) {
	const secret = `{"claudeAiOauth":{"accessToken":"sk-ant-oat01-SECRET"}}`
	svc := ClaudeService("")
	if got := FindArgs(svc); !slices.Equal(got, []string{"find-generic-password", "-s", "Claude Code-credentials", "-w"}) {
		t.Fatalf("argv %q", got)
	}
	r := &execx.FakeRunner{Responses: map[string]execx.Response{
		"security find-generic-password -s " + svc + " -w": {Out: []byte(secret + "\n")},
		"security find-generic-password -s " + svc:         {Out: []byte("keychain: \"login\"\nattributes: ...\n")},
	}}
	b, err := Find(context.Background(), r, svc)
	if err != nil || string(b) != secret {
		t.Fatalf("%q %v", b, err)
	}
	if !Has(context.Background(), r, svc) {
		t.Fatal("Has")
	}
	if r.Calls[0][0] != "security" || len(r.Calls) != 2 {
		t.Fatalf("calls %q", r.Calls)
	}
	// Missing: exit 44 is ErrNotFound.
	r.Responses["security find-generic-password -s x -w"] = execx.Response{Err: errors.New("exit status 44")}
	r.Responses["security find-generic-password -s x"] = execx.Response{Err: errors.New("exit status 44")}
	if _, err := Find(context.Background(), r, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if Has(context.Background(), r, "x") {
		t.Fatal("Has missing")
	}
	// Another failure never carries the output (which could hold a secret).
	r.Responses["security find-generic-password -s y -w"] = execx.Response{Out: []byte(secret), Err: errors.New("exit status 51")}
	_, err = Find(context.Background(), r, "y")
	if err == nil || errors.Is(err, ErrNotFound) || strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), "exit status 51") {
		t.Fatalf("failure: %v", err)
	}
}
