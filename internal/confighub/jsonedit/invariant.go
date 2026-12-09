package jsonedit

import (
	"bytes"
	"fmt"
	"strings"
)

// Check is the invariant of every JSON write (spec 8.2): before and after
// both parse as strict JSON; every path not under an owned pointer is
// deep-equal (same keys in the same order, same values); and the bytes
// that differ lie inside the span one owned pointer occupies (its member
// with the comma and white space around it, or the gap where it is
// missing). An owned array element is named by ElemPointer. A violation is
// ErrInvariant, a document that does not parse ErrMalformed.
func Check(before, after []byte, owned []string) error {
	tb, err := parse(before)
	if err != nil {
		return fmt.Errorf("before: %w", err)
	}
	ta, err := parse(after)
	if err != nil {
		return fmt.Errorf("after: %w", err)
	}
	return checkTrees(tb, ta, owned, nil)
}

// span is an inclusive range [L, R] of positions a change may touch.
type span struct{ L, R int }

// pair holds where an owned pointer sits in the document before and after.
type pair struct{ b, a span }

func checkTrees(tb, ta *tree, owned []string, e *Edit) error {
	paths := make([][]string, 0, len(owned))
	for _, o := range owned {
		toks, err := parsePointer(o)
		if err != nil {
			return err
		}
		if len(toks) == 0 {
			// An empty key (a whole-file entry) must not own the root:
			// fail closed.
			return fmt.Errorf("%w: the root cannot be owned", ErrPointer)
		}
		paths = append(paths, toks)
	}
	lb, la := len(tb.doc), len(ta.doc)
	if e != nil && (e.Start < 0 || e.Start > e.OldEnd || e.OldEnd > lb || e.Start > e.NewEnd || e.NewEnd > la ||
		lb-e.OldEnd != la-e.NewEnd || !bytes.Equal(tb.doc[:e.Start], ta.doc[:e.Start]) ||
		!bytes.Equal(tb.doc[e.OldEnd:], ta.doc[e.NewEnd:])) {
		return fmt.Errorf("%w: bytes outside the recorded span changed", ErrInvariant)
	}
	if !bytes.Equal(tb.doc, ta.doc) {
		minLen := min(lb, la)
		pmax, smax := 0, 0
		if e == nil {
			for pmax < minLen && tb.doc[pmax] == ta.doc[pmax] {
				pmax++
			}
			for smax < minLen && tb.doc[lb-1-smax] == ta.doc[la-1-smax] {
				smax++
			}
		}
		ok := false
		need := cover{maxL: pmax, minRB: lb - smax, minRA: la - smax}
		if e != nil {
			need = cover{maxL: e.Start, minRB: e.OldEnd, minRA: e.NewEnd}
		}
		for _, toks := range paths {
			for _, p := range regions(tb, ta, toks, need) {
				if e != nil {
					ok = ok || (e.Start >= p.b.L && e.OldEnd <= p.b.R && e.Start >= p.a.L && e.NewEnd <= p.a.R)
					continue
				}
				// Some alignment of the change (prefix length pre, suffix
				// length suf) must put it inside both spans.
				pre := max(p.b.L, p.a.L)
				suf := max(lb-p.b.R, la-p.a.R)
				ok = ok || (pre <= pmax && suf <= smax && pre+suf <= minLen)
			}
		}
		if !ok {
			return fmt.Errorf("%w: bytes outside the owned member changed", ErrInvariant)
		}
	}
	c := cmp{tb, ta}
	if !c.equal(tb.root, ta.root, 0, paths) {
		return fmt.Errorf("%w: a value it does not own changed", ErrInvariant)
	}
	return nil
}

// kidSpan is child i of c with the white space and commas up to its
// neighbours (or the brackets).
func kidSpan(c *node, i int) span {
	s := span{c.start + 1, c.end - 1}
	if i > 0 {
		s.L = c.kids[i-1].end
	}
	if i < len(c.kids)-1 {
		s.R = c.kids[i+1].keyStart
	}
	return s
}

// gapSpan is the gap before child i of c (i == len(kids): before the
// closing bracket).
func gapSpan(c *node, i int) span {
	s := span{c.start + 1, c.end - 1}
	if i > 0 {
		s.L = c.kids[i-1].end
	}
	if i < len(c.kids) {
		s.R = c.kids[i].keyStart
	}
	return s
}

// cover is what a span must reach to hold the change: start at or before
// maxL and end at or after minRB (before) / minRA (after). It lets regions
// skip elements far from the change without hashing them.
type cover struct{ maxL, minRB, minRA int }

func (c cover) fits(b, a span) bool {
	return b.L <= c.maxL && a.L <= c.maxL && b.R >= c.minRB && a.R >= c.minRA
}

// regions pairs the places an owned pointer occupies before and after: the
// member where it exists, else the gap at the position it has on the
// other side. The walk stops at the first member missing on one side (an
// insert that created objects owns all of them).
func regions(tb, ta *tree, toks []string, need cover) []pair {
	if tb.root == nil || ta.root == nil || len(toks) == 0 {
		return []pair{{span{tb.bom, len(tb.doc)}, span{ta.bom, len(ta.doc)}}}
	}
	b, a := tb.root, ta.root
	for i, tok := range toks {
		if b.kind != a.kind {
			return nil
		}
		switch b.kind {
		case '{':
			ib, ia := b.find(tok), a.find(tok)
			switch {
			case ib < 0 && ia < 0:
				return nil
			case ib < 0:
				if ia > len(b.kids) {
					return nil
				}
				return []pair{{gapSpan(b, ia), kidSpan(a, ia)}}
			case ia < 0:
				if ib > len(a.kids) {
					return nil
				}
				return []pair{{kidSpan(b, ib), gapSpan(a, ib)}}
			}
			nb, na := b.kids[ib], a.kids[ia]
			if i == len(toks)-1 || nb.kind == 'v' || nb.kind != na.kind {
				return []pair{{kidSpan(b, ib), kidSpan(a, ia)}}
			}
			b, a = nb, na
		case '[':
			if !strings.HasPrefix(tok, "#") {
				return nil
			}
			h := tok[1:]
			var ps []pair
			for j := range a.kids {
				if j <= len(b.kids) {
					p := pair{gapSpan(b, j), kidSpan(a, j)}
					if need.fits(p.b, p.a) && ta.hash(a.kids[j]) == h {
						ps = append(ps, p)
					}
				}
			}
			for j := range b.kids {
				if j <= len(a.kids) {
					p := pair{kidSpan(b, j), gapSpan(a, j)}
					if need.fits(p.b, p.a) && tb.hash(b.kids[j]) == h {
						ps = append(ps, p)
					}
				}
			}
			// An owned element replaced in place: the same position on
			// both sides, owned before or after.
			for j := range min(len(a.kids), len(b.kids)) {
				p := pair{kidSpan(b, j), kidSpan(a, j)}
				if need.fits(p.b, p.a) && (tb.hash(b.kids[j]) == h || ta.hash(a.kids[j]) == h) {
					ps = append(ps, p)
				}
			}
			return ps
		default:
			return nil
		}
	}
	return nil
}

type cmp struct{ tb, ta *tree }

func (c cmp) raw(b, a *node) bool {
	if b == nil || a == nil {
		return b == a
	}
	return bytes.Equal(c.tb.doc[b.start:b.end], c.ta.doc[a.start:a.end])
}

// under returns the owned paths that continue below key at depth, and
// whether one of them ends there (the member itself is owned).
func under(owned [][]string, depth int, key string) (sub [][]string, exact bool) {
	for _, o := range owned {
		if len(o) > depth && o[depth] == key {
			sub = append(sub, o)
			exact = exact || len(o) == depth+1
		}
	}
	return sub, exact
}

// elemHashes is the set of element hashes owned directly below depth.
func elemHashes(owned [][]string, depth int) map[string]bool {
	var hs map[string]bool
	for _, o := range owned {
		if len(o) == depth+1 && strings.HasPrefix(o[depth], "#") {
			if hs == nil {
				hs = map[string]bool{}
			}
			hs[o[depth][1:]] = true
		}
	}
	return hs
}

// empty reports whether n holds nothing once its owned parts are removed
// (only objects an insert created around an owned leaf).
func empty(t *tree, n *node, depth int, owned [][]string) bool {
	for _, o := range owned {
		if len(o) == depth {
			return true
		}
	}
	switch n.kind {
	case '{':
		for _, k := range n.kids {
			sub, exact := under(owned, depth, k.key)
			if !exact && (len(sub) == 0 || !empty(t, k, depth+1, sub)) {
				return false
			}
		}
		return true
	case '[':
		hs := elemHashes(owned, depth)
		for _, k := range n.kids {
			if !hs[t.hash(k)] {
				return false
			}
		}
		return true
	}
	return false
}

// keyed maps member names to members.
func keyed(n *node) map[string]*node {
	m := make(map[string]*node, len(n.kids))
	for _, k := range n.kids {
		m[k.key] = k
	}
	return m
}

// equal compares b (before) and a (after) with the owned paths removed.
func (c cmp) equal(b, a *node, depth int, owned [][]string) bool {
	for _, o := range owned {
		if len(o) == depth {
			return true
		}
	}
	if len(owned) == 0 {
		return c.raw(b, a)
	}
	switch {
	case b == nil && a == nil:
		return true
	case b == nil:
		return empty(c.ta, a, depth, owned)
	case a == nil:
		return empty(c.tb, b, depth, owned)
	case b.kind != a.kind:
		return false
	}
	switch b.kind {
	case '{':
		mb, ma := keyed(b), keyed(a)
		var kb, ka []*node
		for _, side := range []struct {
			n     *node
			t     *tree
			other map[string]*node
			keep  *[]*node
		}{{b, c.tb, ma, &kb}, {a, c.ta, mb, &ka}} {
			for _, k := range side.n.kids {
				sub, exact := under(owned, depth, k.key)
				switch {
				case exact:
				case side.other[k.key] == nil:
					if len(sub) == 0 || !empty(side.t, k, depth+1, sub) {
						return false
					}
				default:
					*side.keep = append(*side.keep, k)
				}
			}
		}
		if len(kb) != len(ka) {
			return false
		}
		for i := range kb {
			if kb[i].key != ka[i].key {
				return false
			}
			sub, _ := under(owned, depth, kb[i].key)
			if !c.equal(kb[i], ka[i], depth+1, sub) {
				return false
			}
		}
		return true
	case '[':
		// Equal bytes pair up without hashing; only a mismatch is hashed
		// to see whether it is an owned element present on one side.
		hs := elemHashes(owned, depth)
		i, j := 0, 0
		for i < len(b.kids) || j < len(a.kids) {
			switch {
			case i < len(b.kids) && j < len(a.kids) && c.raw(b.kids[i], a.kids[j]):
				i, j = i+1, j+1
			case len(hs) > 0 && i < len(b.kids) && hs[c.tb.hash(b.kids[i])]:
				i++
			case len(hs) > 0 && j < len(a.kids) && hs[c.ta.hash(a.kids[j])]:
				j++
			default:
				return false
			}
		}
		return true
	}
	return c.raw(b, a)
}
