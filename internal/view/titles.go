package view

import (
	"path/filepath"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// ConvTitles is the title and last activity of each conversation of cs
// whose transcript is found, cached under the cache dir (see index.Titles).
func ConvTitles(e Env, cs []conv.Conversation) map[string]index.TitleInfo {
	as, _, err := adapter.Load(e.Root, e.Dirs)
	if err != nil {
		return map[string]index.TitleInfo{}
	}
	t := index.Titles{File: filepath.Join(e.Dirs.Cache, "agents", "titles.json"), Root: e.Root, Home: e.Dirs.Home}
	return t.Lookup(as, cs)
}

// ConvLabel is how lists name conversation c: its name, else title (its
// first prompt, from ConvTitles), else its purpose, else the first line of
// its summary, else "<tool> conversation <id end>". It is one safe line.
func ConvLabel(c conv.Conversation, title string) string {
	summary, _, _ := strings.Cut(c.Summary, "\n")
	name := c.Name
	if IsAutoName(c) && title != "" {
		name = "" // the default <tool>-<id suffix> name yields to the real title
	}
	for _, s := range []string{name, title, c.Purpose, summary} {
		if s = strings.TrimSpace(ui.SafeLine(s)); s != "" {
			return s
		}
	}
	short := "" // an untitled one is told apart by its id's end
	if id := c.ID[max(0, len(c.ID)-6):]; id != "" {
		short = " " + strings.ToLower(id)
	}
	if c.Tool != "" {
		return ui.SafeLine(c.Tool) + " conversation" + short
	}
	return "conversation" + short
}

// IsAutoName reports whether c's name is the default cairn gives a new
// conversation: "<tool>-" and the last six characters of its id, lowercased.
func IsAutoName(c conv.Conversation) bool {
	return len(c.ID) >= 6 && c.Tool != "" && c.Name == c.Tool+"-"+strings.ToLower(c.ID[len(c.ID)-6:])
}

// Label is ConvLabel with the title d holds for c.
func (d TasksData) Label(c conv.Conversation) string { return ConvLabel(c, d.Titles[c.ID].Title) }

// LastActive is when c was last active: its transcript's time, else the
// record's.
func (d TasksData) LastActive(c conv.Conversation) time.Time {
	if ti, ok := d.Titles[c.ID]; ok && !ti.LastActive.IsZero() {
		return ti.LastActive
	}
	return c.LastActivityAt
}
