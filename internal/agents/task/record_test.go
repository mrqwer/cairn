package task

import (
	"strings"
	"testing"
)

func recTask() Task {
	return Task{ID: "01JABCDEFGHJKMNPQRSTVWXYZ0", Title: "Fix login", Slug: "fix-login", Project: "demo",
		Status: StatusDone, Isolation: IsolationHere,
		Repos: []Repo{{Repo: "/home/u/src/demo", Branch: "task/fix-login", Base: "main"}}}
}

func TestDraftUsesRealFiles(t *testing.T) {
	d := Draft(recTask(), []string{"internal/db/pool.go", "cmd/x.go", "bad\nname"},
		[]string{"3f2a9c1aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "b81d0e4bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}, []string{"login agent"})
	for _, want := range []string{"Goal:", "Changed: internal/db/pool.go, cmd/x.go", "Decision: TODO", "Verify: TODO",
		"Links:", "task/fix-login", "3f2a9c1..b81d0e4", "login agent"} {
		if !strings.Contains(d, want) {
			t.Errorf("missing %q in:\n%s", want, d)
		}
	}
	if strings.Contains(d, "bad") {
		t.Errorf("file with a control character kept:\n%s", d)
	}
	if allOK(Gate(d)) {
		t.Error("a skeleton must not pass the gate")
	}
	e := Draft(recTask(), nil, nil, nil)
	if !strings.Contains(e, "Changed: TODO") || strings.Contains(e, "..") {
		t.Errorf("empty input is invented:\n%s", e)
	}
	one := Draft(recTask(), nil, []string{"3f2a9c1aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}, nil)
	if !strings.Contains(one, "commit 3f2a9c1") || strings.Contains(one, "3f2a9c1..") {
		t.Errorf("single commit:\n%s", one)
	}
	many := make([]string, 30)
	for i := range many {
		many[i] = "dir/f" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + ".go"
	}
	if m := Draft(recTask(), many, nil, nil); !strings.Contains(m, "more") || strings.Contains(m, many[29]) {
		t.Errorf("long file list is not cut:\n%s", m)
	}
}

func TestAnchorsCleanAndInOrder(t *testing.T) {
	text := "Goal: x.\nChanged: ./internal/db/pool.go, docs/заметка.md, ../../etc/passwd, internal/db/pool.go.\nVerify: go test ./internal/db\nLinks: branch task/fix-login, commit 3f2a9c1, https://example.com/a/b\n"
	got := Anchors(text, "task/fix-login")
	want := []string{"internal/db/pool.go", "docs/заметка.md", "internal/db"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q, want %q", got, want)
	}
}
