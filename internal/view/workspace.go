package view

import (
	"fmt"
	"path/filepath"

	"github.com/mrqwer/cairn/v3/internal/reconcile"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Workspace is the loaded workspace configuration. Projects holds every
// file that loaded and validated (defaulted); LoadErrs the files that did
// not.
type Workspace struct {
	Dirs     xdg.Dirs
	Projects []workspace.Project
	LoadErrs []workspace.LoadError
	// Socket is the tmux server read ("" = the default one): fixes that
	// name a tmux command use it.
	Socket string
}

// LoadWorkspace loads every project file of e.Dirs. A broken file is
// reported in LoadErrs; the other projects stay usable.
func LoadWorkspace(e Env) (*Workspace, error) {
	ps, lerrs, err := workspace.Load(e.Root, e.Dirs)
	if err != nil {
		return nil, err
	}
	return &Workspace{Dirs: e.Dirs, Projects: ps, LoadErrs: lerrs, Socket: e.Socket}, nil
}

// Project returns the loaded project id.
func (w *Workspace) Project(id string) (workspace.Project, bool) {
	for _, p := range w.Projects {
		if p.ID == id {
			return p, true
		}
	}
	return workspace.Project{}, false
}

// RequireProject returns project id or an error explaining why it is not
// usable (a broken file, or no such project).
func (w *Workspace) RequireProject(id string) (workspace.Project, error) {
	if p, ok := w.Project(id); ok {
		return p, nil
	}
	for _, le := range w.LoadErrs {
		if filepath.Base(le.File) == id+".toml" {
			return workspace.Project{}, fmt.Errorf("project %s cannot be loaded: %w", id, le)
		}
	}
	return workspace.Project{}, fmt.Errorf("project %q is not in the config; create it with: cairn project add %s --root <dir>", id, id)
}

// PlanNote checks a plan's <project> argument only: "" for every project
// or an active one, a note for one that exists but is not active (nothing
// is planned for it), an error for one that is missing or broken.
func (w *Workspace) PlanNote(only string) (string, error) {
	if only == "" {
		return "", nil
	}
	p, err := w.RequireProject(only)
	if err != nil {
		return "", err
	}
	if p.Status != workspace.StatusActive {
		return fmt.Sprintf("project %s is %s", only, p.Status), nil
	}
	return "", nil
}

// IsSkip reports a note that means the project was not applied at all.
func IsSkip(op reconcile.Op) bool {
	switch op.Kind {
	case reconcile.KindSkipMissingRoot, reconcile.KindSkipNameClash, reconcile.KindSkipInvalid:
		return true
	}
	return false
}
