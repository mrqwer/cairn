package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const quotaLine = `{"timestamp":"2026-12-11T09:30:00.000Z","type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"codex","primary":{"used_percent":42.5,"window_minutes":300,"resets_at":4118000000},"secondary":{"used_percent":17.0,"window_minutes":10080,"resets_at":4118000000},"plan_type":"plus"}}}`

func TestAgentsQuota(t *testing.T) {
	dir := hostTestEnv(t)
	p := filepath.Join(dir, ".codex/sessions/2026/12/11/rollout-2026-12-11T09-00-00-0b6f3b1e-6f5c-4c43-9d0a-1d2b3c4d5e6f.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(quotaLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := mustRun(t, "", "agents", "quota")
	for _, want := range []string{"claude: unknown", "agy: unknown", "codex: plan plus", "codex primary", "42.5% used, 5h window",
		"codex secondary", "7d window", "resets 2100-0"} {
		if !strings.Contains(out, want) {
			t.Errorf("quota output lacks %q:\n%s", want, out)
		}
	}
	var qs []map[string]any
	if err := json.Unmarshal([]byte(mustRun(t, "", "agents", "quota", "--json")), &qs); err != nil {
		t.Fatal(err)
	}
	st := map[string]string{}
	for _, q := range qs {
		st[q["tool"].(string)] = q["status"].(string)
	}
	if st["claude"] != "unknown" || st["agy"] != "unknown" || st["codex"] != "known" {
		t.Fatalf("statuses %v", st)
	}
	if out := mustRun(t, "", "agents", "quota", "--tool", "claude"); strings.Contains(out, "codex") {
		t.Fatalf("--tool claude shows codex:\n%s", out)
	}
	if _, err := runHost(t, "", "agents", "quota", "--tool", "nope"); err == nil {
		t.Fatal("unknown tool accepted")
	}
}
