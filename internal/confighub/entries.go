package confighub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/confighub/jsonedit"
	"github.com/mrqwer/cairn/v3/internal/confighub/tomledit"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/inventory"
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
	// Matcher is a Claude hook element's matcher as written, so the
	// element is still found after the hub changed the matcher.
	Matcher *string `json:"m,omitempty"`
	// Seen is, for a Claude hook element, the value hashes of the other
	// elements of its array when cairn wrote it: none of them is ever
	// taken for cairn's element (a user's hook with the same matcher stays
	// the user's). nil (an older record): no element is taken by matcher.
	Seen *[]string `json:"o,omitempty"`
	// Trust is the approval (trust.json hash) the written executable value
	// was written under: undo puts that value back only while trust.json
	// still approves it at this hash.
	Trust string `json:"t,omitempty"`
}

// withTrust is a record's Sep with the step's trust hash (an executable
// step only; any other record is returned as it is).
func withTrust(sep string, s Step) string {
	if !s.Rendering.Executable || s.trustHash == "" {
		return sep
	}
	r := parseEntryRec(sep)
	r.Trust = s.trustHash
	return r.String()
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

// entryResult is what one entry step of an entry group came to: the state
// that skipped it ("" written), its op, and the ownership record after it
// (nil: none).
type entryResult struct {
	step          Step
	state, reason string
	op            *Op
	rec           *inventory.Entry
}

// runEntries reports the steps of an entry group and updates the
// ownership records of the entries written; it returns the snapshots and
// ops to record.
func runEntries(g *group, o outcome, inv *inventory.Inventory, res *Result) ([]written, []Op) {
	res.warn(o.warn)
	if len(o.entries) == 0 {
		res.skip(g, o.state)
		res.warn(o.reason)
		return nil, nil
	}
	var ops []Op
	for _, er := range o.entries {
		switch er.state {
		case "":
			res.Written = append(res.Written, er.step.Rendering)
			if er.step.Action == ActionRemove {
				res.Removed = append(res.Removed, er.step.Rendering)
			}
		default:
			rd := er.step.Rendering
			rd.State = er.state
			res.Skipped = append(res.Skipped, rd)
			res.warn(er.reason)
		}
		if er.op == nil {
			continue
		}
		ops = append(ops, *er.op)
		switch {
		case er.rec != nil:
			inv.Upsert(*er.rec)
		case er.state == "":
			inv.DeleteKey(er.op.Path, er.op.Key)
		}
	}
	return o.files, ops
}

// execEntries edits every entry of one JSON or TOML file in memory, each
// edit checked by its editor's invariant (spec 8.2), then writes the file
// once: re-read and compared with the plan's bytes first (a difference
// skips the whole file as changed), re-read after the write (raced). An
// entry that cannot be edited (malformed, not surgical) is skipped and
// the others proceed. A file cairn created is removed again when its last
// entry is removed and nothing else is left in it.
func execEntries(ctx context.Context, e Env, g *group, inv *inventory.Inventory) outcome {
	base, rel := g.r.Base, g.r.Rel
	data, exists, st, why := readState(base, rel)
	if st != "" {
		return skipped(st, cleanLine(g.path)+": "+why)
	}
	if exists != g.cur.Exists || !bytes.Equal(data, g.cur.Data) {
		return skipped(StateChanged, cleanLine(g.path)+": "+ErrChanged.Error())
	}
	if exists && !writable(g.r) || !exists && !dirWritable(g.r) {
		return skipped(StateReadOnly, cleanLine(g.path)+": "+readOnlyReason)
	}
	format := docFormat(g.r.Target, rel)
	doc, docExists := data, exists
	removedCreated := false
	var rs []entryResult
	for _, s := range g.steps {
		key := s.Rendering.Key
		label := cleanLine(g.path + "#" + key)
		prev, owned := inv.GetKey(g.path, key)
		policy := itemKey(s)
		if s.orphan != nil {
			prev, owned, policy = *s.orphan, true, s.orphan.Policy
		}
		er := entryResult{step: s}
		if _, _, hook := parseHookKey(key); hook {
			he, err := hookWrite(doc, exists, s, g.path, key, policy, prev, owned)
			if err != nil {
				er.state, er.reason = StateMalformed, label+": "+entryReason(err)
				rs = append(rs, er)
				continue
			}
			if s.Action == ActionRemove {
				removedCreated = removedCreated || prev.Created
			} else {
				docExists = true
			}
			doc, er.rec = he.out, he.rec
			er.op = &Op{Item: policy, Tool: s.Rendering.Tool, Path: g.path, Key: key, Ownership: "entry",
				BeforeHash: he.beforeHash, BeforeExists: he.beforeOK, AfterHash: he.afterHash, AfterExists: he.afterOK,
				InvBefore: recordOf(prev, owned)}
			if er.rec != nil {
				er.op.InvAfter = recordOf(*er.rec, true)
			}
			rs = append(rs, er)
			continue
		}
		bh, bok, err := entryHash(format, doc, key)
		if err != nil {
			er.state, er.reason = StateMalformed, label+": "+entryReason(err)
			rs = append(rs, er)
			continue
		}
		switch s.Action {
		case ActionWrite:
			out, ed, _, err := entryPut(format, doc, key, s.Desired.Value)
			if err != nil {
				er.state, er.reason = StateMalformed, label+": "+entryReason(err)
				rs = append(rs, er)
				continue
			}
			rec := &inventory.Entry{Path: g.path, Key: key, Class: inventory.HubEntry, Policy: policy,
				SHA256: ValueHash(s.Desired.Value), Sep: ed.String(), Created: ed.New && !exists}
			if owned && !ed.New {
				// Replaced in place: what the first insert recorded still
				// describes how to take the entry out again.
				rec.Sep, rec.Created = prev.Sep, prev.Created
			}
			rec.Sep = withTrust(rec.Sep, s)
			keepAdopted(rec, prev, owned)
			er.rec = rec
			doc, docExists = out, true
		case ActionRemove:
			out, _, err := entryDelete(format, doc, key, parseEntryRec(prev.Sep))
			if err != nil {
				er.state, er.reason = StateMalformed, label+": "+entryReason(err)
				rs = append(rs, er)
				continue
			}
			doc = out
			removedCreated = removedCreated || prev.Created
		}
		ah, aok, _ := entryHash(format, doc, key)
		er.op = &Op{Item: policy, Tool: s.Rendering.Tool, Path: g.path, Key: key, Ownership: "entry",
			BeforeHash: bh, BeforeExists: bok, AfterHash: ah, AfterExists: aok, InvBefore: recordOf(prev, owned)}
		if er.rec != nil {
			er.op.InvAfter = recordOf(*er.rec, true)
		}
		rs = append(rs, er)
	}
	o := outcome{entries: rs}
	// fail marks every edited entry skipped with state, nothing written.
	fail := func(state, reason string) outcome {
		for i := range o.entries {
			if o.entries[i].op != nil {
				o.entries[i].state, o.entries[i].reason = state, reason
				o.entries[i].op, o.entries[i].rec = nil, nil
			}
		}
		return o
	}
	outExists := docExists
	if removedCreated && emptyDoc(format, doc) {
		outExists = false
	}
	if outExists {
		warn, err := CheckOutput(ctx, e, format, doc)
		if err != nil {
			return fail(StateMalformed, cleanLine(g.path)+": "+safeMsg(err))
		}
		o.warn = warn
	}
	if exists == outExists && bytes.Equal(data, doc) {
		return o
	}
	var err error
	top := ""
	switch {
	case !outExists:
		err = fsx.Root{}.RemoveBeneath(base, rel)
	case !exists:
		top = newDirs(base, rel)
		err = createExclusive(base, rel, doc)
	default:
		err = writeAtomic(base, rel, doc)
	}
	if err != nil {
		w := writeErrState(g.path, err)
		return fail(w.state, w.reason)
	}
	o.files = []written{{base: base, rel: rel, top: top, topNew: top != "",
		fc: history.FileChange{Path: g.path, Before: data, After: doc, BeforeExists: exists, AfterExists: outExists}}}
	if now, nowOK, st, _ := readState(base, rel); st != "" || nowOK != outExists || !bytes.Equal(now, doc) {
		for i := range o.entries {
			er := &o.entries[i]
			if er.op == nil {
				continue
			}
			// As for a file target: the record stays as it was (none for a
			// new entry), and the op says so.
			er.state, er.reason = StateRaced, cleanLine(g.path)+": changed again right after the write"
			er.rec = nil
			if prev, owned := inv.GetKey(g.path, er.op.Key); owned {
				er.rec = &prev
			} else if er.step.orphan != nil {
				er.rec = er.step.orphan
			}
			er.op.InvAfter = nil
			if er.rec != nil {
				er.op.InvAfter = recordOf(*er.rec, true)
			}
		}
	}
	return o
}
