package desk

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/index"
)

// The default logins' transcript locations, as in the builtin adapters
// (internal/agents/adapter/builtin/{claude,codex}.toml).
const (
	claudeGlob = ".claude/projects/*/*.jsonl"
	codexGlob  = ".codex/sessions/*/*/*/*.jsonl"
	// maxCodexScan bounds how many codex transcripts (newest first) a
	// listing reads the head of; maxHistory bounds the answer.
	maxCodexScan = 400
	maxHistory   = 50
	headLimit    = 128 << 10
)

// history lists past claude and codex conversations of a folder from the
// tools' own transcripts (read with the shared index parsers; titles are
// redacted with index.Title). Heads are cached by path, size and mtime.
type history struct {
	home string
	mu   sync.Mutex
	seen map[string]headInfo
}

type headInfo struct {
	size  int64
	mtime time.Time
	id    string
	cwd   string
	title string
}

type headParser interface {
	ParseHead(r io.Reader, limit int64) (index.Transcript, error)
}

// list returns the conversations whose working directory is dir, newest
// first. Unreadable files are skipped.
func (h *history) list(dir string) []Recent {
	if h.home == "" {
		return nil
	}
	ps := index.Parsers()
	var out []Recent
	// claude keeps a folder's sessions in one directory named after it.
	claudeDir := filepath.Join(h.home, ".claude", "projects", claudeDirName(dir))
	cl, _ := filepath.Glob(filepath.Join(claudeDir, "*.jsonl"))
	out = append(out, h.scan("claude", ps["claude-jsonl@1"], cl, dir, len(cl))...)
	cx, _ := filepath.Glob(filepath.Join(h.home, filepath.FromSlash(codexGlob)))
	out = append(out, h.scan("codex", ps["codex-jsonl@1"], cx, dir, maxCodexScan)...)
	slices.SortFunc(out, func(a, b Recent) int { return b.At.Compare(a.At) })
	if len(out) > maxHistory {
		out = out[:maxHistory]
	}
	return out
}

// claudeDirName is how claude names a folder's project directory: every
// character other than an ASCII letter or digit becomes "-".
func claudeDirName(dir string) string {
	return strings.Map(func(r rune) rune {
		if r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, dir)
}

func (h *history) scan(tool string, p index.Parser, files []string, dir string, limit int) []Recent {
	hp, ok := p.(headParser)
	if !ok {
		return nil
	}
	type file struct {
		path string
		fi   os.FileInfo
	}
	fs := make([]file, 0, len(files))
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && fi.Mode().IsRegular() {
			fs = append(fs, file{f, fi})
		}
	}
	slices.SortFunc(fs, func(a, b file) int { return b.fi.ModTime().Compare(a.fi.ModTime()) })
	if len(fs) > limit {
		fs = fs[:limit]
	}
	var out []Recent
	for _, f := range fs {
		hi, ok := h.head(hp, f.path, f.fi)
		if ok && hi.id != "" && samePath(hi.cwd, dir) {
			out = append(out, Recent{ID: hi.id, Tool: tool, Title: hi.title, At: f.fi.ModTime().UTC()})
		}
	}
	return out
}

func (h *history) head(hp headParser, path string, fi os.FileInfo) (headInfo, bool) {
	h.mu.Lock()
	c, ok := h.seen[path]
	h.mu.Unlock()
	if ok && c.size == fi.Size() && c.mtime.Equal(fi.ModTime()) {
		return c, true
	}
	f, err := os.Open(path)
	if err != nil {
		return headInfo{}, false
	}
	defer func() { _ = f.Close() }()
	tr, err := hp.ParseHead(f, headLimit)
	if err != nil {
		return headInfo{}, false
	}
	t := tr.FirstPrompt
	if t == "" {
		t = tr.Fallback
	}
	c = headInfo{size: fi.Size(), mtime: fi.ModTime(), id: tr.NativeID, cwd: tr.Cwd, title: index.Title(t, nil)}
	h.mu.Lock()
	if h.seen == nil {
		h.seen = map[string]headInfo{}
	}
	h.seen[path] = c
	h.mu.Unlock()
	return c, true
}

func samePath(a, b string) bool {
	if a == "" {
		return false
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}
