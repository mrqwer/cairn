package desk

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestDeskJSTextSafety runs desk.js's text-safety block in node: chat text
// loses bidi/invisible/control characters, commands and tool input show
// them as \uXXXX, and approval cards and tool calls go through toolBody
// (raw command in its own block). Without node the run part skips.
func TestDeskJSTextSafety(t *testing.T) {
	b, err := staticFS.ReadFile("static/desk.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	for _, want := range []string{"h('pre', { class: 'cmd' }, shown(c))", "toolBody(e.input), btns)", "toolBody(e.input))); break;",
		"document.createTextNode(clean(k))"} {
		if !strings.Contains(js, want) {
			t.Errorf("desk.js lacks %q", want)
		}
	}
	if strings.Contains(js, "h('pre', {}, json(") {
		t.Error("desk.js still shows raw JSON without shown()")
	}
	_, rest, ok1 := strings.Cut(js, "// BEGIN text-safety")
	block, _, ok2 := strings.Cut(rest, "// END text-safety")
	if !ok1 || !ok2 {
		t.Fatal("desk.js: no text-safety block")
	}
	_, block, _ = strings.Cut(block, "\n") // rest of the BEGIN line
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := "'use strict';\n" + block + `
const assert = (c, m) => { if (!c) { console.error('FAIL', m); process.exit(1); } };
const evil = 'rm -rf /tmp/x \u202e\u2066gnp.\u2069\u200b\ufeff\u0007\u009b\r# ok\tz\n';
const c = clean(evil);
assert(!/[\u202a-\u202e\u2066-\u2069\u200b-\u200f\ufeff\u0007\u009b\r]/.test(c), 'clean left: ' + JSON.stringify(c));
assert(c.includes('\t') && c.includes('\n'), 'clean dropped tab/newline');
const s = shown(evil);
for (const esc of ['\\u202e', '\\u2066', '\\u2069', '\\u200b', '\\ufeff', '\\u0007', '\\u009b', '\\u000d']) assert(s.includes(esc), 'shown lacks ' + esc + ': ' + s);
assert(clean(s) === s, 'shown output still has hidden characters');
assert(command({ command: 'ls' }) === 'ls', 'string command');
assert(command({ command: ['git', 'status'] }) === 'git status', 'array command');
assert(command({ file_path: 'x' }) === null && command(null) === null, 'no command');
`
	f := filepath.Join(t.TempDir(), "safety.js")
	if err := os.WriteFile(f, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, f)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
