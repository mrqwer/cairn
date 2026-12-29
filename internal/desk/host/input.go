package host

import (
	"bytes"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// keyKind is what one piece of terminal input means to the host.
type keyKind int

const (
	keyReport    keyKind = iota // the terminal itself (focus, mouse, cursor or device reports): not the person
	keyText                     // a printable character (also each one of a paste)
	keyEnter                    // \r
	keyBackspace                // DEL or ^H
	keyClear                    // ^U: the input line is emptied
	keyInterrupt                // ^C
	keyEsc                      // a lone Esc
	keyOther                    // any other key: arrows, tab, ^X, Alt+X, F-keys
)

type keyEv struct {
	kind keyKind
	r    rune   // keyText
	raw  []byte // the bytes it came from (valid until the next parse; for the debug log)
}

// inputParser splits terminal input into key events. A sequence (or a
// character) cut by a read boundary is kept until the next read
// completes it; flush ends one that never did (a lone Esc is the key).
type inputParser struct {
	pasting bool
	pend    []byte
	// fresh: the last parse kept a sequence that started in it (not the
	// rest of one kept before), so its wait starts now.
	fresh bool
}

// maxPend bounds a kept unfinished sequence (a terminal's string reply,
// such as XTGETTCAP's, can be long).
const maxPend = 4096

var pasteEnd = []byte("\x1b[201~")

func (p *inputParser) parse(b []byte) []keyEv {
	var out []keyEv
	text := func(s []byte) { out = append(out, textEvs(s)...) }
	old := len(p.pend)
	if old > 0 {
		b = append(p.pend, b...)
		p.pend = nil
	}
	all := len(b)
	defer func() { p.fresh = len(p.pend) > 0 && all-len(p.pend) >= old }()
	for len(b) > 0 {
		if p.pasting {
			i := bytes.Index(b, pasteEnd)
			if i < 0 {
				k := len(b) // keep a tail that may start the end marker
				for j := max(0, len(b)-len(pasteEnd)+1); j < len(b); j++ {
					if bytes.HasPrefix(pasteEnd, b[j:]) {
						k = j
						break
					}
				}
				text(b[:k])
				p.keep(b[k:])
				return out
			}
			text(b[:i])
			p.pasting, b = false, b[i+len(pasteEnd):]
			continue
		}
		c := b[0]
		switch {
		case c == 0x1b:
			if !complete(b) && len(b) < maxPend {
				p.keep(b)
				return out
			}
			ev, n, paste := escape(b)
			ev.raw = b[:n]
			out = append(out, ev)
			p.pasting, b = paste, b[n:]
			continue
		case c == '\r':
			out = append(out, keyEv{kind: keyEnter, raw: b[:1]})
		case c == 0x7f || c == 0x08:
			out = append(out, keyEv{kind: keyBackspace, raw: b[:1]})
		case c == 0x15:
			out = append(out, keyEv{kind: keyClear, raw: b[:1]})
		case c == 0x03:
			out = append(out, keyEv{kind: keyInterrupt, raw: b[:1]})
		case c == '\n': // ^J: a newline in the input line
			out = append(out, keyEv{kind: keyText, r: '\n', raw: b[:1]})
		case c < 0x20:
			out = append(out, keyEv{kind: keyOther, raw: b[:1]})
		default:
			if !utf8.FullRune(b) && len(b) < utf8.UTFMax {
				p.keep(b)
				return out
			}
			r, n := utf8.DecodeRune(b)
			if r == utf8.RuneError || !unicode.IsPrint(r) {
				out = append(out, keyEv{kind: keyOther, raw: b[:n]})
			} else {
				out = append(out, keyEv{kind: keyText, r: r, raw: b[:n]})
			}
			b = b[n:]
			continue
		}
		b = b[1:]
	}
	return out
}

func (p *inputParser) keep(b []byte) {
	if len(b) > 0 {
		p.pend = append([]byte(nil), b...)
	}
}

// waiting reports whether an unfinished sequence is kept.
func (p *inputParser) waiting() bool { return len(p.pend) > 0 }

// flush ends the kept sequence: a lone Esc is the Esc key; anything else
// unfinished is not a key the person pressed as such.
func (p *inputParser) flush() []keyEv {
	b := p.pend
	p.pend = nil
	switch {
	case len(b) == 0:
		return nil
	case p.pasting:
		return textEvs(b)
	case len(b) == 1 && b[0] == 0x1b:
		return []keyEv{{kind: keyEsc, raw: b}}
	}
	return []keyEv{{kind: keyReport, raw: b}}
}

// textEvs is b as typed (or pasted) characters.
func textEvs(b []byte) []keyEv {
	var out []keyEv
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		out = append(out, keyEv{kind: keyText, r: r, raw: b[:n]})
		b = b[n:]
	}
	return out
}

// isString reports whether c, after Esc, starts a control string a
// terminal answers with: OSC (colours, clipboard), DCS (XTVERSION,
// DECRPSS, XTGETTCAP, DA3), APC (kitty graphics), PM or SOS. Each runs to
// BEL or ST (Esc \).
func isString(c byte) bool { return c == ']' || c == 'P' || c == '_' || c == '^' || c == 'X' }

// stringEnd is the length of the control string at b (b[0] is Esc), or
// -1 while its BEL or ST has not come.
func stringEnd(b []byte) int {
	for i := 2; i < len(b); i++ {
		if b[i] == 0x07 {
			return i + 1
		}
		if b[i] == 0x1b && i+1 < len(b) && b[i+1] == '\\' {
			return i + 2
		}
	}
	return -1
}

// complete reports whether b (b[0] is Esc) holds a whole sequence.
func complete(b []byte) bool {
	if len(b) < 2 {
		return false
	}
	if isString(b[1]) {
		return stringEnd(b) > 0
	}
	switch b[1] {
	case '[':
		if len(b) >= 3 && b[2] == 'M' {
			return len(b) >= 6
		}
		for _, c := range b[2:] {
			if c >= 0x40 && c <= 0x7e {
				return true
			}
		}
		return false
	case 'O':
		return len(b) >= 3
	}
	return utf8.FullRune(b[1:])
}

// escape reads the sequence at b (b[0] is Esc): its event, its length,
// and whether it starts a paste.
func escape(b []byte) (keyEv, int, bool) {
	if len(b) == 1 {
		return keyEv{kind: keyEsc}, 1, false
	}
	if isString(b[1]) { // a terminal's reply to a query, up to BEL or ST
		if n := stringEnd(b); n > 0 {
			return keyEv{kind: keyReport}, n, false
		}
		return keyEv{kind: keyReport}, len(b), false
	}
	switch b[1] {
	case '[':
		return csi(b)
	case 'O': // SS3: F1-F4, arrows in application mode
		return keyEv{kind: keyOther}, min(3, len(b)), false
	}
	_, n := utf8.DecodeRune(b[1:]) // Alt+key
	return keyEv{kind: keyOther}, 1 + n, false
}

// csi classifies ESC [ params final.
func csi(b []byte) (keyEv, int, bool) {
	if len(b) >= 3 && b[2] == 'M' { // X10 mouse: ESC [ M and three bytes
		return keyEv{kind: keyReport}, min(6, len(b)), false
	}
	i := 2
	for i < len(b) && (b[i] < 0x40 || b[i] > 0x7e) {
		i++
	}
	if i == len(b) { // cut off: not a key the person pressed as such
		return keyEv{kind: keyReport}, len(b), false
	}
	params, final, n := string(b[2:i]), b[i], i+1
	switch {
	case params == "200" && final == '~':
		return keyEv{kind: keyReport}, n, true
	case params == "201" && final == '~':
		return keyEv{kind: keyReport}, n, false
	case params == "" && (final == 'I' || final == 'O'): // focus in / out
		return keyEv{kind: keyReport}, n, false
	case params != "" && strings.IndexByte("<=>?", params[0]) >= 0:
		// A private marker: SGR mouse (<), device attributes (? and >
		// c), kitty keyboard flags (? u), DECRQM (? $ y), DECXCPR (? R),
		// XTVERSION-style (> q). Keys never carry one.
		return keyEv{kind: keyReport}, n, false
	case strings.ContainsFunc(params, func(r rune) bool { return r >= 0x20 && r <= 0x2f }):
		// An intermediate byte (ANSI DECRQM $ y, DECRQSS-style): keys
		// never carry one either.
		return keyEv{kind: keyReport}, n, false
	case final == 'R' && strings.Contains(params, ";"): // cursor position report
		return keyEv{kind: keyReport}, n, false
	case final == 'n' || final == 'y' || final == 't':
		return keyEv{kind: keyReport}, n, false // status, mode and window reports
	case final == '_': // win32 input mode: Vk;Sc;Uc;Kd;Cs;Rc
		return win32Key(params), n, false
	}
	return keyEv{kind: keyOther}, n, false
}

// win32Key reads a win32-input-mode key (Windows Terminal / ConPTY).
func win32Key(params string) keyEv {
	f := strings.Split(params, ";")
	num := func(i int) int {
		if i >= len(f) {
			return 0
		}
		v, _ := strconv.Atoi(f[i])
		return v
	}
	if num(3) != 1 { // a key release
		return keyEv{kind: keyReport}
	}
	switch uc := rune(num(2)); {
	case uc == '\r':
		return keyEv{kind: keyEnter}
	case uc == 0x08 || uc == 0x7f:
		return keyEv{kind: keyBackspace}
	case uc == 0x15:
		return keyEv{kind: keyClear}
	case uc == 0x03:
		return keyEv{kind: keyInterrupt}
	case uc == 0x1b:
		return keyEv{kind: keyEsc}
	case uc >= 0x20 && unicode.IsPrint(uc):
		return keyEv{kind: keyText, r: uc}
	case uc == 0 && num(0) >= 0x10 && num(0) <= 0x12: // Shift, Ctrl, Alt alone
		return keyEv{kind: keyReport}
	}
	return keyEv{kind: keyOther}
}
