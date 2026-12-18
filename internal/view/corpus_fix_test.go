package view

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/doctor"
)

const ctlText = "a\x1b[31mb\x1b]52;c;eA==\x07c\u202ed\x00e\xff"

func hasControl(s string) bool {
	return strings.ContainsAny(s, "\x1b\x07\x00\u202e\u009b")
}

// TestConversationsStripControls: agents ls --json (and /api/v1/
// conversations) carry a record's free text without control characters,
// bidi controls or invalid UTF-8.
func TestConversationsStripControls(t *testing.T) {
	e := testEnv(t)
	if err := AgentStore(e.Dirs, e.Root).Put(conv.Conversation{ID: "01CTL", Tool: "fake", Name: ctlText, Purpose: ctlText,
		Tags: []string{ctlText}, Profile: ctlText, State: conv.StateIdle}); err != nil {
		t.Fatal(err)
	}
	rows, err := Conversations(e, conv.Filter{})
	if err != nil || len(rows) != 1 {
		t.Fatalf("%v %v", rows, err)
	}
	r := rows[0]
	for _, s := range []string{r.Name, r.Purpose, r.Tags[0], r.Profile} {
		if hasControl(s) || !strings.Contains(s, "a") || !strings.Contains(s, "e") {
			t.Errorf("%q", s)
		}
	}
	if r.ID != "01CTL" || r.Tool != "fake" {
		t.Fatalf("%+v", r)
	}
}

// TestDoctorJSONStripsControls: a check's title, evidence (a file name,
// a tool's output) and fix reach JSON and the screens as one safe line.
func TestDoctorJSONStripsControls(t *testing.T) {
	got := DoctorJSON([]doctor.Result{{ID: "x", Title: ctlText, Status: doctor.Warn, Evidence: ctlText + "\nmore", Fix: ctlText}})[0]
	for _, s := range []string{got.Title, got.Evidence, got.Fix} {
		if hasControl(s) || strings.Contains(s, "\n") || !strings.Contains(s, "a") {
			t.Errorf("%q", s)
		}
	}
	if plain := DoctorJSON([]doctor.Result{{ID: "y", Title: "T", Evidence: "16 GiB at /swapfile", Fix: "cairn doctor"}})[0]; plain.Evidence != "16 GiB at /swapfile" ||
		plain.Fix != "cairn doctor" || plain.Title != "T" {
		t.Fatalf("plain text changed: %+v", plain)
	}
}
