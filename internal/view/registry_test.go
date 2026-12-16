package view_test

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

func TestRegistryMismatches(t *testing.T) {
	reg := []byte(`{"projects":[
		{"id":"accounting_report","status":"active","primary_repo":"~/projects/acc","tmux_session":"accounting"},
		{"id":"binai_ml","primary_repo":"/p/binai","tmux_session":"binai"},
		{"id":"gw","tmux_session":"gateway","primary_repo":"/p/gw"},
		{"id":"old","status":"archived","tmux_session":"old"},
		{"id":"lost","tmux_session":"lost"}]}`)
	ps := []workspace.Project{
		{ID: "accounting", Session: "accounting", Root: "/home/u/projects/acc"},
		{ID: "binai", Session: "binai", Root: "/p/other"},
		{ID: "gw", Session: "gw", Root: "/p/gw"},
	}
	got, err := view.RegistryMismatches(reg, "/home/u", ps)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"binai_ml: registry primary_repo /p/binai, cairn root /p/other",
		"gw: registry tmux_session gateway, cairn session gw — fix: session = \"gateway\" in cairn project edit gw",
		"registry project lost (tmux session lost) has no cairn project — fix: cairn project add lost",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d:\n%s", len(got), strings.Join(got, "\n"))
	}
	for i, w := range want {
		if !strings.HasPrefix(got[i], w) {
			t.Errorf("%d: %q\nwant prefix %q", i, got[i], w)
		}
	}
	if _, err := view.RegistryMismatches([]byte("{"), "/h", nil); err == nil {
		t.Error("bad JSON accepted")
	}
}
