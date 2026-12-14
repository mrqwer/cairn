package term

import (
	"reflect"
	"testing"
	"time"
)

func TestDecoderCorpus(t *testing.T) {
	t0 := time.Unix(1000, 0)
	type step struct {
		in    string
		after time.Duration // feed time offset from t0
	}
	cases := []struct {
		name  string
		steps []step
		flush time.Duration // when > 0, Flush at t0+flush after feeding
		want  []Key
	}{
		{"csi up", []step{{"\x1b[A", 0}}, 0, []Key{{Code: KeyUp}}},
		{"ss3 up", []step{{"\x1bOA", 0}}, 0, []Key{{Code: KeyUp}}},
		{"arrows", []step{{"\x1b[B\x1b[C\x1b[D", 0}}, 0, []Key{{Code: KeyDown}, {Code: KeyRight}, {Code: KeyLeft}}},
		{"backtab", []step{{"\x1b[Z", 0}}, 0, []Key{{Code: KeyBacktab}}},
		{"pgup", []step{{"\x1b[5~", 0}}, 0, []Key{{Code: KeyPgUp}}},
		{"pgdn delete", []step{{"\x1b[6~\x1b[3~", 0}}, 0, []Key{{Code: KeyPgDn}, {Code: KeyDelete}}},
		{"csi home", []step{{"\x1b[H", 0}}, 0, []Key{{Code: KeyHome}}},
		{"csi end", []step{{"\x1b[F", 0}}, 0, []Key{{Code: KeyEnd}}},
		{"tilde home", []step{{"\x1b[1~", 0}}, 0, []Key{{Code: KeyHome}}},
		{"tilde end", []step{{"\x1b[4~", 0}}, 0, []Key{{Code: KeyEnd}}},
		{"modified arrow", []step{{"\x1b[1;5A", 0}}, 0, []Key{{Code: KeyUp}}},
		{"split utf8", []step{{"\xe8", 0}, {"\xaa\x9e", time.Millisecond}}, 0, []Key{{Code: KeyRune, Rune: '語'}}},
		{"lone esc", []step{{"\x1b", 0}}, 30 * time.Millisecond, []Key{{Code: KeyEsc}}},
		{"esc then late key", []step{{"\x1b", 0}, {"a", 30 * time.Millisecond}}, 0, []Key{{Code: KeyEsc}, {Code: KeyRune, Rune: 'a'}}},
		{"alt a", []step{{"\x1b", 0}, {"a", 5 * time.Millisecond}}, 0, []Key{{Code: KeyRune, Rune: 'a', Alt: true}}},
		{"paste", []step{{"\x1b[200~ab\x1b[31mc\r\n\x1b[201~", 0}}, 0, []Key{{Code: KeyPaste, Paste: "abc"}}},
		{"invalid byte", []step{{"\xff", 0}}, 0, []Key{{Code: KeyRune, Rune: 0xfffd}}},
		{"controls", []step{{"\r\t\x7f\x03\x1a\x0c\x01", 0}}, 0, []Key{{Code: KeyEnter}, {Code: KeyTab}, {Code: KeyBackspace}, {Code: KeyCtrlC}, {Code: KeyCtrlZ}, {Code: KeyCtrlL}}},
		{"ctrl keys", []step{{"\x04\x15\x10\x0e\x12\x1f", 0}}, 0, []Key{{Code: KeyCtrlD}, {Code: KeyCtrlU}, {Code: KeyCtrlP}, {Code: KeyCtrlN}, {Code: KeyCtrlR}, {Code: KeyCtrlSlash}}},
		{"esc esc", []step{{"\x1b\x1b", 0}}, 30 * time.Millisecond, []Key{{Code: KeyEsc}, {Code: KeyEsc}}},
		{"pending csi not flushed early", []step{{"\x1b[", 0}}, 10 * time.Millisecond, nil},
		{"unknown csi dropped", []step{{"\x1b[99xq", 0}}, 0, []Key{{Code: KeyRune, Rune: 'q'}}},
	}
	for _, c := range cases {
		for _, split := range []bool{false, true} {
			name := c.name
			if split {
				name += "/bytewise"
			}
			t.Run(name, func(t *testing.T) {
				var d Decoder
				var got []Key
				for _, s := range c.steps {
					now := t0.Add(s.after)
					if split {
						for i := 0; i < len(s.in); i++ {
							got = append(got, d.Feed([]byte{s.in[i]}, now)...)
						}
					} else {
						got = append(got, d.Feed([]byte(s.in), now)...)
					}
				}
				if c.flush > 0 {
					got = append(got, d.Flush(t0.Add(c.flush))...)
				}
				if !reflect.DeepEqual(got, c.want) {
					t.Errorf("got %+v, want %+v", got, c.want)
				}
			})
		}
	}
}

func TestDecoderPasteBounded(t *testing.T) {
	var d Decoder
	now := time.Unix(0, 0)
	d.Feed([]byte("\x1b[200~"), now)
	chunk := make([]byte, 64<<10)
	for i := range chunk {
		chunk[i] = 'x'
	}
	for i := 0; i < 40; i++ {
		d.Feed(chunk, now)
	}
	keys := d.Feed([]byte("\x1b[201~"), now)
	if len(keys) != 1 || keys[0].Code != KeyPaste || len(keys[0].Paste) != maxPaste {
		t.Fatalf("paste of %d bytes, want %d", len(keys[0].Paste), maxPaste)
	}
}

func TestDecoderPendingDeadline(t *testing.T) {
	var d Decoder
	now := time.Unix(0, 0)
	if _, ok := d.Deadline(); ok {
		t.Fatal("deadline with nothing pending")
	}
	d.Feed([]byte("\x1b"), now)
	if dl, ok := d.Deadline(); !ok || !dl.Equal(now.Add(EscTimeout)) {
		t.Fatalf("deadline %v %v", dl, ok)
	}
}

func TestDecoderUnterminatedPasteTimesOut(t *testing.T) {
	t0 := time.Unix(0, 0)
	var d Decoder
	if got := d.Feed([]byte("\x1b[200~ab\x1b[20"), t0); got != nil {
		t.Fatalf("keys before the end %+v", got)
	}
	if dl, ok := d.Deadline(); !ok || !dl.Equal(t0.Add(PasteTimeout)) {
		t.Fatalf("paste deadline %v %v", dl, ok)
	}
	if got := d.Flush(t0.Add(PasteTimeout / 2)); got != nil {
		t.Fatalf("paste ended early: %+v", got)
	}
	got := d.Flush(t0.Add(PasteTimeout))
	want := []Key{{Code: KeyPaste, Paste: "ab"}} // the cut-off escape is stripped by SafeLine
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	got = d.Feed([]byte("\x03q"), t0.Add(3*PasteTimeout))
	want = []Key{{Code: KeyCtrlC}, {Code: KeyRune, Rune: 'q'}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("after the paste: got %+v, want %+v", got, want)
	}

	// A late Feed ends the stale paste itself, then decodes normally.
	var e Decoder
	e.Feed([]byte("\x1b[200~xy"), t0)
	e.Feed([]byte("z"), t0.Add(PasteTimeout/2)) // still pasting: the idle clock restarts
	got = e.Feed([]byte("\x03"), t0.Add(PasteTimeout/2+PasteTimeout))
	want = []Key{{Code: KeyPaste, Paste: "xyz"}, {Code: KeyCtrlC}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("late feed: got %+v, want %+v", got, want)
	}
}
