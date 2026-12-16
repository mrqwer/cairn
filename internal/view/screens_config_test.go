package view_test

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/viewtest"
)

func TestHubToneTable(t *testing.T) {
	want := map[string]view.Tone{
		"in-sync": view.ToneOK, "pending": view.ToneInfo, "unsupported": view.ToneIdle,
		"malformed": view.ToneCrit, "outside-roots": view.ToneCrit,
		"edited": view.ToneWarn, "missing": view.ToneWarn, "conflict": view.ToneWarn, "untrusted": view.ToneWarn,
		"proposed": view.ToneWarn, "read-only": view.ToneWarn, "symlinked": view.ToneWarn, "too-large": view.ToneWarn,
		// Beyond the 13 of spec §5.5: warn, shown verbatim.
		"base-missing": view.ToneWarn, "native-mismatch": view.ToneWarn, "raced": view.ToneWarn, "changed": view.ToneWarn,
		"some-new-word": view.ToneWarn,
	}
	for w, tone := range want {
		if got := view.HubTone(w); got != tone {
			t.Errorf("%s: %s want %s", w, got, tone)
		}
	}
	// The words are shown verbatim as pills.
	h := view.HubState{Report: confighub.Report{Items: []confighub.ItemReport{{ID: "mcp.github", Kind: "mcp", Layer: "user", Source: "hub.toml:3",
		Renderings: []confighub.Rendering{{Tool: "claude", State: "native-mismatch"}, {Tool: "codex", State: "in-sync"}}}}}}
	s := load(t, &viewtest.Fake{HubData: h}, view.ScreenConfig, view.Params{})
	if len(s.Rows) != 1 || s.Rows[0].ID != "mcp.github" || s.Title != "Agent config" {
		t.Fatalf("rows %+v", s.Rows)
	}
	var pills []string
	for _, p := range s.Rows[0].Pills {
		pills = append(pills, p.Label+"="+string(p.State.Tone))
	}
	if strings.Join(pills, ",") != "claude native-mismatch=warn,codex in-sync=ok" || s.Rows[0].State.Tone != view.ToneWarn {
		t.Fatalf("pills %v state %+v", pills, s.Rows[0].State)
	}
	// A corrupt inventory is a crit problem with its fix, not a row.
	h.InventoryCorrupt = true
	s = load(t, &viewtest.Fake{HubData: h}, view.ScreenConfig, view.Params{})
	found := false
	for _, p := range s.Problems {
		if p.Crit && p.Fix == "cairn config doctor" {
			found = true
		}
	}
	if !found || len(s.Rows) != 1 {
		t.Fatalf("corrupt inventory problems %+v rows %d", s.Problems, len(s.Rows))
	}
}

func hubFixture() view.HubState {
	return view.HubState{Report: confighub.Report{Items: []confighub.ItemReport{{ID: "mcp.srv", Kind: "mcp", Layer: "user", Source: "hub.toml:6",
		Renderings: []confighub.Rendering{{Tool: "codex", Scope: "user", Path: "/h/.codex/config.toml", Key: "mcp_servers.srv", Ownership: "entry",
			State: "untrusted", Executable: true, Diff: "--- a\n+++ b\n+ x\n", Fix: "cairn config trust mcp.srv"}}}}}}
}

func TestTrustActionWebShowWithPreview(t *testing.T) {
	s := load(t, &viewtest.Fake{HubData: hubFixture()}, view.ScreenConfig, view.Params{ID: "mcp.srv"})
	a, ok := actionByID(s.Rows[0].Actions, "config.trust")
	if !ok || a.Key != "" || a.Command() != "cairn config trust mcp.srv" || a.Mode != view.ModeHandoff || a.Web != view.ModeShow ||
		strings.Join(a.Preview, " ") != "config trust mcp.srv --preview --json" {
		t.Fatalf("trust %+v %v", a, ok)
	}
	if a.WebArgv() != nil {
		t.Fatalf("trust is never run from the web: %v", a.WebArgv())
	}
	if _, ok := actionByID(s.Rows[0].Actions, "config.untrust"); ok {
		t.Fatalf("an untrusted item offers untrust: %+v", s.Rows[0].Actions)
	}
	d, ok := actionByID(s.Rows[0].Actions, "config.diff")
	if !ok || d.Command() != "cairn config diff mcp.srv" || d.Mode != view.ModeRead || d.Web != view.ModeRead || d.Key != "" {
		t.Fatalf("diff %+v", d)
	}
	ad, ok := actionByID(s.Actions, "config.adopt")
	if !ok || ad.Command() != "cairn config adopt" || ad.Mode != view.ModeHandoff || ad.Web != view.ModeShow || ad.Key != "" {
		t.Fatalf("adopt %+v", ad)
	}
	// Detail: per rendering the target, ownership, trusted, the diff, the fix.
	det := s.Detail
	if det == nil || det.Title != "mcp.srv" {
		t.Fatalf("detail %+v", det)
	}
	var text []string
	code := false
	for _, sec := range det.Sections {
		text = append(text, sec.Title)
		text = append(text, sec.Lines...)
		code = code || (sec.Code && strings.Join(sec.Lines, "\n") == "--- a\n+++ b\n+ x")
	}
	joined := strings.Join(text, "\n")
	for _, w := range []string{"/h/.codex/config.toml#mcp_servers.srv", "ownership: entry", "trusted: no", "fix: cairn config trust mcp.srv"} {
		if !strings.Contains(joined, w) {
			t.Errorf("detail lacks %q:\n%s", w, joined)
		}
	}
	if !code {
		t.Errorf("no diff code section:\n%s", joined)
	}
	// A trusted executable offers untrust (run/confirm).
	h := hubFixture()
	h.Report.Items[0].Renderings[0].Trusted, h.Report.Items[0].Renderings[0].State = true, "pending"
	s = load(t, &viewtest.Fake{HubData: h}, view.ScreenConfig, view.Params{})
	u, ok := actionByID(s.Rows[0].Actions, "config.untrust")
	if !ok || u.Command() != "cairn config untrust mcp.srv" || u.Mode != view.ModeRun || u.Web != view.ModeConfirm || u.Key != "" {
		t.Fatalf("untrust %+v %v", u, ok)
	}
}

func TestConfigApplyWebConfirmHasYes(t *testing.T) {
	s := load(t, &viewtest.Fake{HubData: hubFixture()}, view.ScreenConfig, view.Params{})
	a, ok := actionByID(s.Rows[0].Actions, "config.apply")
	if !ok || a.Key != "" || a.Mode != view.ModeHandoff || a.Web != view.ModeConfirm {
		t.Fatalf("apply %+v", a)
	}
	if a.Command() != "cairn config apply --item mcp.srv" || strings.Join(a.Preview, " ") != "config diff mcp.srv --json" {
		t.Fatalf("apply command %q preview %v", a.Command(), a.Preview)
	}
	if got := strings.Join(a.WebArgv(), " "); got != "config apply --item mcp.srv --yes" {
		t.Fatalf("web argv %q", got)
	}
}
