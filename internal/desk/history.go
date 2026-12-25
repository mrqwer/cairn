package desk

import (
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/index"
)

const (
	// codexGlob is where codex keeps transcripts inside its config folder,
	// as in internal/agents/adapter/builtin/codex.toml.
	codexGlob = "sessions/*/*/*/"
	// maxCodexScan bounds how many codex transcripts (newest first) a
	// listing reads the head of per account; maxHistory bounds the answer.
	maxCodexScan = 400
	maxHistory   = 50
	headLimit    = 128 << 10
)

// history lists past claude and codex conversations of a folder from the
// tools' own transcripts (read with the shared index parsers; titles are
// redacted with index.Title). Heads are cached by path, size and mtime.
type history struct {
	home  string
	state string // the desk's state dir, for the context cache
	mu    sync.Mutex
	seen  map[string]headInfo
	ai    map[string]aiTitle

	ctxMu    sync.Mutex // one reader of the context cache at a time
	adapters map[string]adapter.Adapter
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
// first, across the given accounts. Unreadable files are skipped; accounts
// that share their history (links) list a conversation once, under the first.
func (h *history) list(dir string, accounts []accountInfo) []Recent {
	ps := index.Parsers()
	var all []Recent
	for _, a := range accounts {
		var rs []Recent
		switch a.Tool {
		case "claude":
			files := globIn(claudeProject(a.Dir, dir), "*.jsonl")
			rs = h.scan("claude", ps["claude-jsonl@1"], files, dir, len(files))
		case "codex":
			rs = h.scan("codex", ps["codex-jsonl@1"], globIn(a.Dir, codexGlob+"*.jsonl"), dir, maxCodexScan)
		}
		for i := range rs {
			rs[i].Account = a.Dir
		}
		all = append(all, rs...)
	}
	slices.SortStableFunc(all, func(a, b Recent) int { return b.At.Compare(a.At) })
	type key struct{ tool, id string }
	seen := map[key]bool{}
	var out []Recent
	for _, r := range all {
		if k := (key{r.Tool, r.ID}); !seen[k] {
			seen[k] = true
			out = append(out, r)
		}
	}
	if len(out) > maxHistory {
		out = out[:maxHistory]
	}
	return out
}

// globIn is the files under dir matching pattern (slashes); dir itself is
// taken literally, unlike in filepath.Glob.
func globIn(dir, pattern string) []string {
	ms, _ := fs.Glob(os.DirFS(dir), pattern)
	for i, m := range ms {
		ms[i] = filepath.Join(dir, filepath.FromSlash(m))
	}
	return ms
}

// claudeProject is where claude keeps a folder's sessions in a config folder.
func claudeProject(account, dir string) string {
	return filepath.Join(account, "projects", claudeDirName(dir))
}

// findConversation is the transcript of conversation id in the config folder
// account, or "" (for claude: of the project folder dir, the only place it
// resumes from).
func findConversation(tool, account, id, dir string) string {
	if strings.ContainsFunc(id, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	}) {
		return ""
	}
	files := []string{filepath.Join(claudeProject(account, dir), id+".jsonl")}
	if tool == "codex" {
		files = globIn(account, codexGlob+"*-"+id+".jsonl")
	}
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && fi.Mode().IsRegular() {
			return f
		}
	}
	return ""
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
	found := make([]file, 0, len(files))
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && fi.Mode().IsRegular() {
			found = append(found, file{f, fi})
		}
	}
	slices.SortFunc(found, func(a, b file) int { return b.fi.ModTime().Compare(a.fi.ModTime()) })
	if len(found) > limit {
		found = found[:limit]
	}
	var out []Recent
	for _, f := range found {
		hi, ok := h.head(hp, f.path, f.fi)
		if ok && hi.id != "" && samePath(hi.cwd, dir) {
			out = append(out, Recent{ID: hi.id, Tool: tool, Title: hi.title, At: f.fi.ModTime().UTC(), path: f.path})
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
