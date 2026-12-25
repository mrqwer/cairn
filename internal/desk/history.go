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

// Under an account's folder (~/.claude, ~/.codex or a cairn account's),
// claude keeps a folder's transcripts in projects/<name>/ and codex all of
// them in sessions/<y>/<m>/<d>/ (internal/agents/adapter/builtin).
const (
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

// histBase is one account's folder of a tool, where its transcripts are.
type histBase struct{ tool, account, dir string }

// list returns the conversations whose working directory is dir, newest
// first, from the folders of bases (main first: a transcript two accounts
// share is listed once, under the first). Unreadable files are skipped.
func (h *history) list(dir string, bases []histBase) []Recent {
	ps := index.Parsers()
	var out []Recent
	seen := map[string]bool{}
	for _, b := range bases {
		var rs []Recent
		switch b.tool {
		case "claude":
			// claude keeps a folder's sessions in one directory named after it.
			cl, _ := filepath.Glob(filepath.Join(b.dir, "projects", claudeDirName(dir), "*.jsonl"))
			rs = h.scan("claude", ps["claude-jsonl@1"], cl, dir, len(cl))
		case "codex":
			cx, _ := filepath.Glob(filepath.Join(b.dir, "sessions", "*", "*", "*", "*.jsonl"))
			rs = h.scan("codex", ps["codex-jsonl@1"], cx, dir, maxCodexScan)
		}
		for _, r := range rs {
			if k := r.Tool + "\x00" + r.ID; !seen[k] {
				seen[k] = true
				r.Account = b.account
				out = append(out, r)
			}
		}
	}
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
			out = append(out, Recent{ID: hi.id, Tool: tool, Title: hi.title, At: f.fi.ModTime().UTC(), Path: f.path})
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
