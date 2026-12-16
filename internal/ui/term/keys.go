package term

import (
	"bytes"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mrqwer/cairn/v3/internal/ui"
)

// KeyCode says which key a Key is; KeyRune keys carry the rune.
type KeyCode int

const (
	KeyRune KeyCode = iota
	KeyEnter
	KeyEsc
	KeyTab
	KeyBacktab
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyHome
	KeyEnd
	KeyPgUp
	KeyPgDn
	KeyBackspace
	KeyDelete
	KeyCtrlC
	KeyCtrlZ
	KeyCtrlL
	KeyCtrlD
	KeyCtrlU
	KeyCtrlP
	KeyCtrlN
	KeyCtrlR
	KeyCtrlSlash
	KeyPaste
)

// Key is one decoded key press, or one bracketed paste (Code KeyPaste,
// with the pasted text made one safe line).
type Key struct {
	Code  KeyCode
	Rune  rune
	Alt   bool
	Paste string
}

// EscTimeout is how long a lone Esc waits for the rest of a sequence
// before it counts as the Esc key.
const EscTimeout = 25 * time.Millisecond

// PasteTimeout ends a bracketed paste whose end marker never came: after
// this long without input, what was collected is delivered as the paste
// and decoding goes back to keys, so Ctrl-C works again.
const PasteTimeout = 2 * time.Second

const (
	maxSeq   = 32      // an unfinished CSI longer than this is dropped
	maxPaste = 1 << 20 // pasted bytes kept; the rest of a paste is dropped
)

var (
	pasteStart = "200"
	pasteEnd   = []byte("\x1b[201~")
)

// Decoder turns terminal input bytes into keys. Reads may split a sequence
// or a UTF-8 rune anywhere; the decoder keeps the unfinished tail until
// the next Feed, or until Flush finds it older than EscTimeout.
type Decoder struct {
	buf   []byte
	since time.Time // when the pending tail started
	paste bool
	pbuf  []byte
}

// Feed decodes b, read at now, and returns the keys it completes.
func (d *Decoder) Feed(b []byte, now time.Time) []Key {
	var keys []Key
	switch {
	case d.paste && now.Sub(d.since) >= PasteTimeout:
		keys = d.endPaste()
	case len(d.buf) > 0 && !d.paste && now.Sub(d.since) >= EscTimeout:
		keys = d.expire()
	}
	if len(d.buf) == 0 {
		d.since = now
	}
	d.buf = append(d.buf, b...)
	before := len(d.buf)
	keys = append(keys, d.parse()...)
	if len(d.buf) != before || d.paste { // a paste times out when idle
		d.since = now
	}
	return keys
}

// Flush resolves a pending tail once it is EscTimeout old: a lone Esc is
// the Esc key, Esc + '[' or 'O' is Alt with that rune, and an unfinished
// rune is U+FFFD. A paste without its end marker ends once it has been
// idle for PasteTimeout. Before then Flush returns nil.
func (d *Decoder) Flush(now time.Time) []Key {
	if dl, ok := d.Deadline(); !ok || now.Before(dl) {
		return nil
	}
	if d.paste {
		return d.endPaste()
	}
	return d.expire()
}

// Deadline reports when Flush will have something to resolve.
func (d *Decoder) Deadline() (time.Time, bool) {
	switch {
	case d.paste:
		return d.since.Add(PasteTimeout), true
	case len(d.buf) > 0:
		return d.since.Add(EscTimeout), true
	}
	return time.Time{}, false
}

// endPaste delivers an unterminated paste with what it collected.
func (d *Decoder) endPaste() []Key {
	d.addPaste(d.buf)
	k := Key{Code: KeyPaste, Paste: ui.SafeLine(string(d.pbuf))}
	d.buf, d.paste, d.pbuf = nil, false, nil
	return []Key{k}
}

func (d *Decoder) expire() []Key {
	buf := d.buf
	d.buf = d.buf[:0]
	switch {
	case buf[0] != 0x1b:
		return []Key{{Code: KeyRune, Rune: utf8.RuneError}}
	case len(buf) == 1:
		return []Key{{Code: KeyEsc}}
	case len(buf) == 2 && (buf[1] == '[' || buf[1] == 'O'):
		return []Key{{Code: KeyRune, Rune: rune(buf[1]), Alt: true}}
	case buf[1] >= 0x80:
		return []Key{{Code: KeyRune, Rune: utf8.RuneError, Alt: true}}
	}
	return nil // an unfinished sequence: dropped
}

// parse consumes every complete key at the front of d.buf.
func (d *Decoder) parse() []Key {
	var keys []Key
	for len(d.buf) > 0 {
		if d.paste {
			if !d.parsePaste(&keys) {
				break
			}
			continue
		}
		k, n, emit := d.next()
		if n == 0 {
			break
		}
		d.buf = d.buf[n:]
		if emit {
			keys = append(keys, k)
		}
	}
	if len(d.buf) == 0 {
		d.buf = nil
	}
	return keys
}

// parsePaste moves paste content out of d.buf and reports whether it found
// the end of the paste.
func (d *Decoder) parsePaste(keys *[]Key) bool {
	if i := bytes.Index(d.buf, pasteEnd); i >= 0 {
		d.addPaste(d.buf[:i])
		*keys = append(*keys, Key{Code: KeyPaste, Paste: ui.SafeLine(string(d.pbuf))})
		d.buf = d.buf[i+len(pasteEnd):]
		d.paste, d.pbuf = false, nil
		return true
	}
	keep := min(len(d.buf), len(pasteEnd)-1) // a split end marker
	d.addPaste(d.buf[:len(d.buf)-keep])
	d.buf = append(d.buf[:0], d.buf[len(d.buf)-keep:]...)
	return false
}

func (d *Decoder) addPaste(b []byte) {
	room := maxPaste - len(d.pbuf)
	d.pbuf = append(d.pbuf, b[:min(room, len(b))]...)
}

// next decodes the key at the front of d.buf. n is the bytes it takes, 0
// when the key is not complete yet; emit is false for bytes that are no key.
func (d *Decoder) next() (k Key, n int, emit bool) {
	b := d.buf
	if b[0] != 0x1b {
		return plainKey(b)
	}
	if len(b) == 1 {
		return Key{}, 0, false
	}
	switch b[1] {
	case '[':
		return d.csi(b)
	case 'O':
		if len(b) < 3 {
			return Key{}, 0, false
		}
		k, ok := ss3Key(b[2])
		return k, 3, ok
	case 0x1b:
		return Key{Code: KeyEsc}, 1, true
	}
	k, n, emit = plainKey(b[1:])
	if n == 0 {
		return Key{}, 0, false
	}
	k.Alt = true
	return k, n + 1, emit
}

// csi decodes ESC [ params final.
func (d *Decoder) csi(b []byte) (Key, int, bool) {
	i := 2
	for ; i < len(b); i++ {
		c := b[i]
		switch {
		case c >= 0x20 && c <= 0x3f: // parameters and intermediates
			continue
		case c >= 0x40 && c <= 0x7e:
			params := string(b[2:i])
			if c == '~' && params == pasteStart {
				d.paste = true
				return Key{}, i + 1, false
			}
			k, ok := csiKey(params, c)
			return k, i + 1, ok
		}
		return Key{}, i, false // malformed: drop what came before c
	}
	if len(b) >= maxSeq {
		return Key{}, len(b), false
	}
	return Key{}, 0, false
}

func csiKey(params string, final byte) (Key, bool) {
	fields := strings.Split(params, ";")
	k := Key{}
	if len(fields) > 1 {
		if m, err := strconv.Atoi(fields[1]); err == nil && (m-1)&2 != 0 {
			k.Alt = true
		}
	}
	switch final {
	case 'A':
		k.Code = KeyUp
	case 'B':
		k.Code = KeyDown
	case 'C':
		k.Code = KeyRight
	case 'D':
		k.Code = KeyLeft
	case 'H':
		k.Code = KeyHome
	case 'F':
		k.Code = KeyEnd
	case 'Z':
		k.Code = KeyBacktab
	case '~':
		switch fields[0] {
		case "1", "7":
			k.Code = KeyHome
		case "4", "8":
			k.Code = KeyEnd
		case "5":
			k.Code = KeyPgUp
		case "6":
			k.Code = KeyPgDn
		case "3":
			k.Code = KeyDelete
		default:
			return Key{}, false
		}
	default:
		return Key{}, false
	}
	return k, true
}

var ss3Codes = map[byte]KeyCode{'A': KeyUp, 'B': KeyDown, 'C': KeyRight, 'D': KeyLeft, 'H': KeyHome, 'F': KeyEnd, 'M': KeyEnter}

func ss3Key(c byte) (Key, bool) {
	code, ok := ss3Codes[c]
	return Key{Code: code}, ok
}

// plainKey decodes a control byte or one UTF-8 rune.
func plainKey(b []byte) (Key, int, bool) {
	switch c := b[0]; c {
	case '\r', '\n':
		return Key{Code: KeyEnter}, 1, true
	case '\t':
		return Key{Code: KeyTab}, 1, true
	case 0x7f, 0x08:
		return Key{Code: KeyBackspace}, 1, true
	case 0x03:
		return Key{Code: KeyCtrlC}, 1, true
	case 0x1a:
		return Key{Code: KeyCtrlZ}, 1, true
	case 0x0c:
		return Key{Code: KeyCtrlL}, 1, true
	case 0x04:
		return Key{Code: KeyCtrlD}, 1, true
	case 0x15:
		return Key{Code: KeyCtrlU}, 1, true
	case 0x10:
		return Key{Code: KeyCtrlP}, 1, true
	case 0x0e:
		return Key{Code: KeyCtrlN}, 1, true
	case 0x12:
		return Key{Code: KeyCtrlR}, 1, true
	case 0x1f: // Ctrl-/ (and Ctrl-_) on most terminals
		return Key{Code: KeyCtrlSlash}, 1, true
	default:
		if c < 0x20 {
			return Key{}, 1, false
		}
	}
	if !utf8.FullRune(b) {
		return Key{}, 0, false
	}
	r, n := utf8.DecodeRune(b)
	if isControl(r) { // C1 encoded in UTF-8
		return Key{}, n, false
	}
	return Key{Code: KeyRune, Rune: r}, n, true
}
