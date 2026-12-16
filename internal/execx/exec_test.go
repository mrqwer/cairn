package execx_test

import (
	"testing"

	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/execx"
)

func TestExecFlushesBusFirst(t *testing.T) {
	rt := t.TempDir()
	events.SetRuntime(func() (string, error) { return rt, nil })
	t.Cleanup(func() { events.SetRuntime(func() (string, error) { return "", nil }) })
	events.Note(events.ChangeWindow, "api")
	var seen []events.Change
	defer execx.SetExecForTest(func(string, []string, []string) error {
		seen, _, _ = events.Since(rt, 0)
		return nil
	})()
	if err := execx.Exec("/bin/true", []string{"true"}, nil); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].Kind != events.ChangeWindow || seen[0].IDs[0] != "api" {
		t.Fatalf("at exec the bus held %+v", seen)
	}
}
