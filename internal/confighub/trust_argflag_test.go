package confighub_test

import (
	"context"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
)

// TestTrustPreviewMasksSplitFlagValue: an argument after a secret flag
// ("--password", "x" as two argv elements) is masked in the preview, as
// "--password x" is; the exact prompt still shows it, and the preview
// says it hides something.
func TestTrustPreviewMasksSplitFlagValue(t *testing.T) {
	r := trustRig(t)
	h := r.hub(strings.Replace(trustMCPHub, `args = ["stdio"]`, `args = ["stdio", "--password", "hunter2pass9", "--keyboard", "us"]`, 1), nil)
	pv, err := confighub.TrustPreview(context.Background(), h, mustRef(t, "mcp.gh"), nil, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(pv.Renderings) != 1 {
		t.Fatalf("%+v", pv)
	}
	p := pv.Renderings[0].Prompt
	if strings.Contains(p, "hunter2pass9") || !strings.Contains(p, `"--password"`) || !strings.Contains(p, `"us"`) ||
		!pv.Renderings[0].Hidden {
		t.Fatalf("preview:\n%s", p)
	}
}
