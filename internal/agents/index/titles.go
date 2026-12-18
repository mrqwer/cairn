package index

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents"
	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/ui"
)

// TitleMax is the most characters of a conversation title.
const TitleMax = 60

// Title is the title made of a first prompt: redacted (also the values of
// the adapter's history.secret_fields), one line, at most TitleMax
// characters.
func Title(prompt string, secretFields []string) string {
	return ui.Truncate(ui.SafeLine(RedactFields(prompt, secretFields)), TitleMax)
}

// missRecheck is how long a conversation whose transcript was not found
// is not looked for again (unless its record shows newer activity).
const missRecheck = time.Hour

// TitleInfo is what a conversation's transcript says about it: its title
// (the first user prompt), the transcript's modification time and whether
// the transcript holds no user prompt at all.
type TitleInfo struct {
	Title      string
	LastActive time.Time
	NoPrompt   bool
	// Path is the transcript's path (context health reads it).
	Path string
}

// Titles derives TitleInfo from transcripts and caches it in File (a
// JSON object by conversation id), so a list of hundreds of conversations
// costs a stat each: a found title is never read again, a transcript
// without a prompt only when its size or time changed, and a missing
// transcript is looked for again only after missRecheck or new activity
// in the record. A transcript that fails to read is not cached. The cache
// is a hint: unreadable, it is rebuilt. Now is the clock (nil: time.Now).
type Titles struct {
	File string
	Root fsx.Root
	Home string
	Now  func() time.Time
}

type titleEntry struct {
	Native   string    `json:"native"`
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	MTime    time.Time `json:"mtime"`
	Title    string    `json:"title,omitempty"`
	NoPrompt bool      `json:"no_prompt,omitempty"`
	// Missing: no transcript was found at Checked.
	Missing bool      `json:"missing,omitempty"`
	Checked time.Time `json:"checked,omitzero"`
	// V is the rule the title was derived by: an entry of an older rule
	// is derived again.
	V int `json:"v,omitempty"`
}

// titleRule is the current V: 1 skips compaction summaries and pasted
// or artifact wrappers (agents.RealPrompt); 2 keeps such a conversation
// non-empty and titles it from its summary.
const titleRule = 2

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
	now := time.Now()
	if t.Now != nil {
		now = t.Now()
	}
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
		if cached && ent.Missing && now.Sub(ent.Checked) < missRecheck && !c.LastActivityAt.After(ent.Checked) {
			continue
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
			if c.NativeID != "" {
				cache[c.ID], dirty = titleEntry{Native: c.NativeID, Missing: true, Checked: now}, true
			}
			continue
		}
		fresh := cached && !ent.Missing && ent.V == titleRule && ent.Path == path && (ent.Title != "" || ent.Size == fi.Size() && ent.MTime.Equal(fi.ModTime()))
		if !fresh {
			ent = titleEntry{Native: c.NativeID, Path: path, Size: fi.Size(), MTime: fi.ModTime(), V: titleRule}
			p, err := ParserFor(parsers, a.History.Parser)
			var tr Transcript
			if err == nil {
				tr, _, err = readHead(p, path)
			}
			if err != nil && !errors.Is(err, ErrNoTranscript) {
				// Unreadable (a symlink, no permission, an unknown parser):
				// not "no prompt", and read again next time. A file without
				// one transcript line has no prompt.
				out[c.ID] = TitleInfo{LastActive: fi.ModTime().UTC(), Path: path}
				continue
			}
			first := tr.FirstPrompt
			if first == "" {
				first = tr.Fallback
			}
			ent.Title = Title(first, a.History.SecretFields)
			// A compacted or pasted-only conversation has no title of its
			// own but is not empty.
			ent.NoPrompt = ent.Title == "" && !tr.HasUser
			cache[c.ID], dirty = ent, true
		}
		out[c.ID] = TitleInfo{Title: ent.Title, LastActive: fi.ModTime().UTC(), NoPrompt: ent.NoPrompt, Path: path}
	}
	if dirty {
		if b, err := json.Marshal(cache); err == nil {
			_ = t.Root.MkdirAll(filepath.Dir(t.File), 0o700)
			_ = t.Root.WriteAtomic(t.File, b, 0o600)
		}
	}
	return out
}
