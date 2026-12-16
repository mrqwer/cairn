package confighub_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
)

var update = flag.Bool("update", false, "rewrite testdata/golden from the current rendering")

// goldenHub declares one item of every kind that has an enabled target.
const goldenHub = `version = 1

[context.base]
tools = ["claude", "codex", "agy"]
order = 10

[context.intro]
tools = ["claude", "codex", "agy"]
order = 1

[rule.go-style]
tools = ["claude", "codex", "agy"]
paths = ["**/*.go"]

[mcp.files]
tools = ["claude", "codex", "agy"]
command = "files-mcp"
args = ["--root", "/srv/data"]
env = { LOG_LEVEL = "warn" }

[mcp.web]
tools = ["claude", "codex", "agy"]
url = "https://mcp.example.com/mcp"
headers = { X-Team = "core" }

[mcp.plain]
tools = ["claude", "codex", "agy"]
command = "plain-mcp"
args = ["--stdio"]

[mcp.site]
tools = ["claude", "codex", "agy"]
url = "https://site.example.com/mcp"

[skill.lint]
tools = ["claude", "codex", "agy"]

[hook.claude.notify]
event = "Notification"
command = ["notify-send", "it's done"]

[hook.agy.notify]
event = "AfterAgent"
matcher = ".*"
command = ["notify-send", "done"]

[setting.claude]
model = "opus"

[setting.agy]
theme = "dark"

[setting.codex]
model_reasoning_effort = "high"

[snippet.nvim.keys]
file = "snippets/keys.lua"
`

var goldenFiles = map[string]string{
	"context/base.md":         "\ufeff# Base\r\n\r\nUse tabs.\r\n",
	"context/intro.md":        "Intro line.\n\n\n",
	"rules/go-style.md":       "Run gofmt.\n",
	"skills/lint/SKILL.md":    "---\nname: lint\ndescription: Lint the code\n---\nRun the linter.\n",
	"skills/lint/scripts/run": "#!/bin/sh\nexec golangci-lint run\n",
	"snippets/keys.lua":       "vim.keymap.set('n', '<leader>x', ':x<CR>')\n",
}

func goldenPlan(t *testing.T) confighub.Plan {
	t.Helper()
	e, fh := newFakeHome(t)
	if err := os.MkdirAll(filepath.Join(e.XDG.Config, "nvim"), 0o755); err != nil {
		t.Fatal(err)
	}
	h := loadHubT(t, e, goldenHub, goldenFiles)
	addProject(t, &h, fh)
	projectCopies(&h, "context", "rule", "skill")
	return buildPlan(t, h, confighub.Filter{})
}

// renderGolden prints one desired rendering: block and file bytes as they
// are, entry values as indented canonical JSON, directories file by file.
func renderGolden(t *testing.T, d confighub.Desired) string {
	t.Helper()
	switch {
	case d.Dir != nil:
		var b strings.Builder
		names := make([]string, 0, len(d.Dir))
		for n := range d.Dir {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			b.WriteString("-- " + n + " --\n")
			b.Write(d.Dir[n])
		}
		return b.String()
	case d.Value != nil:
		c, err := confighub.CanonicalJSON(d.Value)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := json.Indent(&out, c, "", "  "); err != nil {
			t.Fatal(err)
		}
		return out.String() + "\n"
	}
	return string(d.Bytes)
}

func TestGoldenRenderings(t *testing.T) {
	p := goldenPlan(t)
	type entry struct{ head, body string }
	got := map[string][]entry{}
	reasons := map[string]string{}
	for _, sk := range p.Skipped {
		reasons[sk.Path] = sk.Reason
	}
	for _, s := range p.Steps {
		var body string
		switch {
		case s.Desired.Exists:
			body = renderGolden(t, s.Desired)
		case s.Rendering.State == confighub.StateUnsupported && s.Rendering.Path != "":
			// A target that exists but is disabled, or a shape without a
			// key for one of the item's fields: listed with its reason.
			why, ok := reasons[s.Rendering.Path]
			if !ok {
				why, ok = reasons[s.Rendering.Path+"#"+s.Rendering.Key]
			}
			if !ok {
				t.Fatalf("unsupported %s@%s without a skip reason", s.Item.Ref, s.Rendering.Tool)
			}
			if !strings.HasPrefix(why, "unsupported: ") {
				why = "unsupported: " + why
			}
			body = why + "\n"
		default:
			continue
		}
		r := s.Desired.Resolved
		head := "== " + r.Target.Scope + " " + r.Rel
		if r.Key != "" {
			head += "#" + r.Key
		}
		head += " =="
		name := s.Rendering.Tool + "/" + s.Item.Ref.Kind + ".txt"
		e := entry{head, body}
		dup := false
		for _, x := range got[name] {
			if x.head == e.head {
				if x.body != e.body {
					t.Errorf("%s: two renderings of %s differ", name, e.head)
				}
				dup = true
			}
		}
		if !dup {
			got[name] = append(got[name], e)
		}
	}
	for _, pr := range p.Problems {
		if !pr.Warn {
			t.Fatalf("problem: %s", pr)
		}
	}
	dir := filepath.Join("testdata", "golden")
	for name, es := range got {
		sort.Slice(es, func(i, j int) bool { return es[i].head < es[j].head })
		var b strings.Builder
		for _, e := range es {
			b.WriteString(e.head + "\n" + e.body)
		}
		path := filepath.Join(dir, name)
		if *update {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("%s: %v (got:\n%s)", name, err, b.String())
			continue
		}
		// Leading "# " lines are reviewer notes (implementation decisions
		// beyond the spec text), not rendered output.
		for bytes.HasPrefix(want, []byte("# ")) {
			want = want[bytes.IndexByte(want, '\n')+1:]
		}
		if string(want) != b.String() {
			t.Errorf("%s differs\n--- want\n%s\n--- got\n%s", name, want, b.String())
		}
	}
	// Every golden file is produced: no enabled target silently vanished.
	files, _ := filepath.Glob(filepath.Join(dir, "*", "*.txt"))
	for _, f := range files {
		rel, _ := filepath.Rel(dir, f)
		if _, ok := got[filepath.ToSlash(rel)]; !ok {
			t.Errorf("golden %s has no rendering", rel)
		}
	}
	want := []string{
		"agy/context.txt", "agy/hook.txt", "agy/mcp.txt", "agy/rule.txt", "agy/setting.txt", "agy/skill.txt",
		"claude/context.txt", "claude/hook.txt", "claude/mcp.txt", "claude/rule.txt", "claude/setting.txt", "claude/skill.txt",
		"codex/context.txt", "codex/mcp.txt", "codex/rule.txt", "codex/setting.txt", "codex/skill.txt", "nvim/snippet.txt",
	}
	var names []string
	for n := range got {
		names = append(names, n)
	}
	sort.Strings(names)
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Errorf("rendered tool/kind set\n got %v\nwant %v", names, want)
	}
}

func TestContextSectionsOrderedAndHeaded(t *testing.T) {
	e, _ := newFakeHome(t)
	h := loadHubT(t, e, `version = 1
[context.zeta]
tools = ["claude"]
order = 20
[context.beta]
tools = ["claude"]
order = 10
[context.alpha]
tools = ["claude"]
order = 10
`, map[string]string{
		"context/zeta.md":  "Z\n",
		"context/beta.md":  "B\r\n",
		"context/alpha.md": "A",
	})
	p := buildPlan(t, h, confighub.Filter{})
	want := "<!-- cairn:begin hub -->\n" +
		"<!-- cairn:section alpha -->\nA\n" +
		"<!-- cairn:section beta -->\nB\n" +
		"<!-- cairn:section zeta -->\nZ\n" +
		"<!-- cairn:end hub -->\n"
	for _, ref := range []string{"context.alpha", "context.beta", "context.zeta"} {
		s := oneStep(t, p, ref, "claude")
		if string(s.Desired.Bytes) != want {
			t.Fatalf("%s block:\n%q\nwant\n%q", ref, s.Desired.Bytes, want)
		}
		if s.Rendering.Ownership != "block" || s.Rendering.State != confighub.StatePending {
			t.Fatalf("%s: %+v", ref, s.Rendering)
		}
	}
}

func TestCodexBlockFoldsRules(t *testing.T) {
	e, _ := newFakeHome(t)
	enableTargets(t, e, "codex", "context/user")
	h := loadHubT(t, e, `version = 1
[context.base]
tools = ["codex"]
[rule.zz]
tools = ["codex"]
order = 1
[rule.go-style]
tools = ["codex"]
paths = ["**/*.go", "go.mod"]
order = 1
`, map[string]string{
		"context/base.md":   "Base\n",
		"rules/zz.md":       "Last rule.\n",
		"rules/go-style.md": "Run gofmt.\n",
	})
	p := buildPlan(t, h, confighub.Filter{})
	want := "<!-- cairn:begin hub -->\n" +
		"<!-- cairn:section base -->\nBase\n" +
		"<!-- cairn:section rule.go-style -->\nApplies to files matching: `**/*.go`, `go.mod`\n\nRun gofmt.\n" +
		"<!-- cairn:section rule.zz -->\nLast rule.\n" +
		"<!-- cairn:end hub -->\n"
	for _, ref := range []string{"context.base", "rule.zz", "rule.go-style"} {
		s := oneStep(t, p, ref, "codex")
		if string(s.Desired.Bytes) != want {
			t.Fatalf("%s:\n%s\nwant\n%s", ref, s.Desired.Bytes, want)
		}
		if s.Rendering.Path != filepath.Join(e.XDG.Home, ".codex", "AGENTS.md") || s.Rendering.Ownership != "block" {
			t.Fatalf("%s: %+v", ref, s.Rendering)
		}
	}
}

func TestSharedAgentsMDOneBlockUnion(t *testing.T) {
	e, fh := newFakeHome(t)
	enableTargets(t, e, "codex", "context/project")
	h := loadHubT(t, e, `version = 1
[context.for-codex]
tools = ["codex"]
[context.for-agy]
tools = ["agy"]
[context.both]
tools = ["codex", "agy"]
order = -1
`, map[string]string{
		"context/for-codex.md": "C\n",
		"context/for-agy.md":   "G\n",
		"context/both.md":      "B\n",
	})
	repo := addProject(t, &h, fh)
	for i := range h.Items {
		h.Items[i].Scope = "project:p1"
	}
	p := buildPlan(t, h, confighub.Filter{})
	want := "<!-- cairn:begin hub -->\n" +
		"<!-- cairn:section both -->\nB\n" +
		"<!-- cairn:section for-agy -->\nG\n" +
		"<!-- cairn:section for-codex -->\nC\n" +
		"<!-- cairn:end hub -->\n"
	agents := filepath.Join(repo, "AGENTS.md")
	var tools []string
	for _, s := range p.Steps {
		if s.Desired.Resolved.Abs != agents {
			t.Fatalf("unexpected target %s\n%s", s.Desired.Resolved.Abs, dumpSteps(p))
		}
		if string(s.Desired.Bytes) != want {
			t.Fatalf("%s@%s block:\n%s", s.Item.Ref, s.Rendering.Tool, s.Desired.Bytes)
		}
		tools = append(tools, s.Item.Ref.String()+"@"+s.Rendering.Tool)
	}
	sort.Strings(tools)
	if got := strings.Join(tools, " "); got != "context.both@agy context.both@codex context.for-agy@agy context.for-codex@codex" {
		t.Fatalf("renderings: %s", got)
	}
}

func TestNormalizeHashIgnoresBOMAndCRLF(t *testing.T) {
	if got := string(confighub.Normalize([]byte("\ufeffa\r\nb\r\nc"))); got != "a\nb\nc" {
		t.Fatalf("normalize: %q", got)
	}
	if got := string(confighub.Normalize([]byte("a\rb\r\n"))); got != "a\rb\n" {
		t.Fatalf("lone CR must stay: %q", got)
	}
	lf := confighub.ContentHash([]byte("x\ny\n"))
	if confighub.ContentHash([]byte("\ufeffx\r\ny\r\n")) != lf {
		t.Fatal("BOM and CRLF change the hash")
	}
	if confighub.ContentHash([]byte("x\ry\n")) == lf || confighub.ContentHash([]byte("x\ny")) == lf {
		t.Fatal("different content, same hash")
	}
	if len(lf) != 64 {
		t.Fatalf("hash %q", lf)
	}

	c, err := confighub.CanonicalJSON(map[string]any{"b": int64(1), "a": []string{"x"}, "c": map[string]any{"z": true, "y": nil}})
	if err != nil || string(c) != `{"a":["x"],"b":1,"c":{"y":null,"z":true}}` {
		t.Fatalf("canonical: %s %v", c, err)
	}
	// A value parsed from JSON and the same value from TOML hash alike.
	var parsed any
	dec := json.NewDecoder(strings.NewReader(`{"c": {"z": true, "y": null}, "b": 1.0, "a": ["x"], "u": "<&>"}`))
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		t.Fatal(err)
	}
	fromTOML := map[string]any{"a": []any{"x"}, "b": int64(1), "c": map[string]any{"y": nil, "z": true}, "u": "<&>"}
	if confighub.ValueHash(parsed) != confighub.ValueHash(fromTOML) {
		a, _ := confighub.CanonicalJSON(parsed)
		b, _ := confighub.CanonicalJSON(fromTOML)
		t.Fatalf("value hash differs:\n%s\n%s", a, b)
	}
	if confighub.ValueHash("a") == confighub.ValueHash("b") {
		t.Fatal("value hash")
	}
}
