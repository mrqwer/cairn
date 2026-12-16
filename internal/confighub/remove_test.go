package confighub_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/inventory"
)

// Items removed from the hub: their output is planned for removal (shown
// first); an adopted item's output is only released.
func TestOrphanRemovedAdoptedReleased(t *testing.T) {
	r := newRig(t)
	r.hub(rigHub, rigFiles)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	adopted := r.fh.path(".gemini/config/rules/old.md")
	writeFile(t, adopted, "Mine before cairn\n")
	inv := r.inv()
	inv.Upsert(inventory.Entry{Path: adopted, Class: inventory.HubAdopted, Policy: "user:rule.old@agy", SHA256: confighub.ContentHash([]byte("Mine before cairn\n"))})
	if err := inv.SavePerm(fsx.Root{}, r.managed(), 0o600); err != nil {
		t.Fatal(err)
	}
	h := r.hub("version = 1\n[context.base]\ntools = [\"claude\"]\n", nil)
	p := r.plan(h, confighub.Filter{PruneAll: true})
	if len(p.Steps) < 3 {
		t.Fatalf("plan:\n%s", dumpSteps(p))
	}
	got := map[string]string{}
	for i, s := range p.Steps[:3] {
		got[s.Rendering.Path] = s.Action
		if s.Rendering.State != confighub.StatePending {
			t.Fatalf("orphan %d: %s", i, dumpSteps(p))
		}
	}
	if got[r.ruleFile()] != confighub.ActionRemove || got[r.skillDir()] != confighub.ActionRemove || got[adopted] != confighub.ActionRelease {
		t.Fatalf("orphans not first or wrong: %v\n%s", got, dumpSteps(p))
	}
	if rep := p.Report(true); !strings.Contains(rep.Items[len(rep.Items)-1].Renderings[0].Diff+allDiffs(rep), "(removed)") {
		t.Fatalf("diff does not show the removal: %+v", rep)
	}
	res, err := confighub.Apply(context.Background(), p, r.hs, nil)
	if err != nil {
		t.Fatal(err)
	}
	if exists(r.ruleFile()) || exists(r.skillDir()) || !exists(r.claudeMD()) {
		t.Fatal("orphans not removed")
	}
	if readS(t, adopted) != "Mine before cairn\n" {
		t.Fatal("adopted output touched")
	}
	inv = r.inv()
	if len(inv.Entries) != 1 {
		t.Fatalf("records %+v", inv.Entries)
	}
	if _, err := r.hs.Undo(res.Event.ID); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(r.skillDir(), "ref", "note.md")) || !strings.Contains(readS(t, r.ruleFile()), "Style v1") {
		t.Fatal("undo did not bring the orphans back")
	}
	if len(r.inv().Entries) != 4 {
		t.Fatalf("records after undo %+v", r.inv().Entries)
	}
}

func allDiffs(rep confighub.Report) string {
	var b strings.Builder
	for _, it := range rep.Items {
		for _, rd := range it.Renderings {
			b.WriteString(rd.Diff)
		}
	}
	return b.String()
}

// hub.toml gone while cairn owns output: nothing is planned, so nothing is
// removed.
func TestHubMissingRefusesRemovals(t *testing.T) {
	r := newRig(t)
	h := r.hub(rigHub, rigFiles)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := (fsx.Root{}).Remove(filepath.Join(userHub(r.e), "hub.toml")); err != nil {
		t.Fatal(err)
	}
	h2, _ := confighub.Load(h.Env)
	p, err := confighub.BuildPlan(context.Background(), h2, confighub.Filter{})
	if !errors.Is(err, confighub.ErrHubMissing) || len(p.Steps) != 0 {
		t.Fatalf("%v %d", err, len(p.Steps))
	}
	if !exists(r.ruleFile()) || !exists(r.skillDir()) || !exists(r.claudeMD()) {
		t.Fatal("output removed")
	}
}

func TestRmAndReleaseUndo(t *testing.T) {
	const hubTOML = rigHub + "\n[context.more] # second section\ntools = [\"claude\"]\n\n# trailing comment\n"
	files := map[string]string{"context/more.md": "More\n"}
	for k, v := range rigFiles {
		files[k] = v
	}
	r := newRig(t)
	h := r.hub(hubTOML, files)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	hubFile := filepath.Join(userHub(r.e), "hub.toml")
	beforeMD := readS(t, r.claudeMD())

	// rm of a file item: output deleted, item gone from hub.toml, the rest
	// of hub.toml byte-identical.
	res, err := confighub.Remove(context.Background(), h, confighub.Ref{Kind: "rule", ID: "style"}, r.hs)
	if err != nil {
		t.Fatal(err)
	}
	if res.Event.Kind != "config.rm" || exists(r.ruleFile()) {
		t.Fatalf("rm: %+v", res.Event)
	}
	if got := readS(t, hubFile); got != strings.Replace(hubTOML, "[rule.style]\ntools = [\"agy\"]\n\n", "", 1) {
		t.Fatalf("hub.toml after rm:\n%s", got)
	}
	if _, err := r.hs.Undo(res.Event.ID); err != nil {
		t.Fatal(err)
	}
	if readS(t, hubFile) != hubTOML || !exists(r.ruleFile()) {
		t.Fatal("rm not undone")
	}
	if _, ok := r.inv().GetKey(r.ruleFile(), ""); !ok {
		t.Fatal("record not restored")
	}

	// rm of one context section: the shared block is rewritten without it.
	h, _ = confighub.Load(h.Env)
	res, err = confighub.Remove(context.Background(), h, confighub.Ref{Kind: "context", ID: "more"}, r.hs)
	if err != nil {
		t.Fatal(err)
	}
	if md := readS(t, r.claudeMD()); strings.Contains(md, "More") || !strings.Contains(md, "Base v1") {
		t.Fatalf("block after rm: %q", md)
	}
	if _, err := r.hs.Undo(res.Event.ID); err != nil {
		t.Fatal(err)
	}
	if readS(t, r.claudeMD()) != beforeMD || readS(t, hubFile) != hubTOML {
		t.Fatal("block rm not undone")
	}

	// release: ownership dropped, files untouched; undo takes it back.
	h, _ = confighub.Load(h.Env)
	res, err = confighub.Release(context.Background(), h, confighub.Ref{Kind: "skill", ID: "demo"}, r.hs)
	if err != nil {
		t.Fatal(err)
	}
	if res.Event.Kind != "config.release" || !exists(r.skillDir()) || len(res.Event.Files) != 0 {
		t.Fatalf("release: %+v", res.Event)
	}
	if _, ok := r.inv().GetKey(r.skillDir(), ""); ok {
		t.Fatal("still owned")
	}
	if s := oneStep(t, r.plan(h, confighub.Filter{}), "skill.demo", "claude"); s.Rendering.State != confighub.StateInSync && s.Rendering.State != confighub.StateConflict {
		t.Fatalf("after release: %s", s.Rendering.State)
	}
	if _, err := r.hs.Undo(res.Event.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.inv().GetKey(r.skillDir(), ""); !ok {
		t.Fatal("release not undone")
	}
	if _, err := confighub.Release(context.Background(), h, confighub.Ref{Kind: "rule", ID: "nope"}, r.hs); !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatalf("release of nothing: %v", err)
	}
}

// The hub.toml item remover: tables with sub-tables, a setting key, and a
// refusal (nothing changed) when the item is not a table it can cut.
func TestRemoveHubItemLines(t *testing.T) {
	src := "version = 1\n[mcp.gh]\ncommand = \"gh\"\n[mcp.gh.env]\nA = \"b\"\n\n[mcp.other]\ncommand = \"o\"\n[setting.claude]\nmodel = \"opus\"\ntheme = \"dark\"\n"
	cases := []struct {
		ref  confighub.Ref
		want string
	}{
		{confighub.Ref{Kind: "mcp", ID: "gh"}, "version = 1\n[mcp.other]\ncommand = \"o\"\n[setting.claude]\nmodel = \"opus\"\ntheme = \"dark\"\n"},
		{confighub.Ref{Kind: "setting", Tool: "claude", ID: "model"}, "version = 1\n[mcp.gh]\ncommand = \"gh\"\n[mcp.gh.env]\nA = \"b\"\n\n[mcp.other]\ncommand = \"o\"\n[setting.claude]\ntheme = \"dark\"\n"},
	}
	for _, c := range cases {
		got, err := confighub.RemoveHubItem([]byte(src), c.ref)
		if err != nil || string(got) != c.want {
			t.Fatalf("%s: %v\n%s", c.ref, err, got)
		}
	}
	inline := "version = 1\nmcp.gh = { command = \"gh\" }\n"
	if _, err := confighub.RemoveHubItem([]byte(inline), confighub.Ref{Kind: "mcp", ID: "gh"}); err == nil {
		t.Fatal("inline table cut")
	}
}

// config rm cuts the item's table run out of hub.toml through tomledit:
// comments, blank lines, multi-line values and CRLF elsewhere stay byte
// for byte; an item declared inline is refused with its line.
func TestRmEditsHubTomlSurgically(t *testing.T) {
	const hubTOML = "version = 1 # schema\n# my hub\n[context.base]   # shared\ntools = [\n  \"claude\", # the main one\n]\n\n" +
		"# style rules, see rules/style.md\n[rule.style]\ntools = [\"agy\"]\n# a note inside the item\n\n" +
		"# demo skill below\n[skill.demo]\ntools = [\"claude\"]\n\n# trailing comment\n"
	r := newRig(t)
	h := r.hub(hubTOML, rigFiles)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	res, err := confighub.Remove(context.Background(), h, confighub.Ref{Kind: "rule", ID: "style"}, r.hs)
	if err != nil {
		t.Fatal(err)
	}
	// The comment after the item's last statement is kept (tomledit never
	// deletes comment lines below a table's last statement).
	want := strings.Replace(hubTOML, "[rule.style]\ntools = [\"agy\"]\n", "", 1)
	if got := readS(t, filepath.Join(userHub(r.e), "hub.toml")); got != want {
		t.Fatalf("hub.toml after rm:\n%q\nwant\n%q", got, want)
	}
	if exists(r.ruleFile()) || res.Event.Kind != "config.rm" {
		t.Fatal("output not removed")
	}

	crlfHub := strings.ReplaceAll(hubTOML, "\n", "\r\n")
	got, err := confighub.RemoveHubItem([]byte(crlfHub), confighub.Ref{Kind: "skill", ID: "demo"})
	if err != nil || string(got) != strings.Replace(crlfHub, "[skill.demo]\r\ntools = [\"claude\"]\r\n\r\n", "", 1) {
		t.Fatalf("CRLF: %v\n%q", err, got)
	}
	got, err = confighub.RemoveHubItem([]byte("version = 1\n[setting.codex]\nmodel = \"m\" # mine\nnotify = [\n  \"a\",\n]\n"),
		confighub.Ref{Kind: "setting", Tool: "codex", ID: "notify"})
	if err != nil || string(got) != "version = 1\n[setting.codex]\nmodel = \"m\" # mine\n" {
		t.Fatalf("multi-line setting: %v\n%q", err, got)
	}
	_, err = confighub.RemoveHubItem([]byte("version = 1\n\nmcp.gh = { command = \"gh\" }\n"), confighub.Ref{Kind: "mcp", ID: "gh"})
	if !errors.Is(err, confighub.ErrNotSurgical) || !strings.Contains(err.Error(), "line 3") {
		t.Fatalf("inline item: %v", err)
	}
}
