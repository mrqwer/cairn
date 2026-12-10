package view_test

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/view"
	"github.com/mrqwer/cairn/internal/view/viewtest"
)

func hostFixture() view.HostPlanJSON {
	return view.HostPlanJSON{
		Sleep: []view.SettingJSON{{Key: "host.sleep.hibernate_after", Value: "15min"}, {Key: "host.sleep.lid", Value: "suspend-then-hibernate"}},
		Root: []view.HostActionJSON{
			{Kind: "WriteFile", Path: "/etc/systemd/sleep.conf.d/10-cairn.conf", Content: "# managed by cairn host\n[Sleep]\nHibernateDelaySec=15min\n", NeedsRoot: true, Pending: true},
			{Kind: "WriteFile", Path: "/etc/already.conf", Content: "same\n", NeedsRoot: true},
			{Kind: "EnableUnit", Unit: "nvidia-suspend.service", NeedsRoot: true, Pending: true},
		},
		Blockers: []string{},
	}
}

func TestHostApplyHandoffWebShow(t *testing.T) {
	f := &viewtest.Fake{Host: hostFixture(), DoctorRes: []view.DoctorResult{
		{ID: "sleep.swap.present", Title: "Swap file present", Status: "ok", Evidence: "16 GiB at /swapfile"},
		{ID: "gpu.nvidia.units", Title: "NVIDIA services", Status: "warn", Evidence: "not enabled", Fix: "cairn host apply"}}}
	s := load(t, f, view.ScreenHost, view.Params{})
	a, ok := actionByID(s.Actions, "host.apply")
	if !ok || a.Command() != "cairn host apply" || a.Mode != view.ModeHandoff || a.Web != view.ModeShow || a.Key != "a" || a.WebArgv() != nil {
		t.Fatalf("host apply %+v", a)
	}
	if s.Detail == nil {
		t.Fatal("no sleep policy")
	}
	fields := map[string]string{}
	for _, fl := range s.Detail.Fields {
		fields[fl.Label] = fl.Value
	}
	if fields["host.sleep.hibernate_after"] != "15min" || fields["host.sleep.lid"] != "suspend-then-hibernate" {
		t.Fatalf("sleep fields %v", fields)
	}
	var files []view.Section
	for _, sec := range s.Detail.Sections {
		if sec.Code {
			files = append(files, sec)
		}
	}
	if len(files) != 1 || files[0].Title != "/etc/systemd/sleep.conf.d/10-cairn.conf" || files[0].Lines[2] != "HibernateDelaySec=15min" {
		t.Fatalf("files %+v", files)
	}
	head := s.Detail.Sections[0]
	if head.Title != "Files cairn would write" {
		t.Fatalf("files header %+v", head)
	}
	// Checks run only when asked.
	if f.Calls("Doctor") != 0 || len(s.Rows) != 0 {
		t.Fatalf("host checks ran on entry: %d", f.Calls("Doctor"))
	}
	s = load(t, f, view.ScreenHost, view.Params{Fetch: true})
	if f.Calls("Doctor") != 1 || len(s.Rows) != 2 {
		t.Fatalf("checks %+v", s.Rows)
	}
	r := s.Rows[1]
	if r.Cells[0] != "NVIDIA services" || r.State != (view.State{Word: "warn", Tone: view.ToneWarn}) || r.Sub != "not enabled · fix: cairn host apply" {
		t.Fatalf("check row %+v", r)
	}
}

func TestHostBlockersAreProblems(t *testing.T) {
	h := hostFixture()
	h.Blockers = []string{"Swap file present — cairn host swap"}
	h.Stale = true
	s := load(t, &viewtest.Fake{Host: h}, view.ScreenHost, view.Params{})
	var msgs []string
	for _, p := range s.Problems {
		msgs = append(msgs, p.Msg+" | "+p.Fix)
	}
	got := strings.Join(msgs, "\n")
	if !strings.Contains(got, "hibernation will be refused at sleep entry until: Swap file present — cairn host swap") ||
		!strings.Contains(got, "cairn host apply") {
		t.Fatalf("problems\n%s", got)
	}
}
