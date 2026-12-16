package workspace_test

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/workspace"
)

func TestAgentPaneValidation(t *testing.T) {
	const id = "01JABCDEFGHJKMNPQRSTVWXYZ0"
	cases := []struct {
		name string
		pane workspace.Pane
		key  string // "" = valid
	}{
		{"valid agent", workspace.Pane{Role: workspace.RoleAgent, Agent: id}, ""},
		{"agent role needs id", workspace.Pane{Role: workspace.RoleAgent}, "windows[0].panes[0].agent"},
		{"bad id", workspace.Pane{Role: workspace.RoleAgent, Agent: "../x"}, "windows[0].panes[0].agent"},
		{"agent without role", workspace.Pane{Role: workspace.RoleShell, Agent: id}, "windows[0].panes[0].agent"},
		{"agent with run", workspace.Pane{Role: workspace.RoleAgent, Agent: id, Run: []string{"x"}}, "windows[0].panes[0].run"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := workspace.Project{ID: "demo", Root: "/home/u/demo",
				Windows: []workspace.Window{{Key: "agents", Panes: []workspace.Pane{c.pane}}}}
			p.ApplyDefaults("/home/u")
			errs := p.Validate()
			if c.key == "" {
				if len(errs) != 0 {
					t.Fatalf("unexpected errors: %v", errs)
				}
				return
			}
			for _, e := range errs {
				if e.Key == c.key {
					return
				}
			}
			t.Fatalf("no error for %s in %v", c.key, errs)
		})
	}
}

func TestAgentPaneDefaultsAndMarshal(t *testing.T) {
	p := workspace.Project{ID: "demo", Root: "/home/u/demo", Windows: []workspace.Window{{Key: "main"}}}
	key := p.AddAgentPane("A1")
	key2 := p.AddAgentPane("A2")
	if key != "demo/agents/1" || key2 != "demo/agents/2" {
		t.Fatalf("keys %q %q", key, key2)
	}
	data, err := workspace.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `agent = "A1"`) || !strings.Contains(string(data), `role = "agent"`) {
		t.Fatalf("marshal:\n%s", data)
	}
	back, err := workspace.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	back.ApplyDefaults("/home/u")
	if errs := back.Validate(); len(errs) != 0 {
		t.Fatalf("invalid: %v\n%s", errs, data)
	}
	if back.Windows[1].Panes[0].Restart != workspace.RestartNever {
		t.Fatalf("restart %q", back.Windows[1].Panes[0].Restart)
	}
}

func TestRemoveAgentPane(t *testing.T) {
	p := workspace.Project{ID: "demo", Root: "/home/u/demo", Windows: []workspace.Window{{Key: "main"}}}
	p.AddAgentPane("A1")
	p.AddAgentPane("A2")
	p.AddAgentPane("A3")
	w, pos, ok := p.RemoveAgentPane("A1")
	if !ok || w != "agents" || pos != 1 {
		t.Fatalf("remove: %q %d %v", w, pos, ok)
	}
	panes := p.Windows[1].Panes
	if len(panes) != 2 || panes[0].Agent != "A2" || panes[0].Split != "" || panes[0].From != 0 || panes[0].Size != 0 {
		t.Fatalf("panes %+v", panes)
	}
	if _, _, ok := p.RemoveAgentPane("nope"); ok {
		t.Fatal("removed unknown")
	}
	p.RemoveAgentPane("A2")
	p.RemoveAgentPane("A3")
	if len(p.Windows) != 1 {
		t.Fatalf("empty agents window kept: %+v", p.Windows)
	}
	if key, ok := p.AgentPaneKey("A3"); ok {
		t.Fatalf("still bound at %s", key)
	}
	cp := p
	cp.Windows = nil
	cp.AddAgentPane("B")
	if _, _, ok := cp.RemoveAgentPane("B"); !ok || len(cp.Windows) != 1 || len(cp.Windows[0].Panes) != 0 {
		t.Fatalf("last window must stay: %+v", cp.Windows)
	}
}

func TestAgentPaneInTaskWindow(t *testing.T) {
	p := workspace.Project{ID: "demo", Root: "/home/u/demo", Windows: []workspace.Window{{Key: "main"}}}
	key := p.AddAgentPaneIn("task-fix-login", "fix login", "C1")
	if key != "demo/task-fix-login/1" || len(p.Windows) != 2 || p.Windows[1].Name != "fix login" {
		t.Fatalf("key %q windows %+v", key, p.Windows)
	}
	if k := p.AddAgentPaneIn("task-fix-login", "ignored", "C2"); k != "demo/task-fix-login/2" || p.Windows[1].Panes[1].Split != workspace.SplitH {
		t.Fatalf("second %q %+v", k, p.Windows[1])
	}
	// The default window is still "agents".
	if k := p.AddAgentPane("C3"); k != "demo/agents/1" {
		t.Fatalf("default %q", k)
	}
	// A task window left empty goes, like the agents window.
	p.RemoveAgentPane("C1")
	p.RemoveAgentPane("C2")
	for _, w := range p.Windows {
		if w.Key == "task-fix-login" {
			t.Fatalf("empty task window kept: %+v", p.Windows)
		}
	}
}

func TestConvWindow(t *testing.T) {
	key, name := workspace.ConvWindow("01JABCDEFGHJKMNPQRSTVWXYZ0", "fix login")
	if key != "agent-01jabcdefghjkmnpqrstvwxyz0" || name != "✻ fix login" {
		t.Fatalf("key %q name %q", key, name)
	}
	p := workspace.Project{ID: "demo", Root: "/home/u/demo", Windows: []workspace.Window{{Key: "main"}}}
	k1 := p.AddAgentPaneIn(key, name, "01JABCDEFGHJKMNPQRSTVWXYZ0")
	k2key, k2name := workspace.ConvWindow("01JB", "codex-abc123")
	p.AddAgentPaneIn(k2key, k2name, "01JB")
	if k1 != "demo/"+key+"/1" || len(p.Windows) != 3 || p.Windows[2].Key != "agent-01jb" {
		t.Fatalf("key %q windows %+v", k1, p.Windows)
	}
	p.ApplyDefaults("/home/u")
	if errs := p.Validate(); len(errs) != 0 {
		t.Fatalf("invalid: %v", errs)
	}
	if !workspace.AgentOnlyWindow(key) || !workspace.IsConvWindow(key) || workspace.IsConvWindow("agents") {
		t.Fatal("a conversation window is agent-only, the agents window is not a conversation window")
	}
	if !p.RenameConvWindow("01JB", "✻ review") || p.Windows[2].Name != "✻ review" {
		t.Fatalf("rename: %+v", p.Windows[2])
	}
	if p.RenameConvWindow("nope", "x") {
		t.Fatal("renamed an unbound conversation's window")
	}
	// Its window goes with its pane.
	p.RemoveAgentPane("01JB")
	if len(p.Windows) != 2 {
		t.Fatalf("empty conversation window kept: %+v", p.Windows)
	}
}
