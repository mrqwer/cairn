package config

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// EditKeyText sets the dotted key to the TOML literal lit in text (the
// content of a cairn.toml), or removes it when lit is "". Only the key's
// line (or the lines of its multi-line value) changes: a value is replaced
// in place (its trailing comment kept), a new key goes at the end of its
// table (beside the dotted keys that define the table, when no header
// does), a top-level key above the first table's leading comments, a new
// table at the end of the file. Unsetting the last key of a table cairn
// added (a bare header after a blank line, nothing else in it) removes the
// header too. New lines take the file's line ending.
//
// The result is checked, and any doubt is an error with nothing to write:
// the replaced lines alone hold exactly the key (and are no longer than
// its value), every other line is byte-identical (by construction), and
// the file parses to the old content with only the key changed and no
// table lost or added.
func EditKeyText(text, key, lit string) (string, error) {
	var beforeTree map[string]any
	if err := toml.Unmarshal([]byte(text), &beforeTree); err != nil {
		return "", fmt.Errorf("does not parse: %w", err)
	}
	before := flatten("", beforeTree, nil)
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
	lines := splitLines(text)
	sp, change := planEdit(lines, key, lit, lineEnding(text))
	if !change {
		if _, set := before[key]; set {
			return "", refuse(key, "")
		}
		return text, nil
	}
	if sp.replaces && !sp.holdsOnly(lines, key) {
		return "", refuse(key, "")
	}
	out := strings.Join(slices.Concat(lines[:sp.start], sp.repl, lines[sp.end:]), "")
	var afterTree map[string]any
	if err := toml.Unmarshal([]byte(out), &afterTree); err != nil {
		return "", refuse(key, sp.why)
	}
	dropped := sp.dropTable
	if lit == "" {
		// Tables that only the key's dotted form made go with it.
		dropped = tableOf(key)
	}
	if !reflect.DeepEqual(flatten("", afterTree, nil), want) || !sameTables(tablesOf("", beforeTree), tablesOf("", afterTree), key, dropped) {
		return "", refuse(key, sp.why)
	}
	return out, nil
}

func refuse(key, why string) error {
	if why == "" {
		why = "is it written another way, such as an inline table?"
	}
	return fmt.Errorf("cannot change %s in place (%s); edit the file by hand", key, why)
}

func parseFlat(text string) (map[string]any, error) {
	var m map[string]any
	if err := toml.Unmarshal([]byte(text), &m); err != nil {
		return nil, err
	}
	return flatten("", m, nil), nil
}

// tablesOf is the dotted path of every table in m (not those in arrays).
func tablesOf(prefix string, m map[string]any) map[string]bool {
	out := map[string]bool{}
	for k, v := range m {
		if sub, ok := v.(map[string]any); ok {
			p := k
			if prefix != "" {
				p = prefix + "." + k
			}
			out[p] = true
			for q := range tablesOf(p, sub) {
				out[q] = true
			}
		}
	}
	return out
}

// tableOf is the table of a dotted key ("" top level).
func tableOf(key string) string {
	if i := strings.LastIndex(key, "."); i >= 0 {
		return key[:i]
	}
	return ""
}

// tableWithin reports t is table or one of its parents.
func tableWithin(t, table string) bool { return t == table || strings.HasPrefix(table, t+".") }

// sameTables: tables lost are only the dropped one and its parents; tables
// added are only the key's table and its parents.
func sameTables(before, after map[string]bool, key, dropped string) bool {
	for t := range before {
		if !after[t] && (dropped == "" || !tableWithin(t, dropped)) {
			return false
		}
	}
	for t := range after {
		if !before[t] && !tableWithin(t, tableOf(key)) {
			return false
		}
	}
	return true
}

var bareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// writeKey is a dotted key as written: bare parts as they are, others
// quoted.
func writeKey(k string) string {
	parts := strings.Split(k, ".")
	for i, p := range parts {
		if !bareKey.MatchString(p) {
			parts[i] = fmt.Sprintf("%q", p)
		}
	}
	return strings.Join(parts, ".")
}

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

func splitLines(text string) []string {
	lines := strings.SplitAfter(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// lineEnding is the file's: that of its first line ("\n" when none).
func lineEnding(text string) string {
	if i := strings.IndexByte(text, '\n'); i > 0 && text[i-1] == '\r' {
		return "\r\n"
	}
	return "\n"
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
					j := strings.Index(l[col:], q)
					if j >= 0 && (q == `'''` || !escaped(l, col+j)) {
						col += j + 3
						// Up to two quotes before the closing ones belong to
						// the string ("""a"""" is a").
						for n := 0; n < 2 && col < len(l) && l[col] == q[0]; n++ {
							col++
						}
						break
					}
					if j >= 0 { // an escaped quote: look on along this line
						col += j + 1
						continue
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

// edit replaces lines[start:end] with repl. replaces: the replaced lines
// are the key's own (checked by holdsOnly); section is the table they sit
// in when they hold no header of their own; dropTable is a table whose
// header the edit removes; why explains a refusal.
type edit struct {
	start, end int
	repl       []string
	replaces   bool
	section    string
	dropTable  string
	why        string
}

// holdsOnly checks the lines the edit replaces: read alone in their table
// they hold exactly key, and without their last line they no longer do
// (the span is not longer than the value).
func (e edit) holdsOnly(lines []string, key string) bool {
	ctx := ""
	if e.section != "" {
		ctx = "[" + writeKey(e.section) + "]\n"
	}
	parse := func(ls []string) (map[string]any, error) {
		var m map[string]any
		err := toml.Unmarshal([]byte(ctx+strings.Join(ls, "")), &m)
		return m, err
	}
	m, err := parse(lines[e.start:e.end])
	if err != nil {
		return false
	}
	leaves := flatten("", m, nil)
	if _, ok := leaves[key]; !ok || len(leaves) != 1 {
		return false
	}
	for t := range tablesOf("", m) {
		if !tableWithin(t, tableOf(key)) {
			return false
		}
	}
	if e.end-e.start > 1 {
		if m, err := parse(lines[e.start : e.end-1]); err == nil {
			if _, ok := flatten("", m, nil)[key]; ok {
				return false
			}
		}
	}
	return true
}

func isComment(l string) bool { return strings.HasPrefix(strings.TrimSpace(l), "#") }
func isBlank(l string) bool   { return strings.TrimSpace(l) == "" }

// planEdit finds what to change; change is false when nothing is to be
// done (no line of its own holds the key to remove).
func planEdit(lines []string, key, lit, nl string) (e edit, change bool) {
	table, leaf := tableOf(key), key[strings.LastIndex(key, ".")+1:]
	cur, inArr := "", false
	head, firstHead, end := -1, -1, len(lines)
	dotted, dottedIn := -1, ""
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
		if isBlank(l) || isComment(l) {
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
		switch {
		case inArr:
		case full != key:
			// The key's table defined through dotted keys (no header).
			if table != "" && strings.HasPrefix(full, table+".") && cur != table && (cur == "" || tableWithin(cur, table)) {
				dotted, dottedIn = ei, cur
			}
		default:
			rest := lines[ei][ec:]
			if !strings.HasSuffix(rest, "\n") {
				rest += nl
			}
			e = edit{start: i, end: ei + 1, replaces: true, section: cur}
			if lit != "" {
				e.repl = []string{strings.TrimRight(lhs, " \t") + " = " + lit + rest}
				return e, true
			}
			return dropEmptyTable(lines, e, head, table), true
		}
		i = ei
	}
	if lit == "" {
		return edit{}, false
	}
	at, prefix := -1, ""
	switch {
	case table == "" && firstHead < 0:
		at = len(lines)
	case table == "":
		// Above the first table's leading comments (they describe it) and
		// the blank lines before them.
		at = firstHead
		for at > 0 && isComment(lines[at-1]) {
			at--
		}
		for at > 0 && isBlank(lines[at-1]) {
			at--
		}
	case head >= 0:
		at = end
		for at > head+1 && (isBlank(lines[at-1]) || isComment(lines[at-1])) {
			at--
		}
	case dotted >= 0:
		at = dotted + 1
		if dottedIn != "" {
			prefix = strings.TrimPrefix(table, dottedIn+".") + "."
		} else {
			prefix = table + "."
		}
	}
	newTable := at < 0
	if newTable {
		at = len(lines)
		e.why = "its table is defined another way, such as an inline table or dotted keys in another table"
	}
	e.start, e.end = at, at
	var repl []string
	if at > 0 && !strings.HasSuffix(lines[at-1], "\n") {
		// The last line had no line ending: it gets one.
		repl = append(repl, lines[at-1]+nl)
		e.start = at - 1
	}
	if newTable {
		if at > 0 {
			repl = append(repl, nl)
		}
		repl = append(repl, "["+writeKey(table)+"]"+nl)
	}
	e.repl = append(repl, writeKey(prefix+leaf)+" = "+lit+nl)
	return e, true
}

// dropEmptyTable widens the removal of a table's only key to the table's
// header when cairn added that table: a bare header right above the key,
// after a blank line (or at the start), with nothing but blank lines after
// the key in its section.
func dropEmptyTable(lines []string, e edit, head int, table string) edit {
	if head < 0 || e.start != head+1 || strings.TrimSpace(lines[head]) != "["+writeKey(table)+"]" {
		return e
	}
	if head > 0 && !isBlank(lines[head-1]) {
		return e
	}
	for i := e.end; i < len(lines); i++ {
		if _, _, ok := header(lines[i]); ok {
			break
		}
		if !isBlank(lines[i]) {
			return e
		}
	}
	e.start, e.section, e.dropTable = head, "", table
	if head > 0 {
		e.start = head - 1
	}
	return e
}
