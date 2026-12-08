package confighub

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/mrqwer/cairn/internal/confighub/jsonedit"
	"github.com/mrqwer/cairn/internal/confighub/tomledit"
)

// entryRec is what an entry write inserted, kept in the ownership record's
// Sep (versioned text) and in the ops, so a removal or undo gives the
// bytes back: Created the outermost JSON member the insert made (pruned
// once the leaf is gone), Leaf the JSON pointer or dotted TOML path
// written, Sep the separator a TOML insert put before the table or key,
// New whether the entry was inserted rather than replaced, Wrote the exact
// bytes of a JSON array element written.
type entryRec struct {
	Created string `json:"c,omitempty"`
	Leaf    string `json:"l,omitempty"`
	Sep     string `json:"s,omitempty"`
	New     bool   `json:"n,omitempty"`
	Wrote   string `json:"w,omitempty"`
}

const entrySepPrefix = "entry1:"

// String is the versioned text form kept in inventory.Entry.Sep.
func (r entryRec) String() string {
	b, err := json.Marshal(r)
	if err != nil {
		return ""
	}
	return entrySepPrefix + string(b)
}

// parseEntryRec reads String's form; anything else is the zero record
// (nothing known about an insert: removal deletes the entry only).
func parseEntryRec(s string) entryRec {
	var r entryRec
	if rest, ok := strings.CutPrefix(s, entrySepPrefix); ok {
		if json.Unmarshal([]byte(rest), &r) != nil {
			return entryRec{}
		}
	}
	return r
}

// jsonPointer turns a dotted entry key into a JSON pointer.
func jsonPointer(key string) string {
	var b strings.Builder
	for _, seg := range strings.Split(key, ".") {
		b.WriteByte('/')
		b.WriteString(strings.ReplaceAll(strings.ReplaceAll(seg, "~", "~0"), "/", "~1"))
	}
	return b.String()
}

// codexMCPOrder is the key order of a rendered Codex MCP table.
var codexMCPOrder = []string{"command", "args", "env_vars", "url", "bearer_token_env_var"}

// jsonValue is v as compact JSON, without HTML escaping.
func jsonValue(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, errors.New("the value cannot be written as JSON")
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// tomlValue is v as one TOML value.
func tomlValue(v any) ([]byte, error) {
	line, err := tomledit.RenderTable("v", map[string]any{"v": v}, nil)
	if err != nil {
		return nil, err
	}
	out, ok := bytes.CutPrefix(line, []byte("v = "))
	if !ok {
		return nil, fmt.Errorf("%w: cannot render the value", tomledit.ErrValue)
	}
	return bytes.TrimSuffix(out, []byte("\n")), nil
}

func tomlSplit(key string) (table, last string) {
	segs := strings.Split(key, ".")
	if len(segs) > 1 {
		table = tomledit.Path(segs[:len(segs)-1]...)
	}
	return table, segs[len(segs)-1]
}

// entryPut writes v at key of a JSON or TOML document with the surgical
// editors (each checks the spec 8.2 invariant): a JSON member, a TOML
// table (a map value) or key. unchanged is the editors' ErrUnchanged: the
// value there already equals v, nothing to write.
func entryPut(format string, doc []byte, key string, v any) (out []byte, rec entryRec, unchanged bool, err error) {
	if format == "toml" {
		path := tomledit.Path(strings.Split(key, ".")...)
		var e tomledit.Edit
		if m, ok := v.(map[string]any); ok {
			body, rerr := tomledit.RenderTable(path, m, codexMCPOrder)
			if rerr != nil {
				return nil, rec, false, rerr
			}
			e, err = tomledit.SetTableEdit(doc, path, body)
		} else {
			val, rerr := tomlValue(v)
			if rerr != nil {
				return nil, rec, false, rerr
			}
			table, last := tomlSplit(key)
			e, err = tomledit.SetKeyEdit(doc, table, last, val)
		}
		if errors.Is(err, tomledit.ErrUnchanged) {
			return doc, entryRec{Leaf: key}, true, nil
		}
		if err != nil {
			return nil, rec, false, err
		}
		return e.Out, entryRec{Leaf: key, Sep: e.Sep, New: e.Created}, false, nil
	}
	raw, err := jsonValue(v)
	if err != nil {
		return nil, rec, false, err
	}
	ptr := jsonPointer(key)
	e, err := jsonedit.SetEdit(doc, ptr, raw)
	if errors.Is(err, jsonedit.ErrUnchanged) {
		return doc, entryRec{Leaf: ptr}, true, nil
	}
	if err != nil {
		return nil, rec, false, err
	}
	return e.Out, entryRec{Created: e.Created, Leaf: ptr, New: e.Created != ""}, false, nil
}

// entryDelete removes the entry at key with what its insert recorded: the
// TOML separator, the JSON objects the insert created (pruned when nothing
// else was added to them). An absent entry is notFound, doc unchanged.
func entryDelete(format string, doc []byte, key string, rec entryRec) (out []byte, notFound bool, err error) {
	if format == "toml" {
		sep := ""
		if rec.New {
			sep = rec.Sep
		}
		cur, present, verr := entryValue(format, doc, key)
		if verr != nil {
			return nil, false, verr
		}
		if !present {
			return doc, true, nil
		}
		var e tomledit.Edit
		if _, table := cur.(map[string]any); table {
			e, err = tomledit.DeleteTableEdit(doc, tomledit.Path(strings.Split(key, ".")...), sep)
		} else {
			t, last := tomlSplit(key)
			e, err = tomledit.DeleteKeyEdit(doc, t, last, sep)
		}
		if errors.Is(err, tomledit.ErrNotFound) {
			return doc, true, nil
		}
		if err != nil {
			return nil, false, err
		}
		return e.Out, false, nil
	}
	ptr := jsonPointer(key)
	e, err := jsonedit.DeleteEdit(doc, ptr)
	if errors.Is(err, jsonedit.ErrNotFound) {
		return doc, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	out = e.Out
	if rec.Created != "" {
		p, err := jsonedit.PruneEmptyEdit(out, rec.Created, ptr)
		switch {
		case err == nil:
			out = p.Out
		case !errors.Is(err, jsonedit.ErrUnchanged):
			return nil, false, err
		}
	}
	return out, false, nil
}

// entryValue is the parsed value at key of a JSON or TOML document.
func entryValue(format string, doc []byte, key string) (v any, present bool, err error) {
	m, err := parseDoc(format, doc)
	if err != nil {
		return nil, false, err
	}
	return lookup(m, key)
}

// entryHash is ValueHash of the value at key ("" for one that has no
// canonical form, such as nan: never equal to anything).
func entryHash(format string, doc []byte, key string) (hash string, present bool, err error) {
	if format == "toml" {
		// tomledit's per-section decoder: linear in the document.
		return tomledit.Hash(doc, tomledit.Path(strings.Split(key, ".")...))
	}
	v, present, err := entryValue(format, doc, key)
	if err != nil || !present {
		return "", present, err
	}
	return ValueHash(v), true, nil
}

// emptyDoc reports whether doc holds nothing: no TOML statement or
// comment, or a JSON root object without members and white space only
// around it, as a file cairn created is left after its last entry went.
func emptyDoc(format string, doc []byte) bool {
	n := bytes.TrimSpace(Normalize(doc))
	if format == "toml" {
		return len(n) == 0
	}
	compact := bytes.Join(bytes.Fields(n), nil)
	return len(n) == 0 || string(compact) == "{}"
}

// entryReason is an editor error as a one-line reason: where the document
// is malformed or why it cannot be edited surgically, never its bytes.
func entryReason(err error) string {
	var ns *tomledit.NotSurgical
	var tm *tomledit.MalformedError
	var jm *jsonedit.MalformedError
	switch {
	case errors.As(err, &ns):
		return ns.Error()
	case errors.As(err, &tm):
		return "malformed TOML: " + tm.Error()
	case errors.As(err, &jm):
		return "malformed JSON: " + jm.Error()
	}
	return safeMsg(err)
}
