package modules

import (
	"testing"

	"github.com/mrqwer/cairn/v3/internal/xdg"
)

var dirs = xdg.Dirs{Home: "/h", Config: "/h/.config/cairn", State: "/h/.local/state/cairn", Data: "/h/.local/share/cairn"}

func probe(paths ...string) Probe {
	have := map[string]bool{}
	for _, p := range paths {
		have[p] = true
	}
	return Probe{Dirs: dirs, Exists: func(p string) bool { return have[p] }, Registry: "/h/DevLog/reg.json", GOOS: "linux"}
}

func TestFreshHomeHasNoModule(t *testing.T) {
	s := Detect(nil, probe())
	for _, n := range Names {
		if s.On(n) {
			t.Errorf("%s on in a fresh home", n)
		}
	}
}

func TestDetectedFromOwnState(t *testing.T) {
	for _, tc := range []struct {
		name string
		p    Probe
	}{
		{Host, probe("/etc/cairn")},
		{Host, probe("/var/lib/cairn/host")},
		{Host, probe("/h/.local/state/cairn/host")},
		{Notes, probe("/h/DevLog/reg.json")},
		{Notes, func() Probe { p := probe(); p.ProjectNote = true; return p }()},
		{Hub, probe("/h/.config/cairn/hub")},
		{Knowledge, probe("/h/.local/share/cairn/knowledge")},
		{Knowledge, probe("/h/.local/state/cairn/records")},
		{Knowledge, func() Probe { p := probe(); p.KnowledgeRoot = "~/notes"; return p }()},
		{Nvim, probe("/h/.local/share/cairn/nvim")},
	} {
		s := Detect(nil, tc.p)
		if st := s[tc.name]; !st.On || st.How != "detected" {
			t.Errorf("%s from %+v: %+v", tc.name, tc.p, st)
		}
		for _, n := range Names {
			if n != tc.name && s.On(n) {
				t.Errorf("%s also turned %s on", tc.name, n)
			}
		}
	}
}

func TestSettingWins(t *testing.T) {
	s := Detect(map[string]bool{"host": false, "servers": true}, probe("/etc/cairn"))
	if s.On(Host) || !s.On(Servers) || s[Servers].How != "set" || s[Host].How != "set" {
		t.Fatalf("%+v", s)
	}
}

func TestNilSetIsAllOff(t *testing.T) {
	var s Set
	if s.On(Host) || !All().On(Servers) {
		t.Fatal("nil must be all off, All all on")
	}
}

// TestBaselineV2KeepsWhatV2Showed: an upgraded home keeps host, hub,
// knowledge and nvim with zero steps; [modules] still wins; a fresh one
// does not.
func TestBaselineV2KeepsWhatV2Showed(t *testing.T) {
	p := probe()
	p.Baseline = BaselineV2
	s := Detect(map[string]bool{"nvim": false}, p)
	for _, n := range []string{Host, Hub, Knowledge} {
		if st := s[n]; !st.On || st.How != "kept from v2" {
			t.Errorf("%s: %+v", n, st)
		}
	}
	if s.On(Nvim) || s.On(Notes) || s.On(Servers) {
		t.Errorf("%+v", s)
	}
	p.Baseline = BaselineFresh
	if s := Detect(nil, p); len(s) != 0 {
		t.Errorf("fresh: %+v", s)
	}
}

func TestHostIsLinuxOnly(t *testing.T) {
	p := probe("/etc/cairn")
	p.GOOS = "darwin"
	if Detect(map[string]bool{"host": true}, p).On(Host) {
		t.Fatal("host on darwin")
	}
}
