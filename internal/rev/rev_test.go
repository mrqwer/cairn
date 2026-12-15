package rev

import "testing"

func TestOf(t *testing.T) {
	a, b := Of([]byte("x")), Of([]byte("y"))
	if len(a) != 16 || !Valid(a) || a == b || Of([]byte("x")) != a {
		t.Fatalf("Of: %q %q", a, b)
	}
}

func TestValid(t *testing.T) {
	for s, want := range map[string]bool{"0af3": true, "": false, "-x": false, "AF": false, "a,b": false} {
		if Valid(s) != want {
			t.Errorf("Valid(%q) = %v", s, !want)
		}
	}
}
