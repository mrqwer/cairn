package cli

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// Text edits of a project file for the project commands (window add, rm,
// rename, mv; dir add, rm; rename). As in agentsedit.go, a result is used
// only when it decodes to exactly the intended project; otherwise
// projectEdit re-renders the file and says so.

// setTopKey sets the top-level key (before the first table) to line, or
// removes it when line is "", keeping everything else as it is. A new key
// goes after the last top-level statement.
func setTopKey(data []byte, key, line string) []byte {
	re := regexp.MustCompile(`^\s*` + regexp.QuoteMeta(key) + `\s*=`)
	lines := strings.Split(string(data), "\n")
	header := len(lines)
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "[") {
			header = i
			break
		}
	}
	last := -1
	for i := 0; i < header; i++ {
		if re.MatchString(lines[i]) {
			if line == "" {
				lines = append(lines[:i], lines[i+1:]...)
			} else {
				_, val, _ := strings.Cut(lines[i], "=")
				lines[i] = line + trailingComment(val)
			}
			return []byte(strings.Join(lines, "\n"))
		}
		if t := strings.TrimSpace(lines[i]); t != "" && !strings.HasPrefix(t, "#") {
			last = i
		}
	}
	if line == "" {
		return data
	}
	lines = append(lines[:last+1], append([]string{line}, lines[last+1:]...)...)
	return []byte(strings.Join(lines, "\n"))
}

// tomlStrings renders a TOML array of strings on one line.
func tomlStrings(ss []string) string {
	q := make([]string, len(ss))
	for i, s := range ss {
		q[i] = strconv.Quote(s)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// windowChunks splits the file into its [[windows]] tables: each chunk is a
// window's lines with the comment lines right above its header; gaps[i] are
// the lines between chunk i and i+1; head and tail are before the first and
// after the last. ok is false for a layout windowsOf does not handle.
type windowChunks struct {
	head, tail []string
	chunks     [][]string
	gaps       [][]string
}

func splitWindows(data []byte) (windowChunks, bool) {
	lines := strings.Split(string(data), "\n")
	ws, ok := windowsOf(scanBlocks(lines))
	if !ok || len(ws) == 0 {
		return windowChunks{}, false
	}
	var c windowChunks
	prevEnd := 0
	for i, w := range ws {
		start := w.head.start
		for start > prevEnd && strings.HasPrefix(strings.TrimSpace(lines[start-1]), "#") {
			start--
		}
		if i == 0 {
			c.head = lines[:start]
		} else {
			c.gaps = append(c.gaps, lines[prevEnd:start])
		}
		c.chunks = append(c.chunks, lines[start:w.end()])
		prevEnd = w.end()
	}
	c.tail = lines[prevEnd:]
	return c, true
}

func (c windowChunks) join() string {
	out := append([]string(nil), c.head...)
	for i, ch := range c.chunks {
		if i > 0 {
			out = append(out, c.gaps[i-1]...)
		}
		out = append(out, ch...)
	}
	return strings.Join(append(out, c.tail...), "\n")
}

// moveWindowText moves window from to position to (0-based) in the file.
func moveWindowText(data []byte, want workspace.Project, from, to int) ([]byte, bool) {
	c, ok := splitWindows(data)
	if !ok || from >= len(c.chunks) || to >= len(c.chunks) {
		return nil, false
	}
	ch := c.chunks[from]
	c.chunks = append(c.chunks[:from:from], c.chunks[from+1:]...)
	c.chunks = append(c.chunks[:to:to], append([][]string{ch}, c.chunks[to:]...)...)
	return accept(c.join(), want)
}

// addWindowText inserts window at (0-based) of want, rendered as
// workspace.Marshal renders it.
func addWindowText(data []byte, want workspace.Project, at int) ([]byte, bool) {
	c, ok := splitWindows(data)
	if !ok || at > len(c.chunks) {
		return nil, false
	}
	body, ok := windowsText(want, want.Windows[at])
	if !ok {
		return nil, false
	}
	ch := strings.Split(strings.Trim(body, "\n"), "\n")
	c.chunks = append(c.chunks[:at:at], append([][]string{ch}, c.chunks[at:]...)...)
	gap := [][]string{{""}}
	if at == 0 {
		c.gaps = append(gap, c.gaps...)
	} else {
		c.gaps = append(c.gaps[:at-1:at-1], append(gap, c.gaps[at-1:]...)...)
	}
	return accept(c.join(), want)
}

// removeWindowText removes window wi and the gap before it (after it for
// the first window).
func removeWindowText(data []byte, want workspace.Project, wi int) ([]byte, bool) {
	c, ok := splitWindows(data)
	if !ok || wi >= len(c.chunks) || len(c.chunks) < 2 {
		return nil, false
	}
	c.chunks = append(c.chunks[:wi:wi], c.chunks[wi+1:]...)
	g := wi - 1
	if g < 0 {
		g = 0
	}
	c.gaps = append(c.gaps[:g:g], c.gaps[g+1:]...)
	return accept(c.join(), want)
}

// setWindowKeysText makes the key and name lines of window wi say what
// want's window says.
func setWindowKeysText(data []byte, want workspace.Project, wi int) ([]byte, bool) {
	text, ok := windowKeyLines(data, want.Windows[wi], wi)
	if !ok {
		return nil, false
	}
	return accept(string(text), want)
}

// windowKeyLines sets the key and name lines of window wi of data to w's:
// each replaced in place, or added after the header.
func windowKeyLines(data []byte, w workspace.Window, wi int) ([]byte, bool) {
	lines := strings.Split(string(data), "\n")
	ws, ok := windowsOf(scanBlocks(lines))
	if !ok || wi >= len(ws) {
		return nil, false
	}
	h := ws[wi].head
	vals := map[string]string{"key": w.Key, "name": w.Name}
	var add []string
	for _, k := range []string{"key", "name"} {
		if vals[k] == "" {
			continue
		}
		line, found := k+" = "+strconv.Quote(vals[k]), false
		for i := h.start + 1; i < h.end; i++ {
			if name, val, ok := strings.Cut(lines[i], "="); ok && strings.TrimSpace(name) == k {
				lines[i], found = line+trailingComment(val), true
			}
		}
		if !found {
			add = append(add, line)
		}
	}
	return []byte(strings.Join(insertLines(lines, h.start+1, add), "\n")), true
}

// trailingComment is the " # ..." after a basic string or a one-line
// array of them, kept when the value is replaced ("" when there is none or
// the value is another kind).
func trailingComment(val string) string {
	v := strings.TrimSpace(val)
	if strings.HasPrefix(v, "[") {
		if end := strings.LastIndex(v, "]"); end > 0 {
			if c := strings.TrimSpace(v[end+1:]); strings.HasPrefix(c, "#") && !strings.Contains(v[:end], "#") {
				return " " + c
			}
		}
		return ""
	}
	if !strings.HasPrefix(v, `"`) {
		return ""
	}
	for i := 1; i < len(v); i++ {
		switch v[i] {
		case '\\':
			i++
		case '"':
			if c := strings.TrimSpace(v[i+1:]); strings.HasPrefix(c, "#") {
				return " " + c
			}
			return ""
		}
	}
	return ""
}
