package view

import (
	"strings"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// Safe is a one-line string fit for the terminal and free of secrets.
func Safe(s string) string { return ui.SafeLine(index.Redact(ui.SafeLine(s))) }

// SafeAll is Safe of each of ss (nil stays nil).
func SafeAll(ss []string) []string {
	var out []string
	for _, s := range ss {
		out = append(out, Safe(s))
	}
	return out
}

// textLines is free text as the lines of a text view: redacted and made
// safe, trailing newlines dropped.
func textLines(s string) []string {
	s = strings.TrimRight(ui.SafeText(index.Redact(ui.SafeText(s))), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}
