package view

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// Every control action runs the existing command, with its key on the
// shared map; the destructive ones ask (Confirms) and the web confirms
// them after the command is shown.
func TestControlActions(t *testing.T) {
	c := HomeConv{ID: "01A", Label: "x", Tool: "claude", Project: "api", Rev: "ab"}
	cases := []struct {
		a       Action
		cmd     string
		confirm bool
	}{
		{RestartAction(c), "cairn agent restart 01A --yes", true},
		{RmAction(c.ID), "cairn agent rm 01A", true},
		{PurgeAction(c.ID), "cairn agent rm 01A --purge --yes", true},
		{StopAction("api"), "cairn project stop api --yes", true},
		{WindowAddAction("api"), "cairn project window add api", false},
		{WindowRmAction("api"), "cairn project window rm api", true},
		{WindowRenameAction("api"), "cairn project window rename api", false},
		{ProjectRenameAction("api"), "cairn project rename api", false},
		{ProjectArchiveAction("api"), "cairn project archive api", true},
	}
	for _, tc := range cases {
		if got := tc.a.Command(); got != tc.cmd {
			t.Errorf("%s: %q, want %q", tc.a.ID, got, tc.cmd)
		}
		if Confirms(tc.a) != tc.confirm {
			t.Errorf("%s: confirms %v", tc.a.ID, !tc.confirm)
		}
		if !KeyAllowed(tc.a.Key, tc.a.ID) {
			t.Errorf("%s: key %q is not its verb on the map", tc.a.ID, tc.a.Key)
		}
		if tc.a.Key != "" && !strings.Contains(MapKeys, tc.a.Key) {
			t.Errorf("%s: key %q not in MapKeys", tc.a.ID, tc.a.Key)
		}
	}
	if s := StopAction("api"); strings.Join(s.Preview, " ") != "project stop api --plan" {
		t.Errorf("stop preview %q", s.Preview)
	}
	// The essentials come first on a conversation and a project.
	ids := func(as []Action) []string {
		var out []string
		for _, a := range as {
			out = append(out, a.ID)
		}
		return out
	}
	if got := ids(ConvActions(c)); !slices.Equal(got[:3], []string{ActionResume, ActionRename, ActionRestart}) ||
		!slices.Contains(got, ActionRm) || !slices.Contains(got, ActionPurge) {
		t.Errorf("conv actions %v", got)
	}
	if got := ids(ProjectActions("api", "", 0, true)); !slices.Equal(got[:5], []string{"ws.open", ActionWindowAdd, ActionWindowRename, ActionWindowRm, ActionStop}) {
		t.Errorf("project actions %v", got)
	}
}

// The web builds each control action from its parameters as the screens
// do, and runs it only after the confirmation.
func TestControlWebActions(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		id   string
		p    map[string]string
		argv string
	}{
		{ActionRestart, map[string]string{"conv": "01A"}, "agent restart 01A --yes"},
		{ActionRm, map[string]string{"conv": "01A", "rev": "ab"}, "agent rm --expect-rev=ab 01A"},
		{ActionPurge, map[string]string{"conv": "01A"}, "agent rm 01A --purge --yes"},
		{ActionStop, map[string]string{"project": "api"}, "project stop api --yes"},
		{ActionWindowAdd, map[string]string{"project": "api", "name": "logs"}, "project window add api logs"},
		{ActionWindowRm, map[string]string{"project": "api", "window": "logs"}, "project window rm api logs"},
		{ActionWindowRename, map[string]string{"project": "api", "window": "logs", "name": "journal"}, "project window rename api logs journal"},
		{ActionProjectRename, map[string]string{"project": "api", "name": "backend"}, "project rename api backend"},
		{ActionProjectArchive, map[string]string{"project": "api"}, "project archive api"},
	}
	for _, tc := range cases {
		a, err := WebAction(ctx, nil, tc.id, tc.p)
		if err != nil {
			t.Fatalf("%s: %v", tc.id, err)
		}
		if got := strings.Join(a.WebArgv(), " "); got != tc.argv {
			t.Errorf("%s: web runs %q, want %q", tc.id, got, tc.argv)
		}
	}
}

// The restart's question names a state it cuts off.
func TestRestartActionNamesState(t *testing.T) {
	for _, c := range []struct {
		hc   HomeConv
		want string
	}{
		{HomeConv{ID: "01A", State: "idle"}, "Restart conversation"},
		{HomeConv{ID: "01A", State: "working"}, "Restart conversation (now working)"},
		{HomeConv{ID: "01A", State: "waiting", Waiting: WaitingPermission}, "Restart conversation (waiting on a permission prompt)"},
		{HomeConv{ID: "01A", State: "waiting", Waiting: "input"}, "Restart conversation"},
	} {
		if got := RestartAction(c.hc).Label; got != c.want {
			t.Errorf("%+v: %q, want %q", c.hc, got, c.want)
		}
	}
}
