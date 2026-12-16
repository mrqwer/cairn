package view

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/confighub"
)

const testHub = `version = 1

[context.base]
tools = ["claude"]

[mcp.srv]
command = "srv-mcp"
args = ["stdio"]
env = { SRV_TOKEN = { env = "SRV_TOKEN" } }
tools = ["codex"]
`

// hubTestEnv is testEnv with the tool directories the hub renders into
// and a lookup that finds no tool.
func hubTestEnv(t *testing.T) Env {
	t.Helper()
	e := testEnv(t)
	e.HubLookPath = func(string) (string, error) { return "", exec.ErrNotFound }
	e.Now = time.Now
	for _, d := range []string{".claude", ".codex", ".gemini/config", ".gemini/antigravity-cli"} {
		writeTestFile(t, filepath.Join(e.Dirs.Home, d, ".keep"), "")
	}
	writeTestFile(t, filepath.Join(e.Dirs.Home, ".codex", "config.toml"), "[mcp_servers.fs]\ncommand = \"fs-mcp\"\n")
	return e
}

func loadTestHub(t *testing.T, e Env) *Hub {
	t.Helper()
	cfg, _, err := config.Load(e.Root, e.Dirs, e.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	h, err := LoadHub(e, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestHubStatusOfCountsAndFlags(t *testing.T) {
	e := hubTestEnv(t)
	hub := filepath.Join(e.Dirs.Config, "hub")

	// No hub: nothing to count, nothing differs.
	st, err := HubStatusOf(context.Background(), loadTestHub(t, e), "", false)
	if err != nil {
		t.Fatal(err)
	}
	if st.Differs || st.HasErr || st.InventoryCorrupt || len(st.Counts) != 0 {
		t.Fatalf("empty hub %+v", st)
	}
	if b, _ := json.Marshal(st.JSON); !strings.Contains(string(b), `"problems":[]`) {
		t.Fatalf("problems must be [] not null: %s", b)
	}

	writeTestFile(t, filepath.Join(hub, "hub.toml"), testHub)
	writeTestFile(t, filepath.Join(hub, "context", "base.md"), "Base\n")
	st, err = HubStatusOf(context.Background(), loadTestHub(t, e), "", false)
	if err != nil {
		t.Fatal(err)
	}
	if st.Counts["pending"] != 1 || st.Counts["untrusted"] != 1 || len(st.Counts) != 2 {
		t.Fatalf("counts %v", st.Counts)
	}
	if !st.Differs || st.HasErr || st.InventoryCorrupt {
		t.Fatalf("flags %+v", st)
	}
	if len(st.Report.Items) != 2 || len(st.JSON.Items) != 2 {
		t.Fatalf("report %+v", st.Report)
	}
	for _, it := range st.Report.Items {
		for _, r := range it.Renderings {
			if r.Diff != "" {
				t.Fatalf("withDiff=false carries a diff: %+v", r)
			}
		}
	}
	if st, err = HubStatusOf(context.Background(), loadTestHub(t, e), "", true); err != nil {
		t.Fatal(err)
	} else if !strings.Contains(st.Report.Items[0].Renderings[0].Diff+st.Report.Items[1].Renderings[0].Diff, "Base") {
		t.Fatalf("withDiff=true has no diff: %+v", st.Report)
	}

	// A corrupt ownership inventory still returns the plan.
	writeTestFile(t, filepath.Join(e.Dirs.State, "confighub", "managed.json"), "{not json")
	st, err = HubStatusOf(context.Background(), loadTestHub(t, e), "", false)
	if err != nil {
		t.Fatal(err)
	}
	if !st.InventoryCorrupt || len(st.Report.Items) != 2 {
		t.Fatalf("corrupt inventory %+v", st)
	}

	// An unknown project is refused.
	if err := loadTestHub(t, e).RequireProject("nope"); err == nil {
		t.Fatal("unknown project accepted")
	}
}

func TestProblemsJSONSafe(t *testing.T) {
	ps := []confighub.Problem{{File: "hub\x1b]52;c;aGk=\x07.toml", Line: 3, Msg: "bad\x1b[31m value", Warn: true}}
	got := ProblemsJSON(ps)
	if len(got) != 1 || got[0].Line != 3 || !got[0].Warn {
		t.Fatalf("%+v", got)
	}
	for _, s := range []string{got[0].File, got[0].Msg} {
		if strings.ContainsAny(s, "\x1b\x07") {
			t.Fatalf("control bytes kept: %q", s)
		}
	}
	if b, _ := json.Marshal(ProblemsJSON(nil)); string(b) != "[]" {
		t.Fatalf("nil problems → %s, want []", b)
	}
	if Safe("a\x1b]52;b") == "a\x1b]52;b" {
		t.Fatal("Safe kept an escape")
	}
	if SafeAll(nil) != nil {
		t.Fatal("SafeAll(nil) must stay nil (omitempty fields)")
	}
}

func TestCleanRenderingsDropsDiff(t *testing.T) {
	got := CleanRenderings([]confighub.Rendering{{Tool: "cl\x1baude", Path: "/p\x07", Diff: "+secret", State: "pending"}})
	if len(got) != 1 || got[0].Diff != "" || strings.ContainsAny(got[0].Tool+got[0].Path, "\x1b\x07") {
		t.Fatalf("%+v", got)
	}
	if b, _ := json.Marshal(CleanRenderings(nil)); string(b) != "[]" {
		t.Fatalf("nil renderings → %s, want []", b)
	}
}
