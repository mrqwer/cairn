package view

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// RegistryPath is the DevLog project registry under the vault dir.
func (e Env) RegistryPath() string { return filepath.Join(e.DevLogDir(), registryPath) }

// ReadRegistry is the DevLog registry's bytes; ok false when there is none.
func (e Env) ReadRegistry() ([]byte, bool) {
	b, _, err := e.Root.ReadFileBeneath(e.DevLogDir(), registryPath, maxNote)
	return b, err == nil
}

// RegistryMismatches compare the DevLog registry (read only, never
// edited) with the cairn projects ps (defaults applied): a registry
// project cairn does not have, another tmux session, another primary
// repository. Each sentence names the fix. Archived registry projects are
// left out. home expands "~/".
func RegistryMismatches(registry []byte, home string, ps []workspace.Project) ([]string, error) {
	var r struct {
		Projects []struct {
			ID      string `json:"id"`
			Status  string `json:"status"`
			Session string `json:"tmux_session"`
			Repo    string `json:"primary_repo"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(registry, &r); err != nil {
		return nil, fmt.Errorf("the DevLog registry is not JSON: %w", err)
	}
	abs := func(p string) string {
		if strings.HasPrefix(p, "~/") {
			p = filepath.Join(home, p[2:])
		}
		return filepath.Clean(p)
	}
	var out []string
	for _, e := range r.Projects {
		if e.Status == "archived" || e.ID == "" {
			continue
		}
		id, sess := ui.SafeLine(e.ID), ui.SafeLine(e.Session)
		var p *workspace.Project
		for i := range ps {
			if e.Session != "" && ps[i].Session == e.Session {
				p = &ps[i]
				break
			}
		}
		if p == nil {
			for i := range ps {
				if ps[i].ID == e.ID {
					p = &ps[i]
					break
				}
			}
		}
		switch {
		case p == nil && sess != "":
			out = append(out, fmt.Sprintf("registry project %s (tmux session %s) has no cairn project — fix: cairn project add %s --root <dir>, "+
				"or cairn project import %s when its session runs", id, sess, sess, sess))
		case p == nil:
			out = append(out, fmt.Sprintf("registry project %s has no cairn project — fix: cairn project add %s --root <dir>", id, id))
		case e.Session != "" && p.Session != e.Session:
			out = append(out, fmt.Sprintf("%s: registry tmux_session %s, cairn session %s — fix: session = %q in cairn project edit %s, or tmux_session in the registry",
				id, sess, p.Session, e.Session, p.ID))
		}
		if p != nil && e.Repo != "" && abs(e.Repo) != filepath.Clean(p.Root) {
			out = append(out, fmt.Sprintf("%s: registry primary_repo %s, cairn root %s — fix: root in cairn project edit %s, or primary_repo in the registry",
				id, ui.SafeLine(e.Repo), p.Root, p.ID))
		}
	}
	return out, nil
}
