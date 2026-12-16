package view_test

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/plan"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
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
	s := load(t, f, view.ScreenHost, view.Params{Fetch: true})
	a, ok := actionByID(s.Actions, "host.apply")
	if !ok || a.Command() != "cairn host apply" || a.Mode != view.ModeHandoff || a.Web != view.ModeShow || a.Key != "" || a.WebArgv() != nil {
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
	if head := s.Detail.Sections[0]; head.Title != "Files cairn would write" {
		t.Fatalf("files header %+v", head)
	}
	if f.Calls("Doctor") != 1 || f.Calls("HostPlan") != 1 || len(s.Rows) != 2 {
		t.Fatalf("checks %+v", s.Rows)
	}
	r := s.Rows[1]
	if r.Cells[0] != "NVIDIA services" || r.State != (view.State{Word: "warn", Tone: view.ToneWarn}) || r.Sub != "not enabled · fix: cairn host apply" {
		t.Fatalf("check row %+v", r)
	}
}

// TestHostNoProbeWithoutFetch: the host plan detects the machine and runs
// the sleep checks, so on a plain load (a poller's reload) neither it nor
// the checks run: the sleep policy comes from the settings, and no file or
// blocker is shown until the user asks.
func TestHostNoProbeWithoutFetch(t *testing.T) {
	h := hostFixture()
	h.Blockers = []string{"Swap file present — cairn host swap"}
	f := &viewtest.Fake{Host: h, DoctorRes: []view.DoctorResult{{ID: "sleep.x", Title: "X", Status: "CRIT"}},
		SettingList: []view.SettingJSON{{Key: "host.sleep.hibernate_after", Value: "15min"}, {Key: "knowledge.root", Value: "~/n"}}}
	s := load(t, f, view.ScreenHost, view.Params{})
	if f.Calls("HostPlan") != 0 || f.Calls("Doctor") != 0 {
		t.Fatalf("probes ran without fetch: plan %d doctor %d", f.Calls("HostPlan"), f.Calls("Doctor"))
	}
	if len(s.Problems) != 0 || len(s.Rows) != 0 || s.Empty != "Checks have not run in this session. Run them: cairn doctor host" {
		t.Fatalf("screen without fetch %+v", s)
	}
	if s.Detail == nil || len(s.Detail.Fields) != 1 || s.Detail.Fields[0] != (view.Field{Label: "host.sleep.hibernate_after", Value: "15min"}) {
		t.Fatalf("sleep policy %+v", s.Detail)
	}
	for _, sec := range s.Detail.Sections {
		if sec.Code {
			t.Fatalf("files shown without fetch: %+v", sec)
		}
	}
	if s.Detail.Sections[0].Lines[0] != "The files depend on this machine; they are worked out when the checks run. See them: cairn host plan" {
		t.Fatalf("files note %+v", s.Detail.Sections[0])
	}
	if a, ok := actionByID(s.Actions, "host.apply"); !ok || a.Mode != view.ModeHandoff {
		t.Fatalf("apply %+v", a)
	}
}

func TestHostBlockersAreProblems(t *testing.T) {
	h := hostFixture()
	h.Blockers = []string{"Swap file present — cairn host swap"}
	h.Stale = true
	s := load(t, &viewtest.Fake{Host: h}, view.ScreenHost, view.Params{Fetch: true})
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

// TestHostActionsSanitiseBeforeRedact: an escape inside a token in a
// file body must not hide it from Redact and rebuild it once removed.
func TestHostActionsSanitiseBeforeRedact(t *testing.T) {
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	split := tok[:2] + "\x1b[0m" + tok[2:]
	got := view.HostActions([]plan.Action{{Kind: plan.WriteFile, Path: "/etc/x", Content: []byte("see " + split + " here\n")}})
	if strings.Contains(got[0].Content, tok) || strings.Contains(got[0].Content, "\x1b") {
		t.Fatalf("content %q", got[0].Content)
	}
}
