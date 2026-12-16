package confighub

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"

	"github.com/mrqwer/cairn/v3/internal/confighub/jsonedit"
	"github.com/mrqwer/cairn/v3/internal/inventory"
)

// hookKeyRe matches a Claude hook's inventory key hooks.<Event>[<id>]
// (spec 8.1; not a strict JSON pointer).
var hookKeyRe = regexp.MustCompile(`^hooks\.([A-Za-z0-9_-]+)\[([a-z0-9][a-z0-9_-]{0,63})\]$`)

// parseHookKey splits a hook key into its event and item id.
func parseHookKey(key string) (event, id string, ok bool) {
	m := hookKeyRe.FindStringSubmatch(key)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// hookTargetFor is the currently enabled Claude hook target that produces
// the hook key in the file at p.
func hookTargetFor(e Env, ds []Descriptor, p, key string) (targetMatch, error) {
	if _, _, ok := parseHookKey(key); ok {
		ms, err := targetsFor(e, ds, p, true)
		if err != nil {
			return targetMatch{}, err
		}
		for _, m := range ms {
			if m.Target.Ownership == "entry" && m.Target.Shape == "claude-hook" {
				m.Key = key
				return m, nil
			}
		}
	}
	return targetMatch{}, fmt.Errorf("%s: no enabled target produces this hook", cleanLine(p+"#"+key))
}

// anyEntryTargetFor is the entry or hook target producing key in p.
func anyEntryTargetFor(e Env, ds []Descriptor, p, key string) (targetMatch, error) {
	if _, _, ok := parseHookKey(key); ok {
		return hookTargetFor(e, ds, p, key)
	}
	return entryTargetFor(e, ds, p, key)
}

// elemAt reports whether the array at ptr of doc holds an element with
// hash (preferring the bytes wrote).
func elemAt(doc []byte, ptr, hash, wrote string) bool {
	if hash == "" {
		return false
	}
	_, ok, err := jsonedit.FindElemWritten(doc, ptr, hash, wrote2(wrote))
	return err == nil && ok
}

func wrote2(w string) []byte {
	if w == "" {
		return nil
	}
	return []byte(w)
}

// hookEdit is what one hook step did to the document.
type hookEdit struct {
	out                   []byte
	beforeHash, afterHash string
	beforeOK, afterOK     bool
	rec                   *inventory.Entry
}

// hookWrite writes or removes one Claude hook element of doc (spec 8.1):
// a write replaces cairn's located element in place (the plan found it by
// its recorded hash or matcher) or appends a new one; a removal deletes
// the element at the recorded hash (none there: nothing to remove) and
// prunes what its insert created. The record keeps the element's bytes,
// the matcher written and what the insert created.
func hookWrite(doc []byte, docExisted bool, s Step, path, key, policy string, prev inventory.Entry, owned bool) (hookEdit, error) {
	event, _, ok := parseHookKey(key)
	if !ok {
		return hookEdit{}, fmt.Errorf("%s is not a hook key", cleanLine(key))
	}
	ptr := hookPointer(event)
	pr := parseEntryRec(prev.Sep)
	he := hookEdit{out: doc}
	switch s.Action {
	case ActionWrite:
		raw, err := jsonValue(s.Desired.Value)
		if err != nil {
			return hookEdit{}, err
		}
		want := ValueHash(s.Desired.Value)
		matcher := s.Item.Matcher
		seen := hookArrayHashes(doc, event)
		if s.ElementIndex >= 0 && s.elemHash != "" {
			if i := slices.Index(seen, s.elemHash); i >= 0 {
				seen = slices.Delete(seen, i, i+1)
			}
		}
		rec := entryRec{Leaf: ptr, Matcher: &matcher, Seen: &seen}
		var e jsonedit.Edit
		if s.ElementIndex >= 0 && s.elemHash != "" {
			var wrote []byte
			if owned && s.elemHash == prev.SHA256 {
				wrote = wrote2(pr.Wrote)
			}
			e, err = jsonedit.ReplaceElemEdit(doc, ptr, s.elemHash, wrote, raw)
			if errors.Is(err, jsonedit.ErrUnchanged) {
				e, err = jsonedit.Edit{Out: doc}, nil
				if i, ok, ferr := jsonedit.FindElemWritten(doc, ptr, want, wrote); ferr == nil && ok {
					if b, ok, _ := jsonedit.Get(doc, ptr+"/"+strconv.Itoa(i)); ok {
						e.Wrote = b
					}
				}
			}
			if err != nil {
				return hookEdit{}, err
			}
			he.beforeHash, he.beforeOK = s.elemHash, true
			rec.Created, rec.New = pr.Created, pr.New
		} else {
			e, err = jsonedit.AppendElemEdit(doc, ptr, raw)
			if err != nil {
				return hookEdit{}, err
			}
			rec.Created, rec.New = e.Created, true
		}
		rec.Wrote = string(e.Wrote)
		he.out, he.afterHash, he.afterOK = e.Out, want, true
		en := &inventory.Entry{Path: path, Key: key, Class: inventory.HubEntry, Policy: policy,
			SHA256: want, Sep: withTrust(rec.String(), s), Created: !docExisted}
		if owned {
			en.Created = prev.Created
		}
		keepAdopted(en, prev, owned)
		he.rec = en
	case ActionRemove:
		if !elemAt(doc, ptr, prev.SHA256, pr.Wrote) {
			return he, nil
		}
		e, err := jsonedit.DeleteElemWrittenEdit(doc, ptr, prev.SHA256, wrote2(pr.Wrote))
		if err != nil {
			return hookEdit{}, err
		}
		out := e.Out
		if pr.Created != "" {
			p, err := jsonedit.PruneEmptyEdit(out, pr.Created, ptr)
			switch {
			case err == nil:
				out = p.Out
			case !errors.Is(err, jsonedit.ErrUnchanged):
				return hookEdit{}, err
			}
		}
		he.out, he.beforeHash, he.beforeOK = out, prev.SHA256, true
	}
	return he, nil
}

// hookArrayHashes is the value hash of every element of hooks.<event> in
// doc (none when absent or not parseable), never nil.
func hookArrayHashes(doc []byte, event string) []string {
	out := []string{}
	m, err := parseDoc("json", doc)
	if err != nil {
		return out
	}
	arr, _, _ := lookup(m, "hooks."+event)
	elems, _ := arr.([]any)
	for _, el := range elems {
		out = append(out, ValueHash(el))
	}
	return out
}
