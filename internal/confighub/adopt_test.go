package confighub_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/inventory"
)

// fileStamp is a file's bytes and modification time.
type fileStamp struct {
	data  string
	mtime time.Time
}

// stamps is every regular file below root with its bytes and mtime.
func stamps(t *testing.T, root string) map[string]fileStamp {
	t.Helper()
	out := map[string]fileStamp{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[p] = fileStamp{string(b), st.ModTime()}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// scan loads the hub on disk and scans it.
func (r *rig) scan(f confighub.Filter) (confighub.Hub, []confighub.Found, []confighub.Skipped) {
	r.t.Helper()
	h, ps := confighub.Load(r.loadedEnv())
	if len(ps) != 0 {
		r.t.Fatalf("hub problems:\n%s", problems(ps))
	}
	found, skipped, err := confighub.Scan(context.Background(), h, f)
	if err != nil {
		r.t.Fatal(err)
	}
	return h, found, skipped
}

func foundOf(found []confighub.Found, name string) (confighub.Found, bool) {
	for _, f := range found {
		if f.Name() == name {
			return f, true
		}
	}
	return confighub.Found{}, false
}

func mustFound(t *testing.T, found []confighub.Found, name string) confighub.Found {
	t.Helper()
	f, ok := foundOf(found, name)
	if !ok {
		t.Fatalf("no found %s:\n%s", name, dumpFound(found))
	}
	return f
}

func dumpFound(found []confighub.Found) string {
	var b strings.Builder
	for _, f := range found {
		fmt.Fprintf(&b, "%s  %s  %s#%s  %s\n", f.Name(), f.Verdict, f.Path, f.Key, f.Detail)
	}
	return b.String()
}

// adoptable chooses every found that can be adopted, approving executables.
func adoptable(found []confighub.Found) []confighub.Choice {
	var cs []confighub.Choice
	for _, f := range found {
		if f.Verdict == confighub.VerdictCanAdopt || f.Verdict == confighub.VerdictExecutable {
			cs = append(cs, confighub.Choice{Tool: f.Tool, Ref: f.Ref(), Approve: true})
		}
	}
	return cs
}

func (r *rig) put(rel, body string) string {
	r.t.Helper()
	put(r.t, r.fh.Home, rel, body)
	return r.fh.path(rel)
}

const skillWalk = "---\nname: walkthrough\ndescription: Walk through code\n---\nWalk through it.\n"

// fakeSetup is an existing Claude + Codex + agy setup, none of it cairn's.
func (r *rig) fakeSetup() {
	r.put(".claude/CLAUDE.md", "# My notes\r\nKeep it short.\r\n")
	r.put(".claude/skills/walkthrough/SKILL.md", skillWalk)
	r.put(".claude/skills/walkthrough/ref/a.md", "A\n")
	r.put(".codex/skills/walkthrough/SKILL.md", skillWalk)
	r.put(".codex/skills/walkthrough/ref/a.md", "A\n")
	r.put(".claude/settings.json", "{\n  \"model\": \"opus\",\n  \"hooks\": {}\n}\n")
	r.put(".codex/config.toml", "model = \"o3\"\n# my servers\n[mcp_servers.fs]\ncommand = \"fs-mcp\"\nargs = [\"--root\", \"/srv\"]\n")
	r.put(".gemini/config/mcp_config.json", "{\"mcpServers\": {\"notes\": {\"serverUrl\": \"https://mcp.example.com/mcp\"}}}\n")
	r.put(".gemini/config/rules/style.md", "Use tabs.\n")
	r.put(".gemini/antigravity-cli/settings.json", "{\"theme\": \"dark\"}\n")
}

// Spec 10 invariant: after adopt every adopted item is in sync and every
// tool file is byte- and mtime-identical; undo takes the hub items back.
func TestAdoptThenDiffEmpty(t *testing.T) {
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n")
	r.fakeSetup()
	before := stamps(t, r.fh.Home)

	h, found, _ := r.scan(confighub.Filter{})
	for _, name := range []string{"claude:context.claude-user", "claude:skill.walkthrough", "codex:skill.walkthrough",
		"codex:mcp.fs", "agy:mcp.notes", "agy:rule.style", "claude:setting.claude.model", "codex:setting.codex.model", "agy:setting.agy.theme"} {
		f := mustFound(t, found, name)
		if f.Verdict != confighub.VerdictCanAdopt && f.Verdict != confighub.VerdictExecutable {
			t.Errorf("%s: %s (%s)", name, f.Verdict, f.Detail)
		}
	}
	if f := mustFound(t, found, "codex:mcp.fs"); f.Verdict != confighub.VerdictExecutable || !f.Executable {
		t.Errorf("codex:mcp.fs: %s executable=%v", f.Verdict, f.Executable)
	}
	if _, ok := foundOf(found, "claude:setting.claude.hooks"); ok {
		t.Error("hooks is the hook kind's key, never a setting")
	}
	res, err := confighub.Adopt(context.Background(), h, found, adoptable(found), r.hs)
	if err != nil {
		t.Fatal(err)
	}
	if res.Event.Kind != confighub.KindAdopt {
		t.Fatalf("event %+v", res.Event)
	}
	after := stamps(t, r.fh.Home)
	for p, s := range before {
		a, ok := after[p]
		if !ok || a.data != s.data || !a.mtime.Equal(s.mtime) {
			t.Errorf("%s changed by adopt", p)
		}
	}
	if len(after) != len(before) {
		t.Errorf("adopt created tool files: %d -> %d", len(before), len(after))
	}

	h2, ps := confighub.Load(r.loadedEnv())
	if len(ps) != 0 {
		t.Fatalf("hub problems after adopt:\n%s", problems(ps))
	}
	p := r.plan(h2, confighub.Filter{})
	if len(p.Steps) == 0 {
		t.Fatal("no steps")
	}
	for _, s := range p.Steps {
		if s.Rendering.State != confighub.StateInSync {
			t.Errorf("%s@%s: %s\n%s", s.Item.Ref, s.Rendering.Tool, s.Rendering.State, dumpSteps(p))
		}
	}
	for _, it := range p.Report(true).Items {
		for _, rd := range it.Renderings {
			if rd.Diff != "" {
				t.Errorf("%s: diff %q", it.ID, rd.Diff)
			}
		}
	}
	if _, err := confighub.Apply(context.Background(), p, r.hs, nil); !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatalf("apply after adopt: %v", err)
	}
	// The skill found in two tools with the same content is one item.
	if it, ok := find(h2, "skill.walkthrough"); !ok || !slices.Equal(it.Tools, []string{"claude", "codex"}) {
		t.Fatalf("skill.walkthrough: %+v", it)
	}
	if got := readS(t, filepath.Join(userHub(r.e), "context", "claude-user.md")); got != "# My notes\r\nKeep it short.\r\n" {
		t.Fatalf("context source %q", got)
	}
	for _, en := range r.inv().Entries {
		if en.Class != inventory.HubAdopted {
			t.Errorf("record %s#%s class %s", en.Path, en.Key, en.Class)
		}
	}

	// Undo takes the hub sources, records and approvals back; tool files stay.
	if _, err := r.hs.Undo(res.Event.ID); err != nil {
		t.Fatal(err)
	}
	if got := readS(t, filepath.Join(userHub(r.e), "hub.toml")); got != "version = 1\n" {
		t.Fatalf("hub.toml after undo:\n%s", got)
	}
	if exists(filepath.Join(userHub(r.e), "context", "claude-user.md")) {
		t.Fatal("hub source left after undo")
	}
	if n := len(r.inv().Entries); n != 0 {
		t.Fatalf("%d records left after undo", n)
	}
	if all, _ := confighub.NewTrustStore(r.e).All(); len(all) != 0 {
		t.Fatalf("approvals left after undo: %v", all)
	}
	final := stamps(t, r.fh.Home)
	for p, s := range before {
		if a := final[p]; a.data != s.data || !a.mtime.Equal(s.mtime) {
			t.Errorf("%s changed by undo", p)
		}
	}
}

type countRunner struct{ n *int }

func (c countRunner) Run(context.Context, string, ...string) ([]byte, error) {
	*c.n++
	return nil, errors.New("no process may start")
}

// Spec 15: an unaccepted adopt starts no tool process.
func TestScanStartsNoProcess(t *testing.T) {
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n")
	enableTargets(t, r.e, "claude", "mcp/user", "plugin/user")
	marker := filepath.Join(r.fh.Root, "ran")
	for _, tool := range []string{"claude", "codex", "agy", "tmux", "nvim"} {
		put(t, r.fh.Bin, tool, "#!/bin/sh\ntouch "+marker+"\n")
		if err := os.Chmod(filepath.Join(r.fh.Bin, tool), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r.fh.setenv("PATH", r.fh.Bin)
	runs, looks := 0, 0
	r.e.Runner = countRunner{&runs}
	look := r.e.LookPath
	r.e.LookPath = func(n string) (string, error) { looks++; return look(n) }
	r.fakeSetup()
	r.put(".claude.json", `{"mcpServers": {"gh": {"type": "stdio", "command": "gh-mcp", "args": [], "env": {}}}}`)
	r.put(".claude/plugins/installed_plugins.json", `{"plugins": {"fmt": {"enabled": true, "source": "fmt@market"}}}`)
	_, found, _ := r.scan(confighub.Filter{})
	if len(found) == 0 {
		t.Fatal("nothing found")
	}
	if runs != 0 || looks != 0 || exists(marker) {
		t.Fatalf("scan started a process: runner %d, lookPath %d, marker %v", runs, looks, exists(marker))
	}
}

// Of ~/.claude.json only /mcpServers is read: nothing else of it (a
// project's servers, an OAuth token) reaches a found.
func TestScanClaudeJSONOnlyMcpServers(t *testing.T) {
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n")
	enableTargets(t, r.e, "claude", "mcp/user")
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	r.put(".claude.json", `{"oauthAccount": {"accessToken": "`+tok+`"},
 "projects": {"/x": {"mcpServers": {"proj": {"type": "stdio", "command": "p", "args": [], "env": {}}}}},
 "mcpServers": {"gh": {"type": "stdio", "command": "gh-mcp", "args": [], "env": {}}},
 "numStartups": 3}`)
	_, found, skipped := r.scan(confighub.Filter{Tools: []string{"claude"}})
	var fromJSON []confighub.Found
	for _, f := range found {
		if f.Path == r.fh.path(".claude.json") {
			fromJSON = append(fromJSON, f)
		}
	}
	if len(fromJSON) != 1 || fromJSON[0].Name() != "claude:mcp.gh" || fromJSON[0].Key != "mcpServers.gh" {
		t.Fatalf("found from ~/.claude.json:\n%s", dumpFound(fromJSON))
	}
	if fromJSON[0].Bytes != nil {
		t.Fatal("a found of ~/.claude.json carries the file's bytes")
	}
	all := fmt.Sprintf("%+v %+v", found, skipped)
	for _, bad := range []string{tok, "proj", "numStartups", "oauthAccount"} {
		if strings.Contains(all, bad) {
			t.Errorf("scan result holds %q", bad)
		}
	}
	if f := fromJSON[0]; f.Verdict != confighub.VerdictExecutable {
		t.Fatalf("claude:mcp.gh: %s %s", f.Verdict, f.Detail)
	}
}

// Same id, different content in two tools: adopt needs --item tool:ref.
func TestAdoptConflictNeedsItemChoice(t *testing.T) {
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n")
	r.put(".codex/config.toml", "[mcp_servers.gh]\ncommand = \"gh-a\"\n")
	r.put(".gemini/config/mcp_config.json", `{"mcpServers": {"gh": {"command": "gh-b"}}}`)
	h, found, _ := r.scan(confighub.Filter{})
	for _, n := range []string{"codex:mcp.gh", "agy:mcp.gh"} {
		f := mustFound(t, found, n)
		if f.Verdict != confighub.VerdictConflict || !strings.Contains(f.Detail, "--item") {
			t.Fatalf("%s: %s %q", n, f.Verdict, f.Detail)
		}
	}
	hubBefore := readS(t, filepath.Join(userHub(r.e), "hub.toml"))
	_, err := confighub.Adopt(context.Background(), h, found, []confighub.Choice{{Ref: "mcp.gh", Approve: true}}, r.hs)
	if !errors.Is(err, confighub.ErrAdoptConflict) || !strings.Contains(err.Error(), "--item") {
		t.Fatalf("want conflict naming --item: %v", err)
	}
	if got := readS(t, filepath.Join(userHub(r.e), "hub.toml")); got != hubBefore {
		t.Fatalf("hub changed:\n%s", got)
	}
	if _, err := confighub.Adopt(context.Background(), h, found, []confighub.Choice{{Tool: "codex", Ref: "mcp.gh", Approve: true}}, r.hs); err != nil {
		t.Fatal(err)
	}
	h2, ps := confighub.Load(r.loadedEnv())
	if len(ps) != 0 {
		t.Fatal(problems(ps))
	}
	it, ok := find(h2, "mcp.gh")
	if !ok || !slices.Equal(it.Tools, []string{"codex"}) || it.Command != "gh-a" {
		t.Fatalf("mcp.gh: %+v", it)
	}
	if s := oneStep(t, r.plan(h2, confighub.Filter{}), "mcp.gh", "codex"); s.Rendering.State != confighub.StateInSync {
		t.Fatalf("codex: %s", s.Rendering.State)
	}
}

// An id the hub already has (even disabled) is a conflict; nothing is written.
func TestAdoptExistingHubIDConflict(t *testing.T) {
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n[mcp.fs]\ncommand = \"other\"\ntools = [\"codex\"]\n\n[rule.style]\ndisabled = true\n")
	r.put(".codex/config.toml", "[mcp_servers.fs]\ncommand = \"fs-mcp\"\n")
	r.put(".gemini/config/rules/style.md", "Use tabs.\n")
	h, found, _ := r.scan(confighub.Filter{})
	if f := mustFound(t, found, "codex:mcp.fs"); f.Verdict != confighub.VerdictConflict || !strings.Contains(f.Detail, "hub") {
		t.Fatalf("codex:mcp.fs: %s %q", f.Verdict, f.Detail)
	}
	hubBefore := readS(t, filepath.Join(userHub(r.e), "hub.toml"))
	for _, c := range []confighub.Choice{{Tool: "codex", Ref: "mcp.fs"}, {Tool: "agy", Ref: "rule.style"}} {
		_, err := confighub.Adopt(context.Background(), h, found, []confighub.Choice{c}, r.hs)
		if !errors.Is(err, confighub.ErrAdoptConflict) {
			t.Fatalf("%s: want conflict, got %v", c.Ref, err)
		}
	}
	if got := readS(t, filepath.Join(userHub(r.e), "hub.toml")); got != hubBefore {
		t.Fatalf("hub changed:\n%s", got)
	}
	if exists(filepath.Join(userHub(r.e), "rules", "style.md")) || len(r.events()) != 0 {
		t.Fatal("adopt wrote something")
	}
}

// A hand-written context file is adopted whole as <tool>-<scope>, owned as
// a file: no marker is ever added, a hub edit rewrites the whole file.
func TestAdoptHandWrittenContextWhole(t *testing.T) {
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n")
	md := r.put(".claude/CLAUDE.md", "# Mine\nline\n")
	h, found, _ := r.scan(confighub.Filter{Tools: []string{"claude"}})
	f := mustFound(t, found, "claude:context.claude-user")
	if f.Verdict != confighub.VerdictCanAdopt || f.Path != md || f.Key != "" {
		t.Fatalf("%+v", f)
	}
	if _, err := confighub.Adopt(context.Background(), h, found, []confighub.Choice{{Ref: "context.claude-user"}}, r.hs); err != nil {
		t.Fatal(err)
	}
	en, ok := r.inv().GetKey(md, "")
	if !ok || en.Class != inventory.HubAdopted || en.Policy != "user:context.claude-user@claude" {
		t.Fatalf("record %+v", en)
	}
	h2, _ := confighub.Load(r.loadedEnv())
	s := oneStep(t, r.plan(h2, confighub.Filter{}), "context.claude-user", "claude")
	if s.Rendering.Ownership != "file" || s.Rendering.State != confighub.StateInSync {
		t.Fatalf("%s %s", s.Rendering.Ownership, s.Rendering.State)
	}
	// The hub source is the file: an edit there rewrites the whole file.
	put(t, userHub(r.e), "context/claude-user.md", "# Mine\nline two\n")
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	if got := readS(t, md); got != "# Mine\nline two\n" {
		t.Fatalf("CLAUDE.md %q", got)
	}
	// Another section for that file is a conflict: the file is owned whole.
	put(t, userHub(r.e), "hub.toml", readS(t, filepath.Join(userHub(r.e), "hub.toml"))+"\n[context.base]\ntools = [\"claude\"]\n")
	put(t, userHub(r.e), "context/base.md", "Base\n")
	h3, ps := confighub.Load(r.loadedEnv())
	if len(ps) != 0 {
		t.Fatal(problems(ps))
	}
	p := r.plan(h3, confighub.Filter{})
	if s := oneStep(t, p, "context.base", "claude"); s.Rendering.State != confighub.StateConflict {
		t.Fatalf("context.base: %s\n%s", s.Rendering.State, dumpSteps(p))
	}
	if _, err := confighub.Apply(context.Background(), p, r.hs, &approver{yes: true}); err != nil && !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatal(err)
	}
	if got := readS(t, md); strings.Contains(got, confighub.BeginMarker) {
		t.Fatalf("a block was added to an adopted file:\n%s", got)
	}
}

// Review Focus 5: no symlink below a base is followed by the scan.
func TestScanSymlinkNotFollowed(t *testing.T) {
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n")
	outside := filepath.Join(r.fh.Root, "outside")
	put(t, outside, "rule.md", "outside rule\n")
	put(t, outside, "skill/SKILL.md", "---\nname: linked\ndescription: d\n---\noutside skill\n")
	put(t, outside, "CLAUDE.md", "outside context\n")
	r.put(".gemini/config/rules/real.md", "Real.\n")
	links := map[string]string{
		r.fh.path(".gemini/config/rules/evil.md"): filepath.Join(outside, "rule.md"),
		r.fh.path(".claude/skills/linked"):        filepath.Join(outside, "skill"),
		r.fh.path(".claude/CLAUDE.md"):            filepath.Join(outside, "CLAUDE.md"),
	}
	for l, target := range links {
		if err := os.MkdirAll(filepath.Dir(l), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, l); err != nil {
			t.Fatal(err)
		}
	}
	_, found, skipped := r.scan(confighub.Filter{})
	mustFound(t, found, "agy:rule.real")
	for _, n := range []string{"agy:rule.evil", "claude:skill.linked", "codex:skill.linked", "claude:context.claude-user"} {
		if f, ok := foundOf(found, n); ok {
			t.Errorf("symlink followed: %s %s", n, f.Verdict)
		}
	}
	if s := fmt.Sprintf("%+v", found); strings.Contains(s, "outside") {
		t.Fatalf("outside content read:\n%s", s)
	}
	for l := range links {
		ok := false
		for _, sk := range skipped {
			ok = ok || sk.Path == l && strings.Contains(sk.Reason, "symlink")
		}
		if !ok {
			t.Errorf("%s not listed as a skipped symlink: %+v", l, skipped)
		}
	}
}

func TestScanLimits(t *testing.T) {
	t.Run("2001 entries", func(t *testing.T) {
		r := newRig(t)
		put(t, userHub(r.e), "hub.toml", "version = 1\n")
		dir := r.fh.path(".gemini/config/rules")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := range 2001 {
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("r%04d.md", i)), []byte("x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		_, found, skipped := r.scan(confighub.Filter{Tools: []string{"agy"}})
		if len(found) > 2000 || len(found) < 1990 {
			t.Fatalf("%d found", len(found))
		}
		ok := false
		for _, sk := range skipped {
			ok = ok || strings.Contains(sk.Reason, "2000")
		}
		if !ok {
			t.Fatalf("the limit is not reported: %+v", skipped)
		}
	})
	t.Run("skill depth 5", func(t *testing.T) {
		r := newRig(t)
		put(t, userHub(r.e), "hub.toml", "version = 1\n")
		r.put(".claude/skills/deep/SKILL.md", "---\nname: deep\ndescription: d\n---\n")
		r.put(".claude/skills/deep/a/b/c/d/e.md", "too deep\n")
		r.put(".claude/skills/flat/SKILL.md", "---\nname: flat\ndescription: d\n---\n")
		r.put(".claude/skills/flat/a/b/c/ok.md", "fine\n")
		_, found, _ := r.scan(confighub.Filter{Tools: []string{"claude"}})
		if f := mustFound(t, found, "claude:skill.deep"); f.Verdict != confighub.VerdictUnsupported || !strings.Contains(f.Detail, "depth 4") {
			t.Fatalf("deep: %s %q", f.Verdict, f.Detail)
		}
		if f := mustFound(t, found, "claude:skill.flat"); f.Verdict != confighub.VerdictCanAdopt {
			t.Fatalf("flat: %s %q", f.Verdict, f.Detail)
		}
	})
}

// An edited block becomes the source: the hub file gets the text, the
// target is in sync, the tool file is untouched; undo puts the hub back.
func TestCaptureBackEditedBlock(t *testing.T) {
	r := newRig(t)
	r.hub("version = 1\n[context.base]\ntools = [\"claude\"]\n", map[string]string{"context/base.md": "Base v1\n"})
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	md := r.claudeMD()
	edited := strings.Replace(readS(t, md), "Base v1", "Base v2 by hand", 1)
	if err := os.WriteFile(md, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	h, _ := confighub.Load(r.loadedEnv())
	if s := oneStep(t, r.plan(h, confighub.Filter{}), "context.base", "claude"); s.Rendering.State != confighub.StateEdited {
		t.Fatalf("before capture: %s", s.Rendering.State)
	}
	before := stamps(t, r.fh.Home)
	res, err := confighub.CaptureBack(context.Background(), h, md, r.hs)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(userHub(r.e), "context", "base.md")
	if got := readS(t, src); got != "Base v2 by hand\n" {
		t.Fatalf("hub source %q", got)
	}
	if got := stamps(t, r.fh.Home); fmt.Sprint(got) != fmt.Sprint(before) {
		t.Fatal("capture back changed a tool file")
	}
	h2, _ := confighub.Load(r.loadedEnv())
	if s := oneStep(t, r.plan(h2, confighub.Filter{}), "context.base", "claude"); s.Rendering.State != confighub.StateInSync {
		t.Fatalf("after capture: %s", s.Rendering.State)
	}
	if _, err := r.hs.Undo(res.Event.ID); err != nil {
		t.Fatal(err)
	}
	if got := readS(t, src); got != "Base v1\n" {
		t.Fatalf("hub source after undo %q", got)
	}
	h3, _ := confighub.Load(r.loadedEnv())
	if s := oneStep(t, r.plan(h3, confighub.Filter{}), "context.base", "claude"); s.Rendering.State != confighub.StateEdited {
		t.Fatalf("after undo: %s", s.Rendering.State)
	}
}

// Codex rules folded into its AGENTS.md block map back to no one file.
func TestCaptureBackRefusedForFoldedRules(t *testing.T) {
	r := newRig(t)
	enableTargets(t, r.e, "codex", "context/user")
	r.hub("version = 1\n[context.base]\ntools = [\"codex\"]\n[rule.style]\ntools = [\"codex\"]\n",
		map[string]string{"context/base.md": "Base\n", "rules/style.md": "Style\n"})
	if _, err := r.apply(confighub.Filter{}, &approver{yes: true}); err != nil {
		t.Fatal(err)
	}
	agents := r.fh.path(".codex/AGENTS.md")
	if err := os.WriteFile(agents, []byte(strings.Replace(readS(t, agents), "Style", "Style by hand", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	h, _ := confighub.Load(r.loadedEnv())
	hubBefore := stamps(t, userHub(r.e))
	_, err := confighub.CaptureBack(context.Background(), h, agents, r.hs)
	if err == nil || !strings.Contains(err.Error(), "folded") {
		t.Fatalf("want refusal naming folded rules: %v", err)
	}
	if got := stamps(t, userHub(r.e)); fmt.Sprint(got) != fmt.Sprint(hubBefore) {
		t.Fatal("hub changed")
	}
}

// Task 12 rule: undoing an adopt never gives back an approval the user
// revoked meanwhile; the hub item and its record still go.
func TestAdoptUndoKeepsRevokedApproval(t *testing.T) {
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n")
	r.put(".codex/config.toml", "[mcp_servers.fs]\ncommand = \"fs-mcp\"\n")
	h, found, _ := r.scan(confighub.Filter{})
	res, err := confighub.Adopt(context.Background(), h, found, []confighub.Choice{{Tool: "codex", Ref: "mcp.fs", Approve: true}}, r.hs)
	if err != nil {
		t.Fatal(err)
	}
	if all, _ := confighub.NewTrustStore(r.e).All(); len(all) != 1 {
		t.Fatalf("approval not recorded: %v", all)
	}
	h2, _ := confighub.Load(r.loadedEnv())
	if _, err := confighub.UntrustItem(context.Background(), h2.Env, confighub.Ref{Kind: "mcp", ID: "fs"}, r.hs); err != nil {
		t.Fatal(err)
	}
	if _, err := r.hs.Undo(res.Event.ID); err != nil {
		t.Fatal(err)
	}
	if all, _ := confighub.NewTrustStore(r.e).All(); len(all) != 0 {
		t.Fatalf("undo gave back a revoked approval: %v", all)
	}
	if got := readS(t, filepath.Join(userHub(r.e), "hub.toml")); got != "version = 1\n" {
		t.Fatalf("hub.toml after undo:\n%s", got)
	}
	if len(r.inv().Entries) != 0 {
		t.Fatal("record left after undo")
	}
}

// An edited entry becomes the source: the item's table is rewritten in
// place (its tools kept), the record takes the present hash.
func TestCaptureBackEditedEntry(t *testing.T) {
	r := newRig(t)
	defer confighub.TrustEverything()()
	r.hub("version = 1\n# servers\n[mcp.fs]\ntools = [\"codex\"]\ncommand = \"fs-mcp\"\n", nil)
	if _, err := r.apply(confighub.Filter{}, nil); err != nil {
		t.Fatal(err)
	}
	cfg := r.fh.path(".codex/config.toml")
	edited := regexp.MustCompile(`(?m)^command = .*$`).ReplaceAllString(readS(t, cfg), "$0\nargs = [\"--ro\"]")
	if err := os.WriteFile(cfg, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	h, _ := confighub.Load(r.loadedEnv())
	if s := oneStep(t, r.plan(h, confighub.Filter{}), "mcp.fs", "codex"); s.Rendering.State != confighub.StateEdited {
		t.Fatalf("before: %s", s.Rendering.State)
	}
	toolBefore := readS(t, cfg)
	if _, err := confighub.CaptureBack(context.Background(), h, cfg, r.hs); err != nil {
		t.Fatal(err)
	}
	got := readS(t, filepath.Join(userHub(r.e), "hub.toml"))
	if !strings.Contains(got, "# servers\n") || !strings.Contains(got, "tools = ['codex']") || !strings.Contains(got, "--ro") {
		t.Fatalf("hub.toml:\n%s", got)
	}
	if readS(t, cfg) != toolBefore {
		t.Fatal("tool file changed")
	}
	h2, ps := confighub.Load(r.loadedEnv())
	if len(ps) != 0 {
		t.Fatal(problems(ps))
	}
	if s := oneStep(t, r.plan(h2, confighub.Filter{}), "mcp.fs", "codex"); s.Rendering.State != confighub.StateInSync {
		t.Fatalf("after: %s", s.Rendering.State)
	}
}

// Review fix 1: a whole-adopted file that is released is the item's
// content, unmanaged: apply never appends it a second time as a block.
func TestAdoptReleaseThenApplyKeepsFile(t *testing.T) {
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n")
	md := r.put(".claude/CLAUDE.md", "# Mine\nline\n")
	h, found, _ := r.scan(confighub.Filter{Tools: []string{"claude"}})
	if _, err := confighub.Adopt(context.Background(), h, found, []confighub.Choice{{Ref: "context.claude-user"}}, r.hs); err != nil {
		t.Fatal(err)
	}
	// Another section aimed at the file: its fix never recommends release.
	put(t, userHub(r.e), "hub.toml", readS(t, filepath.Join(userHub(r.e), "hub.toml"))+"\n[context.base]\ntools = [\"claude\"]\n")
	put(t, userHub(r.e), "context/base.md", "Base\n")
	h2, _ := confighub.Load(r.loadedEnv())
	p := r.plan(h2, confighub.Filter{})
	if s := oneStep(t, p, "context.base", "claude"); s.Rendering.State != confighub.StateConflict ||
		strings.Contains(s.Rendering.Fix, "release") || !strings.Contains(s.Rendering.Fix, "cairn config rm context.claude-user") {
		t.Fatalf("context.base: %s fix %q", s.Rendering.State, s.Rendering.Fix)
	}
	if _, err := confighub.Release(context.Background(), h2, confighub.Ref{Kind: "context", ID: "claude-user"}, r.hs); err != nil {
		t.Fatal(err)
	}
	before := stamps(t, r.fh.Home)
	h3, _ := confighub.Load(r.loadedEnv())
	p = r.plan(h3, confighub.Filter{})
	if s := oneStep(t, p, "context.claude-user", "claude"); s.Rendering.State != confighub.StateReleased || s.Action != confighub.ActionNone {
		t.Fatalf("released item: %s %s\n%s", s.Rendering.State, s.Action, dumpSteps(p))
	}
	if s := oneStep(t, p, "context.base", "claude"); s.Rendering.State != confighub.StateConflict || strings.Contains(s.Rendering.Fix, "release") {
		t.Fatalf("context.base after release: %s %q", s.Rendering.State, s.Rendering.Fix)
	}
	if _, err := confighub.Apply(context.Background(), p, r.hs, &approver{yes: true}); err != nil && !errors.Is(err, confighub.ErrUnchanged) {
		t.Fatal(err)
	}
	if got := stamps(t, r.fh.Home); fmt.Sprint(got) != fmt.Sprint(before) {
		t.Fatalf("apply after release changed the file:\n%s", readS(t, md))
	}
	// Once the hub item changes, it is an ordinary section again.
	put(t, userHub(r.e), "context/claude-user.md", "# Mine\nline two\n")
	h4, _ := confighub.Load(r.loadedEnv())
	if s := oneStep(t, r.plan(h4, confighub.Filter{}), "context.claude-user", "claude"); s.Rendering.State != confighub.StatePending {
		t.Fatalf("changed item: %s", s.Rendering.State)
	}
}

// Review fix 2: an adopted item that would not be in sync puts every hub
// write back and records nothing.
func TestAdoptRollbackWhenNotInSync(t *testing.T) {
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n# mine\n")
	r.put(".claude/CLAUDE.md", "# Mine\n")
	r.put(".gemini/config/rules/style.md", "Use tabs.\n")
	r.put(".codex/config.toml", "[mcp_servers.fs]\ncommand = \"fs-mcp\"\n")
	h, found, _ := r.scan(confighub.Filter{})
	defer confighub.SetAfterAdoptPlan(func(p *confighub.Plan) {
		for i := range p.Steps {
			if p.Steps[i].Item.Ref.String() == "rule.style" {
				p.Steps[i].ForceState(confighub.StatePending)
			}
		}
	})()
	hubBefore := stamps(t, userHub(r.e))
	_, err := confighub.Adopt(context.Background(), h, found, adoptable(found), r.hs)
	if err == nil || !strings.Contains(err.Error(), "not in sync") {
		t.Fatalf("want refusal: %v", err)
	}
	got := stamps(t, userHub(r.e))
	if len(got) != len(hubBefore) {
		t.Fatalf("hub files left behind: %v", got)
	}
	for p, st := range hubBefore {
		if got[p].data != st.data {
			t.Fatalf("%s not put back: %q", p, got[p].data)
		}
	}
	for _, d := range []string{"context", "rules"} {
		if exists(filepath.Join(userHub(r.e), d)) {
			t.Errorf("hub directory %s left behind", d)
		}
	}
	if exists(r.managed()) || exists(confighub.TrustFile(r.e)) || len(r.events()) != 0 {
		t.Fatal("records, approvals or an event were written")
	}
}

// Review fix 4: hub sources are private: directories 0700, files 0600.
func TestAdoptHubModes(t *testing.T) {
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n")
	r.put(".claude/CLAUDE.md", "# Mine\n")
	r.put(".claude/skills/walkthrough/SKILL.md", skillWalk)
	r.put(".claude/skills/walkthrough/ref/a.md", "A\n")
	h, found, _ := r.scan(confighub.Filter{Tools: []string{"claude"}})
	if _, err := confighub.Adopt(context.Background(), h, found, adoptable(found), r.hs); err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]os.FileMode{
		"context": 0o700, "context/claude-user.md": 0o600, "skills": 0o700, "skills/walkthrough/ref": 0o700,
		"skills/walkthrough/ref/a.md": 0o600, "skills/walkthrough/SKILL.md": 0o600,
	} {
		st, err := os.Stat(filepath.Join(userHub(r.e), rel))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != want {
			t.Errorf("%s: mode %o, want %o", rel, st.Mode().Perm(), want)
		}
	}
}

// Review fix 5: a native item (Claude's MCP server in ~/.claude.json) is
// recorded by its read-back key and in sync; no file changes.
func TestAdoptNativeMCP(t *testing.T) {
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n")
	enableTargets(t, r.e, "claude", "mcp/user")
	cj := r.put(".claude.json", `{"numStartups": 3, "mcpServers": {"gh": {"type": "stdio", "command": "gh-mcp", "args": ["stdio"], "env": {}}}}`)
	before := stamps(t, r.fh.Home)
	h, found, _ := r.scan(confighub.Filter{Tools: []string{"claude"}})
	if _, err := confighub.Adopt(context.Background(), h, found, []confighub.Choice{{Tool: "claude", Ref: "mcp.gh", Approve: true}}, r.hs); err != nil {
		t.Fatal(err)
	}
	en, ok := r.inv().GetKey(cj, "mcpServers.gh")
	if !ok || en.Class != inventory.HubAdopted || en.Policy != "user:mcp.gh@claude" {
		t.Fatalf("record %+v %v\n%+v", en, ok, r.inv().Entries)
	}
	h2, _ := confighub.Load(r.loadedEnv())
	s := oneStep(t, r.plan(h2, confighub.Filter{}), "mcp.gh", "claude")
	if s.Rendering.Ownership != "native" || s.Rendering.State != confighub.StateInSync || s.Rendering.Path != cj || s.Rendering.Key != "mcpServers.gh" {
		t.Fatalf("%+v", s.Rendering)
	}
	if got := stamps(t, r.fh.Home); fmt.Sprint(got) != fmt.Sprint(before) {
		t.Fatal("adopt changed a tool file")
	}
}

// Review fix 3: an MCP server whose env references need the exec wrapper
// says so and how to manage it by hand.
func TestScanEnvRefMCPDetail(t *testing.T) {
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n")
	r.put(".codex/config.toml", "[mcp_servers.fs]\ncommand = \"fs-mcp\"\nenv_vars = [\"FS_TOKEN\"]\n[mcp_servers.web]\nurl = \"https://mcp.example.com/mcp\"\nbearer_token_env_var = \"WEB_TOKEN\"\n")
	r.put(".gemini/config/mcp_config.json", `{"mcpServers": {"gh": {"command": "gh-mcp", "env": {"GH_TOKEN": "${GH_TOKEN}"}}}}`)
	_, found, _ := r.scan(confighub.Filter{})
	if f := mustFound(t, found, "codex:mcp.web"); f.Verdict != confighub.VerdictUnsupported || !f.NeedsWrapper() || !strings.Contains(f.Detail, "header") {
		t.Errorf("codex:mcp.web: %s %q", f.Verdict, f.Detail)
	}
	for _, n := range []string{"codex:mcp.fs", "agy:mcp.gh"} {
		f := mustFound(t, found, n)
		if f.Verdict != confighub.VerdictUnsupported || !f.NeedsWrapper() || !strings.Contains(f.Detail, "cairn config exec") ||
			!strings.Contains(f.Detail, "[mcp."+f.ID+"]") || !strings.Contains(f.Detail, "cairn config apply") {
			t.Errorf("%s: %s %q", n, f.Verdict, f.Detail)
		}
	}
}

// Review fix 6: an unadoptable Claude hook names the key that stops it.
func TestScanHookDetailNamesKey(t *testing.T) {
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n")
	r.put(".claude/settings.json", `{"hooks": {
 "Stop": [{"hooks": [{"type": "command", "command": "say done"}]}],
 "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "check", "timeout": 5}]}]}}`)
	_, found, _ := r.scan(confighub.Filter{Tools: []string{"claude"}})
	var stop, pre confighub.Found
	for _, f := range found {
		switch {
		case f.Kind == "hook" && strings.HasPrefix(f.ID, "stop-"):
			stop = f
		case f.Kind == "hook" && strings.HasPrefix(f.ID, "pretooluse-"):
			pre = f
		}
	}
	if stop.Verdict != confighub.VerdictUnsupported || !strings.Contains(stop.Detail, "matcher") {
		t.Errorf("stop: %s %q", stop.Verdict, stop.Detail)
	}
	if pre.Verdict != confighub.VerdictUnsupported || !strings.Contains(pre.Detail, "timeout") {
		t.Errorf("pretooluse: %s %q", pre.Verdict, pre.Detail)
	}
}

// Review fix 7: a hook's id comes from its content, so a reorder or an
// inserted hook never changes it.
func TestScanHookIDStableUnderReorder(t *testing.T) {
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n")
	a := `{"matcher": "", "hooks": [{"type": "command", "command": "notify-send a"}]}`
	b := `{"matcher": "", "hooks": [{"type": "command", "command": "notify-send b"}]}`
	ids := func(arr string) map[string]string {
		r.put(".claude/settings.json", `{"hooks": {"Notification": [`+arr+`]}}`)
		_, found, _ := r.scan(confighub.Filter{Tools: []string{"claude"}})
		out := map[string]string{}
		for _, f := range found {
			if f.Kind == "hook" {
				if !confighub.ValidID(f.ID) || !strings.HasPrefix(f.ID, "notification-") {
					t.Fatalf("id %q", f.ID)
				}
				out[f.Value.(map[string]any)["hooks"].([]any)[0].(map[string]any)["command"].(string)] = f.ID
			}
		}
		return out
	}
	one := ids(a + "," + b)
	two := ids(b + "," + a)
	if len(one) != 2 || fmt.Sprint(one) != fmt.Sprint(two) || one["notify-send a"] == one["notify-send b"] {
		t.Fatalf("ids differ by order: %v %v", one, two)
	}
}

// Review fix 10: a binary skill file holding a token is a literal secret.
func TestScanBinarySkillSecret(t *testing.T) {
	r := newRig(t)
	put(t, userHub(r.e), "hub.toml", "version = 1\n")
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	r.put(".claude/skills/bin/SKILL.md", "---\nname: bin\ndescription: d\n---\n")
	r.put(".claude/skills/bin/blob.dat", "\xff\xfe\x00"+tok+"\x00\xff")
	_, found, _ := r.scan(confighub.Filter{Tools: []string{"claude"}})
	if f := mustFound(t, found, "claude:skill.bin"); f.Verdict != confighub.VerdictSecret || strings.Contains(f.Detail, tok) {
		t.Fatalf("%s %q", f.Verdict, f.Detail)
	}
}
