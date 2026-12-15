package config

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// EditKeyText sets the dotted key to the TOML literal lit in text (the
// content of a cairn.toml), or removes it when lit is "". Every other line,
// comment and blank stays as it is: a value is replaced in place (its
// trailing comment kept), a new key goes at the end of its table, a new
// table at the end of the file. The result is checked: it must parse and
// differ from text in key alone; otherwise (the key written in a form this
// edit does not know, such as an inline table) it is an error and nothing
// should be written.
func EditKeyText(text, key, lit string) (string, error) {
	before, err := parseFlat(text)
	if err != nil {
		return "", fmt.Errorf("does not parse: %w", err)
	}
	want := make(map[string]any, len(before)+1)
	for k, v := range before {
		want[k] = v
	}
	if lit == "" {
		delete(want, key)
	} else {
		v, err := parseFlat("v = " + lit)
		if err != nil {
			return "", fmt.Errorf("value %s: %w", lit, err)
		}
		want[key] = v["v"]
	}
	out := editLines(text, key, lit)
	after, err := parseFlat(out)
	if err != nil || !reflect.DeepEqual(after, want) {
		return "", fmt.Errorf("cannot change %s in place (is it written another way, such as an inline table?); edit the file by hand", key)
	}
	return out, nil
}

func parseFlat(text string) (map[string]any, error) {
	var m map[string]any
	if err := toml.Unmarshal([]byte(text), &m); err != nil {
		return nil, err
	}
	return flatten("", m, nil), nil
}

var bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// normKey is a written key (a table header's name or the left side of a
// key/value line) in the dotted form of the schema: parts trimmed and
// unquoted.
func normKey(s string) string {
	parts := strings.Split(s, ".")
	for i, p := range parts {
		parts[i] = strings.Trim(strings.TrimSpace(p), `"'`)
	}
	return strings.Join(parts, ".")
}

// header is the table a header line opens ("" and false when l is none);
// an array of tables is reported as arr.
func header(l string) (name string, arr, ok bool) {
	t := strings.TrimSpace(l)
	if !strings.HasPrefix(t, "[") {
		return "", false, false
	}
	if strings.HasPrefix(t, "[[") {
		end := strings.Index(t, "]]")
		if end < 0 {
			return "", false, false
		}
		return normKey(t[2:end]), true, true
	}
	end := strings.Index(t, "]")
	if end < 0 {
		return "", false, false
	}
	return normKey(t[1:end]), false, true
}

// valueEnd scans a TOML value starting at lines[i][col:] and returns where
// it ends (line, column just after it). Strings (basic, literal and
// multi-line) and nested arrays and inline tables are followed across
// lines; what is left on the end line is whitespace and a comment.
func valueEnd(lines []string, i, col int) (int, int) {
	depth := 0
	for ; i < len(lines); i, col = i+1, 0 {
		l := lines[i]
		for col < len(l) {
			c := l[col]
			switch {
			case strings.HasPrefix(l[col:], `"""`) || strings.HasPrefix(l[col:], `'''`):
				q := l[col : col+3]
				col += 3
				for {
					if j := strings.Index(l[col:], q); j >= 0 && (q == `'''` || !escaped(l, col+j)) {
						col += j + 3
						break
					}
					if i+1 >= len(lines) {
						return i, len(l)
					}
					i, l, col = i+1, lines[i+1], 0
				}
			case c == '"' || c == '\'':
				col++
				for col < len(l) && (l[col] != c || (c == '"' && escaped(l, col))) {
					col++
				}
				col++
			case c == '[' || c == '{':
				depth++
				col++
			case c == ']' || c == '}':
				depth--
				col++
			case c == '#' || c == '\n' || c == '\r':
				if depth == 0 {
					return i, col
				}
				col = len(l)
				continue
			case depth == 0 && (c == ' ' || c == '\t'):
				// A scalar ends at blank space outside brackets.
				return i, col
			default:
				col++
			}
			if depth == 0 && (c == ']' || c == '}' || c == '"' || c == '\'') {
				return i, min(col, len(l))
			}
		}
		if depth == 0 {
			return i, len(strings.TrimRight(l, "\r\n"))
		}
	}
	return len(lines) - 1, len(lines[len(lines)-1])
}

// escaped reports whether l[j] follows an odd run of backslashes.
func escaped(l string, j int) bool {
	n := 0
	for k := j - 1; k >= 0 && l[k] == '\\'; k-- {
		n++
	}
	return n%2 == 1
}

func editLines(text, key, lit string) string {
	lines := strings.SplitAfter(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	table, leaf := "", key
	if i := strings.LastIndex(key, "."); i >= 0 {
		table, leaf = key[:i], key[i+1:]
	}
	if !bareKey.MatchString(leaf) {
		leaf = fmt.Sprintf("%q", leaf)
	}
	cur, inArr := "", false
	head, firstHead, end := -1, -1, len(lines)
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if name, arr, ok := header(l); ok {
			if firstHead < 0 {
				firstHead = i
			}
			if head >= 0 && end == len(lines) && !inArr && cur == table {
				end = i
			}
			cur, inArr = name, arr
			if !arr && name == table {
				head, end = i, len(lines)
			}
			continue
		}
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		lhs, _, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		eq := len(lhs) + 1
		vstart := eq + len(l[eq:]) - len(strings.TrimLeft(l[eq:], " \t"))
		ei, ec := valueEnd(lines, i, vstart)
		full := normKey(lhs)
		if cur != "" {
			full = cur + "." + full
		}
		if inArr || full != key {
			i = ei
			continue
		}
		rest := lines[ei][ec:]
		if !strings.HasSuffix(rest, "\n") {
			rest += "\n"
		}
		if lit == "" {
			return strings.Join(append(lines[:i:i], lines[ei+1:]...), "")
		}
		repl := strings.TrimRight(lhs, " \t") + " = " + lit + rest
		return strings.Join(append(append(lines[:i:i], repl), lines[ei+1:]...), "")
	}
	if lit == "" {
		return text
	}
	line := leaf + " = " + lit + "\n"
	if len(lines) > 0 && !strings.HasSuffix(lines[len(lines)-1], "\n") {
		lines[len(lines)-1] += "\n"
	}
	at := -1
	switch {
	case table == "" && firstHead < 0:
		at = len(lines)
	case table == "":
		at = backOverComments(lines, firstHead, 0)
		// A comment opening the file heads the file: the key goes below it.
		if at == 0 {
			for at < firstHead && strings.HasPrefix(strings.TrimSpace(lines[at]), "#") {
				at++
			}
		}
	case head >= 0:
		at = backOverComments(lines, end, head+1)
	}
	if at < 0 {
		if len(lines) > 0 {
			lines = append(lines, "\n")
		}
		return strings.Join(append(lines, "["+table+"]\n", line), "")
	}
	return strings.Join(append(append(lines[:at:at], line), lines[at:]...), "")
}

// backOverComments moves at back over the blank and comment lines before
// it (they lead into what follows), not below floor.
func backOverComments(lines []string, at, floor int) int {
	for at > floor {
		t := strings.TrimSpace(lines[at-1])
		if t != "" && !strings.HasPrefix(t, "#") {
			break
		}
		at--
	}
	return at
}
