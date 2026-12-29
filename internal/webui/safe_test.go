package webui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestSafeJS runs js/safe.js in node: clean drops bidi, invisible and
// control characters (not tab and newline), shown spells them as \uXXXX,
// command finds a tool call's raw command. Without node it skips.
func TestSafeJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	src, err := FS.ReadFile("static/js/safe.js")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "safe.mjs"), src, 0o600); err != nil {
		t.Fatal(err)
	}
	script := `import { clean, shown, command } from './safe.mjs';
const assert = (c, m) => { if (!c) { console.error('FAIL', m); process.exit(1); } };
const evil = 'rm -rf /tmp/x \u202e\u2066gnp.\u2069\u200b\ufeff\u0007\u009b\r# ok\tz\n';
const c = clean(evil);
assert(!/[\u202a-\u202e\u2066-\u2069\u200b\u200e\u200f\ufeff\u0007\u009b\r]/.test(c), 'clean left: ' + JSON.stringify(c));
assert(c.includes('\t') && c.includes('\n'), 'clean dropped tab/newline');
const s = shown(evil);
for (const esc of ['\\u202e', '\\u2066', '\\u2069', '\\u200b', '\\ufeff', '\\u0007', '\\u009b', '\\u000d']) assert(s.includes(esc), 'shown lacks ' + esc + ': ' + s);
assert(clean(s) === s, 'shown output still has hidden characters');
const joined = '\u{1F468}\u200d\u{1F469}\u200d\u{1F467} \u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645';
assert(clean(joined) === joined, 'clean broke ZWJ/ZWNJ: ' + JSON.stringify(clean(joined)));
assert(shown(joined) === joined, 'shown spelled out ZWJ/ZWNJ');
assert(clean('a\u200bb\u200ec\u200fd') === 'abcd', 'clean kept ZWSP/LRM/RLM');
assert(command({ command: 'ls' }) === 'ls', 'string command');
assert(command({ command: ['git', 'status'] }) === 'git status', 'array command');
assert(command({ file_path: 'x' }) === null && command(null) === null, 'no command');
`
	f := filepath.Join(dir, "run.mjs")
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
