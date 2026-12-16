package view

import (
	"encoding/json"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/doctor"
)

func TestDoctorJSONStatusWords(t *testing.T) {
	rs := []doctor.Result{
		{ID: "a", Title: "A", Status: doctor.OK, Evidence: "fine"},
		{ID: "b", Title: "B", Status: doctor.Warn, Evidence: "hm", Fix: "do x"},
		{ID: "c", Title: "C", Status: doctor.Crit},
		{ID: "d", Title: "D", Status: doctor.Skip},
		{ID: "e", Title: "E", Status: doctor.Unknown},
	}
	got := DoctorJSON(rs)
	// The words are the CLI's, byte for byte (the JSON goldens pin them).
	want := []string{"ok", "warn", "CRIT", "skip", "?"}
	for i, w := range want {
		if got[i].Status != w || got[i].ID != rs[i].ID || got[i].Title != rs[i].Title {
			t.Fatalf("%d: %+v, want status %q", i, got[i], w)
		}
	}
	b, err := json.Marshal(got[1])
	if err != nil {
		t.Fatal(err)
	}
	if s := string(b); s != `{"id":"b","title":"B","status":"warn","evidence":"hm","fix":"do x"}` {
		t.Fatalf("field names or order changed: %s", s)
	}
	if b, _ := json.Marshal(DoctorJSON(nil)); string(b) != "[]" {
		t.Fatalf("no results → %s, want []", b)
	}
}
