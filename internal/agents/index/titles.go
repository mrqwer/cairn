package index

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/mrqwer/cairn/internal/agents"
	"github.com/mrqwer/cairn/internal/agents/adapter"
	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/fsx"
	"github.com/mrqwer/cairn/internal/ui"
)

// TitleMax is the most characters of a conversation title.
const TitleMax = 60

// Title is the title made of a first prompt: redacted, one line, at most
// TitleMax characters.
func Title(prompt string) string { return ui.Truncate(ui.SafeLine(Redact(prompt)), TitleMax) }

// TitleInfo is what a conversation's transcript says about it: its title
// (the first user prompt), the transcript's modification time and whether
// the transcript holds no user prompt at all.
type TitleInfo struct {
	Title      string
	LastActive time.Time
	NoPrompt   bool
}

// Titles derives TitleInfo from transcripts and caches it in File (a
// JSON object by conversation id), so a list of hundreds of conversations
// costs a stat each: a found title is never read again, a transcript
// without a prompt only when its size or time changed. The cache is a
// hint: unreadable, it is rebuilt.
type Titles struct {
	File string
	Root fsx.Root
	Home string
}

type titleEntry struct {
	Native   string    `json:"native"`
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	MTime    time.Time `json:"mtime"`
	Title    string    `json:"title,omitempty"`
	NoPrompt bool      `json:"no_prompt,omitempty"`
}

// Lookup returns the TitleInfo of each conversation of cs whose transcript
// is found (its transcript_ref, else its tool's history.locator).
func (t Titles) Lookup(as []adapter.Adapter, cs []conv.Conversation) map[string]TitleInfo {
	cache := map[string]titleEntry{}
	if b, err := os.ReadFile(t.Root.Path(t.File)); err == nil {
		_ = json.Unmarshal(b, &cache)
	}
	byName := map[string]adapter.Adapter{}
	for _, a := range as {
		byName[a.Name] = a
	}
	parsers := Parsers()
	out := map[string]TitleInfo{}
	dirty := false
	for _, c := range cs {
		a, ok := byName[c.Tool]
		if !ok {
			continue
		}
		ent, cached := cache[c.ID]
		if cached && ent.Native != c.NativeID {
			cached = false
		}
		path := c.TranscriptRef
		if path == "" && cached {
			path = ent.Path
		}
		var fi os.FileInfo
		if path != "" {
			fi, _ = os.Stat(path)
		}
		if fi == nil && c.NativeID != "" {
			if ms, err := agents.TranscriptPaths(t.Root, t.Home, a, c.NativeID); err == nil && len(ms) == 1 {
				path = ms[0]
				fi, _ = os.Stat(path)
			}
		}
		if fi == nil || !fi.Mode().IsRegular() {
			continue
		}
		fresh := cached && ent.Path == path && (ent.Title != "" || ent.Size == fi.Size() && ent.MTime.Equal(fi.ModTime()))
		if !fresh {
			ent = titleEntry{Native: c.NativeID, Path: path, Size: fi.Size(), MTime: fi.ModTime()}
			if p, err := ParserFor(parsers, a.History.Parser); err == nil {
				if tr, _, err := readHead(p, path); err == nil {
					ent.Title = Title(tr.FirstPrompt)
				}
			}
			ent.NoPrompt = ent.Title == ""
			cache[c.ID], dirty = ent, true
		}
		out[c.ID] = TitleInfo{Title: ent.Title, LastActive: fi.ModTime().UTC(), NoPrompt: ent.NoPrompt}
	}
	if dirty {
		if b, err := json.Marshal(cache); err == nil {
			_ = t.Root.MkdirAll(filepath.Dir(t.File), 0o700)
			_ = t.Root.WriteAtomic(t.File, b, 0o600)
		}
	}
	return out
}
