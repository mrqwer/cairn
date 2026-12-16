package view

import (
	"reflect"
	"regexp"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// projectScalars are the TOML keys of the project file schema whose value
// is a string, number or bool: read from workspace.Project's toml tags, so a
// new field is covered without a list kept by hand.
var projectScalars = func() map[string]bool {
	keys := map[string]bool{}
	var walk func(t reflect.Type)
	walk = func(t reflect.Type) {
		for i := range t.NumField() {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("toml"), ",")
			ft := f.Type
			switch ft.Kind() {
			case reflect.String, reflect.Int, reflect.Bool:
				if name != "" && name != "-" {
					keys[name] = true
				}
			case reflect.Struct:
				walk(ft)
			case reflect.Slice:
				if ft.Elem().Kind() == reflect.Struct {
					walk(ft.Elem())
				}
			}
		}
	}
	walk(reflect.TypeOf(workspace.Project{}))
	return keys
}()

var (
	tomlAssign = regexp.MustCompile(`^(\s*)([A-Za-z0-9_-]+)(\s*=\s*)(.*?)\s*$`)
	tomlPlain  = regexp.MustCompile(`^("[^"\\]*"|-?[0-9]+|true|false)$`)
)

// projectFileLines are the lines of a project's config file as a detail
// shows them. The whole body is redacted first (multi-line secrets such as
// a PEM block included). When that kept the line count, each assignment is
// then shown as written only when its key is a scalar of the project schema
// with a plain value that holds no secret (key = "editor" stays readable);
// every other value (run and env arrays, unknown keys, multi-line strings)
// is masked whole.
func projectFileLines(body string) []string {
	safe := ui.SafeText(body)
	red := strings.Split(strings.TrimRight(ui.SafeText(index.Redact(safe)), "\n"), "\n")
	orig := strings.Split(strings.TrimRight(safe, "\n"), "\n")
	if len(orig) != len(red) {
		return red
	}
	out := make([]string, 0, len(red))
	end, depth := "", 0 // what ends the masked multi-line value being skipped
	for i, l := range orig {
		if end != "" { // inside a masked multi-line value: left out
			if end == "]" {
				if depth += strings.Count(l, "[") - strings.Count(l, "]"); depth <= 0 {
					end = ""
				}
			} else if strings.Contains(l, end) {
				end = ""
			}
			continue
		}
		m := tomlAssign.FindStringSubmatch(l)
		switch {
		case m == nil:
			out = append(out, red[i])
		case projectScalars[m[2]] && tomlPlain.MatchString(m[4]) && index.Redact(m[4]) == m[4]:
			out = append(out, l)
		default:
			out = append(out, m[1]+m[2]+m[3]+index.Mask)
			end, depth = multiline(m[4])
		}
	}
	return out
}

// multiline reports what ends a value v that goes on past its line: "]"
// with the open bracket depth for an array, or the triple quote of a
// multi-line string; "" when v ends on its line.
func multiline(v string) (string, int) {
	for _, q := range []string{`"""`, `'''`} {
		if strings.HasPrefix(v, q) && strings.Count(v, q) == 1 {
			return q, 0
		}
	}
	if d := strings.Count(v, "[") - strings.Count(v, "]"); strings.HasPrefix(v, "[") && d > 0 {
		return "]", d
	}
	return "", 0
}
