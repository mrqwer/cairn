package main

import (
	"bytes"
	"strings"
	"testing"
)

func runCode(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestHostCommandsWithoutSessions(t *testing.T) {
	home(t)
	if out := runOK(t, "sessions"); !strings.Contains(out, "no session runs") {
		t.Fatal(out)
	}
	for _, c := range []string{"run", "send", "queue", "sessions"} {
		if out := runOK(t, c, "--help"); !strings.HasPrefix(out, "usage: cairn-desk "+c) {
			t.Errorf("%s --help = %q", c, out)
		}
	}
	for _, c := range []struct {
		args []string
		code int
		msg  string
	}{
		{[]string{"send", "x"}, 2, "usage"},
		{[]string{"send", "proj", "hi"}, 1, "no session runs"},
		{[]string{"queue"}, 2, "usage"},
		{[]string{"queue", "proj", "--move", "id"}, 2, "usage"},
		{[]string{"run"}, 2, "usage"},
		{[]string{"run", "agy"}, 2, "usage"},
		{[]string{"run", "--account", "Bad!", "claude"}, 2, "bad account"},
		{[]string{"run", "--account", "work", "claude"}, 1, "no claude account work"},
		{[]string{"hook"}, 0, "usage"},
	} {
		code, _, stderr := runCode(t, c.args...)
		if code != c.code || !strings.Contains(stderr, c.msg) {
			t.Errorf("%v = %d %q, want %d %q", c.args, code, stderr, c.code, c.msg)
		}
	}
}
