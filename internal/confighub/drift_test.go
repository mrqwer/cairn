package confighub_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
)

func drift(t *testing.T, h confighub.Hub) confighub.DriftReport {
	t.Helper()
	rep, err := confighub.Drift(context.Background(), h)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// (a) A shared section whose rendered copies differ between tools.
func TestDriftSharedSectionDiffers(t *testing.T) {
	r := newRig(t)
	enableTargets(t, r.e, "codex", "context/user")
	r.hub("version = 1\n[context.base]\ntools = [\"claude\", \"codex\"]\n", map[string]string{"context/base.md": "Base line\n"})
	if _, err := r.apply(confighub.Filter{}, &approver{yes: true}); err != nil {
		t.Fatal(err)
	}
	h, _ := confighub.Load(r.loadedEnv())
	if rep := drift(t, h); len(rep.Sections) != 0 {
		t.Fatalf("drift right after apply: %+v", rep.Sections)
	}
	md := r.claudeMD()
	if err := os.WriteFile(md, []byte(strings.Replace(readS(t, md), "Base line", "Base line edited in claude", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	rep := drift(t, h)
	if len(rep.Sections) != 1 {
		t.Fatalf("sections: %+v", rep.Sections)
	}
	sd := rep.Sections[0]
	if sd.ID != "context.base" || fmt.Sprint(sd.Tools) != "[claude codex]" {
		t.Fatalf("%+v", sd)
	}
	if !strings.Contains(sd.Diff, "-Base line\n") && !strings.Contains(sd.Diff, "+Base line edited in claude") &&
		!strings.Contains(sd.Diff, "- Base line") && !strings.Contains(sd.Diff, "+ Base line edited in claude") {
		t.Fatalf("diff:\n%s", sd.Diff)
	}
	if !strings.Contains(sd.Diff, "edited in claude") {
		t.Fatalf("diff lacks the edit:\n%s", sd.Diff)
	}
}

// projectRig registers project p1 and returns its root.
func projectRig(t *testing.T) (*rig, confighub.Hub, string) {
	t.Helper()
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n")
	h, ps := confighub.Load(r.loadedEnv())
	if len(ps) != 0 {
		t.Fatal(problems(ps))
	}
	repo := addProject(t, &h, r.fh)
	return r, h, repo
}

// (b) A CLAUDE.md that only imports AGENTS.md is linked, not drift; one
// with its own different text is drift.
func TestDriftImportOnlyIsLinked(t *testing.T) {
	_, h, repo := projectRig(t)
	put(t, repo, "AGENTS.md", "Use tabs.\n")
	put(t, repo, "CLAUDE.md", "@AGENTS.md\n")
	rep := drift(t, h)
	if len(rep.Projects) != 1 || !rep.Projects[0].Linked || rep.Projects[0].Diff != "" || rep.Projects[0].Project != "p1" {
		t.Fatalf("projects: %+v", rep.Projects)
	}
	if rep.Differs() {
		t.Fatal("a linked pair is not drift")
	}
	put(t, repo, "CLAUDE.md", "Use spaces.\n")
	rep = drift(t, h)
	if len(rep.Projects) != 1 || rep.Projects[0].Linked || !strings.Contains(rep.Projects[0].Diff, "Use spaces.") || !rep.Differs() {
		t.Fatalf("projects: %+v", rep.Projects)
	}
	// An import that brings in exactly the other file's text is no drift.
	put(t, repo, "docs/shared.md", "Use tabs.\n")
	put(t, repo, "CLAUDE.md", "@docs/shared.md\n")
	if rep := drift(t, h); rep.Differs() {
		t.Fatalf("expanded import equals AGENTS.md: %+v", rep.Projects)
	}
}

// Imports are followed to depth 5; past it a warning, and the comparison
// still runs.
func TestDriftImportDepthLimitWarns(t *testing.T) {
	_, h, repo := projectRig(t)
	put(t, repo, "AGENTS.md", "Agents text.\n")
	put(t, repo, "CLAUDE.md", "Top.\n@i1.md\n")
	for i := 1; i <= 7; i++ {
		put(t, repo, fmt.Sprintf("i%d.md", i), fmt.Sprintf("level %d\n@i%d.md\n", i, i+1))
	}
	// An import outside the project and the home is never read.
	put(t, filepath.Dir(h.Env.XDG.Home), "elsewhere.md", "outside text\n")
	put(t, repo, "i3.md", "level 3\n@i4.md\n@"+filepath.Join(filepath.Dir(h.Env.XDG.Home), "elsewhere.md")+"\n")
	rep := drift(t, h)
	warned := false
	for _, w := range rep.Warnings {
		warned = warned || strings.Contains(w, "depth") || strings.Contains(w, "deeper")
	}
	if !warned {
		t.Fatalf("no depth warning: %q", rep.Warnings)
	}
	if len(rep.Projects) != 1 || !rep.Differs() {
		t.Fatalf("comparison did not continue: %+v", rep.Projects)
	}
	d := rep.Projects[0].Diff
	if !strings.Contains(d, "level 5") || strings.Contains(d, "level 6") || strings.Contains(d, "outside text") {
		t.Fatalf("diff:\n%s", d)
	}
}

// Review fix 8: drift never reads an import below ~/.ssh, ~/.aws, ~/.gnupg
// or ~/.kube.
func TestDriftImportDenyList(t *testing.T) {
	_, h, repo := projectRig(t)
	home := h.Env.XDG.Home
	put(t, home, ".aws/credentials", "something = plainvalue123\n")
	put(t, repo, "AGENTS.md", "Agents.\n")
	put(t, repo, "CLAUDE.md", "Top.\n@~/.aws/credentials\n")
	rep := drift(t, h)
	if s := fmt.Sprintf("%+v", rep); strings.Contains(s, "plainvalue123") {
		t.Fatalf("a secrets directory was read:\n%s", s)
	}
	warned := false
	for _, w := range rep.Warnings {
		warned = warned || strings.Contains(w, ".aws")
	}
	if !warned {
		t.Fatalf("no warning: %q", rep.Warnings)
	}
}

// Review fix 9: a file imported twice is read twice, as Claude reads it;
// only a cycle stops.
func TestDriftImportTwiceExpandsTwice(t *testing.T) {
	_, h, repo := projectRig(t)
	put(t, repo, "rule.md", "Use tabs.\n")
	put(t, repo, "loop.md", "Loop.\n@loop.md\n")
	put(t, repo, "AGENTS.md", "Use tabs.\nUse tabs.\nLoop.\n@loop.md\n")
	put(t, repo, "CLAUDE.md", "@rule.md\n@rule.md\n@loop.md\n")
	if rep := drift(t, h); rep.Differs() {
		t.Fatalf("drift: %+v", rep.Projects)
	}
}
