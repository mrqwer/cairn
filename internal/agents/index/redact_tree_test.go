package index_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"github.com/mrqwer/cairn/v4/internal/agents/index/internal/redactv5"
)

// newlyMasked is the lines of text that the current rules change and v5
// kept, as "line: text"; nil when the line counts differ (a key block).
func newlyMasked(text string) []string {
	raw := strings.Split(text, "\n")
	old, cur := strings.Split(redactv5.Redact(text), "\n"), strings.Split(index.Redact(text), "\n")
	if len(old) != len(raw) || len(cur) != len(raw) {
		return nil
	}
	var out []string
	for i := range raw {
		if old[i] == raw[i] && cur[i] != raw[i] {
			out = append(out, raw[i])
		}
	}
	return out
}

// TestRedactOwnTreeFalsePositives runs cairn's own source tree (code,
// docs, config; not tests, which hold secrets on purpose) through v5 and
// the current rules: what the current rules mask and v5 kept are new false
// positives, and only a few are allowed, each listed here with its reason.
func TestRedactOwnTreeFalsePositives(t *testing.T) {
	if testing.Short() {
		t.Skip("reads the source tree")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Skip("module root not found")
	}
	exts := map[string]bool{".go": true, ".md": true, ".toml": true, ".yaml": true, ".yml": true, ".json": true,
		".sh": true, ".lua": true, ".js": true, ".css": true, ".html": true, ".txt": true}
	total, files := 0, 0
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if path != root && (strings.HasPrefix(name, ".") || name == "testdata" || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if !exts[filepath.Ext(name)] || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil || len(b) > 4<<20 {
			return nil
		}
		files++
		for _, l := range newlyMasked(string(b)) {
			rel, _ := filepath.Rel(root, path)
			total++
			t.Logf("%s: %q", rel, l)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d files, %d newly masked lines", files, total)
	if total > ownTreeAllowed {
		t.Errorf("%d lines newly masked against v5 (allowed %d): see the log", total, ownTreeAllowed)
	}
}

// ownTreeAllowed is the number of newly masked lines accepted in cairn's
// tree; each is justified in the redactor-v6 report.
const ownTreeAllowed = 5
