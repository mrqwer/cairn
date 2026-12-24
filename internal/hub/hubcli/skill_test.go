package hubcli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillContent(t *testing.T) {
	s := string(Skill)
	if !strings.HasPrefix(s, "---\nname: cairn-handoff\ndescription: ") {
		t.Fatalf("frontmatter: %.80s", s)
	}
	_, body, ok := strings.Cut(strings.TrimPrefix(s, "---\n"), "\n---\n")
	if !ok {
		t.Fatal("no closing frontmatter line")
	}
	if n := strings.Count(body, "\n"); n > 60 {
		t.Errorf("body is %d lines, want at most 60", n)
	}
	for _, w := range []string{"handoff_show", "handoff_reply", "handoff_draft", "handoff_inbox", "review-handoff", "draft-spec", "verify-fix", "path/to/file.go:42", "Never paste file content"} {
		if !strings.Contains(body, w) {
			t.Errorf("skill lacks %q", w)
		}
	}
}

func TestSkillCommand(t *testing.T) {
	p := newPerson(t)
	out, err := p.run("", "handoff", "skill")
	if err != nil || out != string(Skill) {
		t.Fatalf("print: %v\n%s", err, out)
	}
	if _, err := p.run("", "handoff", "skill", "--force"); err == nil {
		t.Error("--force without --install accepted")
	}
	dir := t.TempDir()
	if _, err := p.run("", "handoff", "skill", "--install", filepath.Join(dir, "nope")); err == nil {
		t.Error("install into a missing folder accepted")
	}
	out, err = p.run("", "handoff", "skill", "--install", dir)
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	claude := filepath.Join(dir, ".claude", "skills", "cairn-handoff", "SKILL.md")
	open := filepath.Join(dir, ".agents", "skills", "cairn-handoff", "SKILL.md")
	for _, f := range []string{claude, open} {
		if b, err := os.ReadFile(f); err != nil || !bytes.Equal(b, Skill) {
			t.Fatalf("%s: %v", f, err)
		}
		if !strings.Contains(out, "wrote "+f) {
			t.Errorf("output lacks %s: %s", f, out)
		}
	}
	// The same content again is fine; a different file is kept unless --force.
	if _, err := p.run("", "handoff", "skill", "--install", dir); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	if err := os.WriteFile(open, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(claude); err != nil {
		t.Fatal(err)
	}
	if _, err := p.run("", "handoff", "skill", "--install", dir); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("overwrote a different file: %v", err)
	}
	if b, _ := os.ReadFile(open); string(b) != "mine" {
		t.Fatal("the different file changed")
	}
	if _, err := os.Stat(claude); err == nil {
		t.Fatal("wrote the other path although the install was refused")
	}
	if _, err := p.run("", "handoff", "skill", "--install", dir, "--force"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(open); !bytes.Equal(b, Skill) {
		t.Fatal("--force did not replace it")
	}
}
