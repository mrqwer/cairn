package desk

import (
	"encoding/json"
	"strings"
	"testing"
)

func newLogSession() *session {
	return &session{wake: make(chan struct{}), pending: map[string]entry{}}
}

// TestLogDropsOldestWithMarker: past the entry or byte cap the oldest
// entries go, and the log then starts with a "dropped" marker that says
// how many.
func TestLogDropsOldestWithMarker(t *testing.T) {
	oldN, oldB := maxLog, maxLogBytes
	maxLog, maxLogBytes = 10, 1000
	t.Cleanup(func() { maxLog, maxLogBytes = oldN, oldB })

	s := newLogSession()
	for range 25 {
		s.add(entry{Kind: "text", Text: "x"})
	}
	got, _, _ := s.since(0)
	if len(got) > maxLog || got[0].Kind != "dropped" || !strings.Contains(got[0].Text, "events dropped") ||
		got[len(got)-1].Seq != 25 {
		t.Fatalf("log = %+v", got)
	}
	for i := 1; i < len(got); i++ {
		if got[i].Seq <= got[i-1].Seq {
			t.Fatalf("seq not increasing: %+v", got)
		}
	}
	// a reader that is already past the marker sees only new entries
	if after, _, _ := s.since(25); len(after) != 0 {
		t.Errorf("since(25) = %+v", after)
	}

	s = newLogSession()
	for range 5 {
		s.add(entry{Kind: "text", Text: strings.Repeat("y", 400)})
	}
	got, _, _ = s.since(0)
	total := 0
	for _, e := range got {
		total += e.size()
	}
	if total > maxLogBytes || got[0].Kind != "dropped" || got[len(got)-1].Seq != 5 {
		t.Fatalf("byte cap: total %d, log %+v", total, got)
	}
}

// TestLogTruncatesHugeEntries: one entry never holds more than maxEntry;
// a huge tool input becomes a JSON string saying it was cut.
func TestLogTruncatesHugeEntries(t *testing.T) {
	s := newLogSession()
	big, _ := json.Marshal(map[string]string{"command": strings.Repeat("z", 2*maxEntry)})
	s.add(entry{Kind: "approval", Text: strings.Repeat("t", 2*maxEntry), Input: big})
	got, _, _ := s.since(0)
	e := got[len(got)-1]
	if len(e.Text) > maxEntry+100 || !strings.HasSuffix(e.Text, "(truncated)") {
		t.Errorf("text len %d", len(e.Text))
	}
	var str string
	if len(e.Input) > maxEntry+200 || json.Unmarshal(e.Input, &str) != nil || !strings.Contains(str, "truncated") {
		t.Errorf("input len %d: %.80s", len(e.Input), e.Input)
	}
}
