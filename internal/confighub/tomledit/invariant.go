package tomledit

import (
	"bytes"
	"fmt"
	"math"
	"reflect"
	"time"
)

// Check is the invariant of every TOML write (spec 8.2): before and after
// both parse; every path not under an owned one is deep-equal (go-toml's
// decoded values; a table left empty by removing an owned one counts as
// absent; nan equals nan); and the bytes that differ lie inside the span
// one owned table or key occupies (its run, or its key/value lines, with
// the blank lines and line ending just above it), or, where it is missing
// on one side, are only line endings there. A violation is ErrInvariant,
// a document that does not parse ErrMalformed; an owned path declared in
// a form the editor does not cut fails closed (NotSurgical).
func Check(before, after []byte, owned []string) error {
	db, err := parse(before)
	if err != nil {
		return fmt.Errorf("before: %w", err)
	}
	da, err := parse(after)
	if err != nil {
		return fmt.Errorf("after: %w", err)
	}
	paths := make([][]string, 0, len(owned))
	for _, o := range owned {
		segs, err := parsePath(o)
		if err != nil {
			// "" (a whole-file entry) must not own the root: fail closed.
			return err
		}
		paths = append(paths, segs)
	}
	return check(db, da, paths, nil)
}

// span is a byte range [L, R).
type span struct{ L, R int }

// ownedSpan is where owned path p lies in d: a key/value's lines, else a
// table's run, each widened up over the blank lines above it and the line
// ending before those. present is false when d declares nothing at p.
func (d *doc) ownedSpan(p []string) (s span, present bool, err error) {
	for _, st := range d.stmts {
		re := relation(st.key, p)
		if st.kind == kArray && (re == relEqual || re == relAbove) || st.kind == kKey && re == relAbove {
			return s, false, refuse(st, "owned path inside an inline table or array of tables")
		}
	}
	start, end := -1, 0
	for _, st := range d.stmts {
		if st.kind == kKey && relation(st.key, p) == relEqual {
			start, end = st.start, st.end
		}
	}
	if start < 0 {
		r, found, err := d.table(p)
		if err != nil {
			return s, false, err
		}
		if !found {
			return s, false, nil
		}
		start, end = r.start, r.end
	}
	for start > d.bom {
		ls := d.lineStart(start - 1)
		if len(bytes.Trim(d.b[ls:start], " \t\r\n")) != 0 {
			break
		}
		start = ls
	}
	if start > d.bom {
		start-- // the line ending of the line above
		if start > d.bom && d.b[start-1] == '\r' {
			start--
		}
	}
	return span{start, end}, true, nil
}

func newlinesOnly(b []byte) bool {
	for _, c := range b {
		if c != '\n' && c != '\r' {
			return false
		}
	}
	return true
}

func check(db, da *doc, paths [][]string, e *Edit) error {
	lb, la := len(db.b), len(da.b)
	if e != nil && (e.Start < 0 || e.Start > e.OldEnd || e.OldEnd > lb || e.Start > e.NewEnd || e.NewEnd > la ||
		lb-e.OldEnd != la-e.NewEnd || !bytes.Equal(db.b[:e.Start], da.b[:e.Start]) ||
		!bytes.Equal(db.b[e.OldEnd:], da.b[e.NewEnd:])) {
		return fmt.Errorf("%w: bytes outside the recorded span changed", ErrInvariant)
	}
	if !bytes.Equal(db.b, da.b) {
		minLen := min(lb, la)
		pmax, smax := 0, 0
		for pmax < minLen && db.b[pmax] == da.b[pmax] {
			pmax++
		}
		for smax < minLen && db.b[lb-1-smax] == da.b[la-1-smax] {
			smax++
		}
		ok := false
		for _, p := range paths {
			sb, pb, err := db.ownedSpan(p)
			if err != nil {
				return err
			}
			sa, pa, err := da.ownedSpan(p)
			if err != nil {
				return err
			}
			if !pb && !pa {
				continue
			}
			if !pb {
				sb = span{0, lb}
			}
			if !pa {
				sa = span{0, la}
			}
			// The change, aligned to start at pre and end suf bytes before
			// the end, must sit inside both spans: the narrowest alignment
			// (or, for a pure insert or removal that could sit in several
			// places, either end of the range) is tried.
			lowPre, lowSuf := max(sb.L, sa.L), max(lb-sb.R, la-sa.R)
			cands := [][2]int{{pmax, smax}}
			if pmax+smax >= minLen {
				lo, hi := max(lowPre, minLen-smax), min(pmax, minLen-lowSuf)
				cands = [][2]int{{lo, minLen - lo}, {hi, minLen - hi}}
			}
			for _, c := range cands {
				pre, suf := c[0], c[1]
				if pre < lowPre || suf < lowSuf || pre > pmax || suf > smax || pre+suf > minLen {
					continue
				}
				if !pb && !newlinesOnly(db.b[pre:lb-suf]) || !pa && !newlinesOnly(da.b[pre:la-suf]) {
					continue
				}
				ok = true
			}
			if ok {
				break
			}
		}
		if !ok {
			return fmt.Errorf("%w: bytes outside the owned table or key changed", ErrInvariant)
		}
	}
	if !equalExcept(db.val, da.val, paths, 0) {
		return fmt.Errorf("%w: a value it does not own changed", ErrInvariant)
	}
	return nil
}

// under returns the owned paths that continue below key at depth, and
// whether one of them ends there.
func under(owned [][]string, depth int, key string) (sub [][]string, exact bool) {
	for _, o := range owned {
		if len(o) > depth && o[depth] == key {
			sub = append(sub, o)
			exact = exact || len(o) == depth+1
		}
	}
	return sub, exact
}

// emptyExcept reports whether v is a table holding nothing once its owned
// parts are removed.
func emptyExcept(v any, owned [][]string, depth int) bool {
	m, ok := v.(map[string]any)
	if !ok || len(owned) == 0 {
		return ok && len(m) == 0
	}
	for k, w := range m {
		sub, exact := under(owned, depth, k)
		if !exact && (len(sub) == 0 || !emptyExcept(w, sub, depth+1)) {
			return false
		}
	}
	return true
}

// equalExcept compares two tables with the owned paths removed.
func equalExcept(b, a map[string]any, owned [][]string, depth int) bool {
	if len(owned) == 0 {
		return equalValue(b, a)
	}
	for _, side := range []struct{ x, y map[string]any }{{b, a}, {a, b}} {
		for k, v := range side.x {
			sub, exact := under(owned, depth, k)
			if exact {
				continue
			}
			w, ok := side.y[k]
			if !ok {
				if len(sub) == 0 || !emptyExcept(v, sub, depth+1) {
					return false
				}
				continue
			}
			mv, okv := v.(map[string]any)
			mw, okw := w.(map[string]any)
			if okv && okw && len(sub) > 0 {
				if !equalExcept(mv, mw, sub, depth+1) {
					return false
				}
				continue
			}
			if !equalValue(v, w) {
				return false
			}
		}
	}
	return true
}

// equalValue is deep equality of decoded values with nan equal to nan
// and instants compared as instants.
func equalValue(a, b any) bool {
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			w, ok := y[k]
			if !ok || !equalValue(v, w) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i := range x {
			if !equalValue(x[i], y[i]) {
				return false
			}
		}
		return true
	case float64:
		y, ok := b.(float64)
		return ok && (x == y && math.Signbit(x) == math.Signbit(y) || math.IsNaN(x) && math.IsNaN(y))
	case time.Time:
		y, ok := b.(time.Time)
		if !ok || !x.Equal(y) {
			return false
		}
		_, ox := x.Zone()
		_, oy := y.Zone()
		return ox == oy
	}
	return reflect.DeepEqual(a, b)
}
