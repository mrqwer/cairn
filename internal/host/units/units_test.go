package units_test

import (
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/host/units"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/plan"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

func TestCalendar(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{time.Minute, "*:0/1"},
		{5 * time.Minute, "*:0/5"},
		{time.Hour, "hourly"},
		{2 * time.Hour, "0/2:00"},
		{24 * time.Hour, "daily"},
		{15 * time.Minute, "*:0/15"},
		{6 * time.Hour, "0/6:00"},
	}
	for _, c := range cases {
		got, err := units.Calendar(c.d)
		if err != nil || got != c.want {
			t.Errorf("Calendar(%v) = %q, %v; want %q", c.d, got, err, c.want)
		}
	}
	for _, d := range []time.Duration{7 * time.Minute, 90 * time.Second, 5 * time.Hour, 48 * time.Hour, 0} {
		if got, err := units.Calendar(d); err == nil {
			t.Errorf("Calendar(%v) = %q, want an error", d, got)
		}
	}
}

func TestUserTimerAndService(t *testing.T) {
	dir := "/home/u/.config/systemd/user"
	tm := units.UserTimer("disk", dir+"/cairn-x.timer", "cairn: x", "weekly", true, "")
	a := units.UserService("disk", dir+"/cairn-x.service", "cairn: x", []string{"/usr/local/bin/cairn", "host", "x"}, true)
	if a.Kind != plan.WriteFile || a.NeedsRoot || a.Class != inventory.DropIn || a.Policy != "disk" || a.Mode != 0o644 {
		t.Fatalf("service action = %+v", a)
	}
	if a.Path != dir+"/cairn-x.service" || tm.Path != dir+"/cairn-x.timer" {
		t.Fatalf("paths %q %q", a.Path, tm.Path)
	}
	want := "# Managed by cairn host (disk). Do not edit; run \"cairn host ...\"\n" +
		"[Unit]\nDescription=cairn: x\n\n[Service]\nType=oneshot\nExecStart=/usr/local/bin/cairn host x\n" +
		"Nice=19\nIOSchedulingClass=idle\nCPUSchedulingPolicy=idle\n"
	if string(a.Content) != want {
		t.Errorf("service content:\n%s\nwant:\n%s", a.Content, want)
	}
	wantT := "# Managed by cairn host (disk). Do not edit; run \"cairn host ...\"\n" +
		"[Unit]\nDescription=cairn: x\n\n[Timer]\nOnCalendar=weekly\nPersistent=true\n\n[Install]\nWantedBy=timers.target\n"
	if string(tm.Content) != wantT {
		t.Errorf("timer content:\n%s\nwant:\n%s", tm.Content, wantT)
	}
	plain := units.UserService("disk", dir+"/cairn-y.service", "cairn: y", []string{"/bin/y"}, false)
	if strings.Contains(string(plain.Content), "Nice=") {
		t.Errorf("normal-priority service has Nice=: %s", plain.Content)
	}
	e := units.EnableUserUnit("disk", "cairn-x.timer")
	if e.Kind != plan.EnableUnit || !e.UserUnit || e.Unit != "cairn-x.timer" || e.Class != inventory.UnitEnable {
		t.Errorf("enable = %+v", e)
	}
	if got := units.UserEventsPath(xdg.Dirs{State: "/home/u/.local/state/cairn"}); got != "/home/u/.local/state/cairn/host/events.jsonl" {
		t.Errorf("UserEventsPath = %q", got)
	}
}

func TestUserServiceQuotesExecStart(t *testing.T) {
	a := units.UserService("disk", "/u/cairn-q.service", "q", []string{"/opt/my tools/cairn", "a\"b", "50%", "plain"}, false)
	want := `ExecStart="/opt/my tools/cairn" "a\"b" 50%% plain` + "\n"
	if !strings.Contains(string(a.Content), want) {
		t.Errorf("content:\n%s\nwant line %q", a.Content, want)
	}
}
