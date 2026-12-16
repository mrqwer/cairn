package profile_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	"github.com/mrqwer/cairn/v3/internal/agents/profile"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

func quotaAdapter(t *testing.T, name string) adapter.Adapter {
	t.Helper()
	as, _, err := adapter.Load(fsx.Root{Dir: t.TempDir()}, xdg.Dirs{Config: "/config"})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range as {
		if a.Name == name {
			return a
		}
	}
	t.Fatalf("no builtin %s", name)
	return adapter.Adapter{}
}

// Lines as codex 0.175 writes them (values made up).
const (
	tcOld     = `{"timestamp":"2026-12-11T09:00:00.000Z","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":{"limit_id":"codex","primary":{"used_percent":10.0,"window_minutes":300,"resets_at":1797000000},"secondary":{"used_percent":5.0,"window_minutes":10080,"resets_at":1797500000},"plan_type":"plus"}}}`
	tcNew     = `{"timestamp":"2026-12-11T09:30:00.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"total_tokens":1234}},"rate_limits":{"limit_id":"codex","limit_name":null,"primary":{"used_percent":42.5,"window_minutes":300,"resets_at":1797000000},"secondary":{"used_percent":17.0,"window_minutes":10080,"resets_at":1797500000},"credits":{"has_credits":false},"plan_type":"plus"}}}`
	tcPremium = `{"timestamp":"2026-12-11T09:31:00.000Z","type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"premium","primary":null,"secondary":null,"plan_type":"plus"}}}`
)

func writeRollout(t *testing.T, home, day, id string, lines ...string) string {
	t.Helper()
	p := filepath.Join(home, ".codex/sessions", day, "rollout-2026-12-11T09-00-00-"+id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

var quotaNow = time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

func TestQuotaCodexRollout(t *testing.T) {
	home := t.TempDir()
	old := writeRollout(t, home, "2026/12/10", uuidA, tcOld)
	p := writeRollout(t, home, "2026/12/11", uuidB, `{"type":"session_meta"}`, "not json", tcOld, tcNew, tcPremium)
	// The older file is older by mtime too.
	if err := os.Chtimes(old, quotaNow.Add(-48*time.Hour), quotaNow.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	q := profile.ReadQuota(fsx.Root{Dir: "/"}, home, quotaAdapter(t, "codex"), quotaNow)
	if q.Status != profile.QuotaKnown || q.Source != "codex-rollout@1" || q.Plan != "plus" || q.File != p {
		t.Fatalf("quota %+v", q)
	}
	if !q.AsOf.Equal(time.Date(2026, 12, 11, 9, 30, 0, 0, time.UTC)) {
		t.Fatalf("as of %v", q.AsOf)
	}
	if len(q.Limits) != 2 {
		t.Fatalf("limits %+v", q.Limits)
	}
	l := q.Limits[0]
	if l.ID != "codex" || l.Window != "primary" || l.UsedPercent != 42.5 || l.WindowMinutes != 300 ||
		!l.ResetsAt.Equal(time.Unix(1797000000, 0)) || l.Reset {
		t.Fatalf("primary %+v", l)
	}
	if s := q.Limits[1]; s.Window != "secondary" || s.UsedPercent != 17 || s.WindowMinutes != 10080 {
		t.Fatalf("secondary %+v", s)
	}
}

func TestQuotaResetWindow(t *testing.T) {
	home := t.TempDir()
	writeRollout(t, home, "2026/12/11", uuidA, tcNew)
	later := time.Unix(1797200000, 0) // after primary resets, before secondary
	q := profile.ReadQuota(fsx.Root{Dir: "/"}, home, quotaAdapter(t, "codex"), later)
	if len(q.Limits) != 2 || !q.Limits[0].Reset || q.Limits[1].Reset {
		t.Fatalf("limits %+v", q.Limits)
	}
}

func TestQuotaUnknown(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"claude", "agy"} {
		q := profile.ReadQuota(fsx.Root{Dir: "/"}, home, quotaAdapter(t, name), quotaNow)
		if q.Status != profile.QuotaUnknown || q.Reason == "" || len(q.Limits) != 0 {
			t.Fatalf("%s: %+v", name, q)
		}
	}
	// codex without any session file.
	q := profile.ReadQuota(fsx.Root{Dir: "/"}, home, quotaAdapter(t, "codex"), quotaNow)
	if q.Status != profile.QuotaUnknown || !strings.Contains(q.Reason, "no codex session") {
		t.Fatalf("no files: %+v", q)
	}
	// A session without rate limits.
	writeRollout(t, home, "2026/12/11", uuidA, `{"type":"session_meta"}`, tcPremium)
	q = profile.ReadQuota(fsx.Root{Dir: "/"}, home, quotaAdapter(t, "codex"), quotaNow)
	if q.Status != profile.QuotaUnknown || !strings.Contains(q.Reason, "no rate limits") {
		t.Fatalf("no limits: %+v", q)
	}
	// A source cairn does not know.
	a := quotaAdapter(t, "codex")
	a.Quota = "future@9"
	if q = profile.ReadQuota(fsx.Root{Dir: "/"}, home, a, quotaNow); q.Status != profile.QuotaUnknown || !strings.Contains(q.Reason, "future@9") {
		t.Fatalf("unknown source: %+v", q)
	}
}

func TestQuotaTailBounded(t *testing.T) {
	home := t.TempDir()
	big := strings.Repeat("x", profile.MaxQuotaTail+10)
	writeRollout(t, home, "2026/12/11", uuidA, tcOld, big, tcNew)
	q := profile.ReadQuota(fsx.Root{Dir: "/"}, home, quotaAdapter(t, "codex"), quotaNow)
	if q.Status != profile.QuotaKnown || q.Limits[0].UsedPercent != 42.5 {
		t.Fatalf("tail: %+v", q)
	}
	// The snapshot before the window is out of reach: unknown, not stale.
	writeRollout(t, home, "2026/12/11", uuidA, tcNew, big)
	q = profile.ReadQuota(fsx.Root{Dir: "/"}, home, quotaAdapter(t, "codex"), quotaNow)
	if q.Status != profile.QuotaUnknown {
		t.Fatalf("beyond the tail: %+v", q)
	}
}
