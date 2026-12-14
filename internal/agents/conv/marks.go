package conv

import "slices"

// Markers are reserved tags the owner sets in triage (agents mark): open
// is unfinished work, important is kept forever. Neither is ever archived
// by agents clean.
const (
	MarkOpen      = "open"
	MarkImportant = "important"
)

// Glyphs of the markers in lists.
const (
	GlyphImportant = "◆"
	GlyphOpen      = "◇"
)

// Open reports the open marker.
func Open(c Conversation) bool { return slices.Contains(c.Tags, MarkOpen) }

// Important reports the important marker.
func Important(c Conversation) bool { return slices.Contains(c.Tags, MarkImportant) }

// Marked reports either marker.
func Marked(c Conversation) bool { return Open(c) || Important(c) }

// MarkGlyph is the marker column of c: ◆ important, ◇ open, both when
// both, "" when neither.
func MarkGlyph(c Conversation) string {
	g := ""
	if Important(c) {
		g += GlyphImportant
	}
	if Open(c) {
		g += GlyphOpen
	}
	return g
}
