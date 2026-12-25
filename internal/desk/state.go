// Package desk is cairn-desk: a local web UI (projects, chat with claude and
// codex through internal/runner, approvals, board) for any OS, no tmux.
package desk

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// StateDir is cairn-desk's own state directory: $XDG_STATE_HOME/cairn-desk
// (default ~/.local/state/cairn-desk) on Linux and other Unix,
// ~/Library/Application Support/cairn-desk on macOS and
// %LOCALAPPDATA%\cairn-desk on Windows. It shares nothing with cairn.
func StateDir(goos string, getenv func(string) string, home string) (string, error) {
	switch goos {
	case "windows":
		if d := getenv("LocalAppData"); filepath.IsAbs(d) {
			return filepath.Join(d, "cairn-desk"), nil
		}
		if home == "" {
			return "", errors.New("cairn-desk: %LocalAppData% and the home directory are unset")
		}
		return filepath.Join(home, "AppData", "Local", "cairn-desk"), nil
	case "darwin":
		if home == "" {
			return "", errors.New("cairn-desk: home directory unknown")
		}
		return filepath.Join(home, "Library", "Application Support", "cairn-desk"), nil
	}
	if d := getenv("XDG_STATE_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "cairn-desk"), nil
	}
	if home == "" {
		return "", errors.New("cairn-desk: home directory unknown")
	}
	return filepath.Join(home, ".local", "state", "cairn-desk"), nil
}

// Project is a folder the person added. ID is derived from the path and is
// also the board key.
type Project struct {
	ID     string    `json:"id"`
	Name   string    `json:"name"`
	Path   string    `json:"path"`
	Added  time.Time `json:"added"`
	Recent []Recent  `json:"recent,omitempty"`
}

// Recent is a conversation started from the desk, kept so it can be resumed.
type Recent struct {
	ID    string    `json:"id"`
	Tool  string    `json:"tool"`
	Title string    `json:"title"`
	At    time.Time `json:"at"`
	// Account is the config folder it lives in; "" (older entries): looked
	// up when resumed.
	Account string `json:"account,omitempty"`
	path    string // its transcript, while listing
}

const (
	maxRecent   = 30
	maxProjects = 200
	stateFile   = "state.json"
)

type stateData struct {
	Version  int       `json:"version"`
	Projects []Project `json:"projects"`
	Accounts []Account `json:"accounts,omitempty"`
	// AccountsOff are the config folders switched off (Tool and Dir only).
	AccountsOff []Account `json:"accounts_off,omitempty"`
	// AccountDefault is the config folder chosen as the default, by tool.
	AccountDefault map[string]string `json:"account_default,omitempty"`
}

// store is the state file; every change is written at once (atomic, 0600).
type store struct {
	dir string
	mu  sync.Mutex
	d   stateData
}

func openStore(dir string) (*store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &store{dir: dir, d: stateData{Version: 1}}
	b, err := os.ReadFile(filepath.Join(dir, stateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.d); err != nil {
		return nil, fmt.Errorf("cairn-desk: %s: %w", filepath.Join(dir, stateFile), err)
	}
	return s, nil
}

func (s *store) saveLocked() error {
	b, err := json.MarshalIndent(s.d, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(s.dir, stateFile), append(b, '\n'))
}

// writeAtomic writes data to p (0600) through a temp file and rename.
func writeAtomic(p string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(p), "."+filepath.Base(p)+".tmp*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil && !errors.Is(err, errors.ErrUnsupported) {
		_ = tmp.Close()
		_ = os.Remove(name)
		return err
	}
	_, werr := tmp.Write(data)
	if werr == nil {
		werr = tmp.Sync()
	}
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(name, p)
	}
	if werr != nil {
		_ = os.Remove(name)
	}
	return werr
}

func projectID(path string) string {
	h := sha256.Sum256([]byte(path))
	return "d" + hex.EncodeToString(h[:6])
}

func (s *store) projects() []Project {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.d.Projects)
}

func (s *store) project(id string) (Project, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.d.Projects {
		if p.ID == id {
			return p, true
		}
	}
	return Project{}, false
}

var errExists = errors.New("this folder is already a project")

// add adds dir (an existing directory; made absolute and clean).
func (s *store) add(dir string, now time.Time) (Project, error) {
	if dir == "" {
		return Project{}, errors.New("path is empty")
	}
	if !filepath.IsAbs(dir) {
		return Project{}, errors.New("path must be absolute")
	}
	dir = filepath.Clean(dir)
	fi, err := os.Stat(dir)
	if err != nil {
		return Project{}, fmt.Errorf("cannot open %s: %w", dir, err)
	}
	if !fi.IsDir() {
		return Project{}, fmt.Errorf("%s is not a folder", dir)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := projectID(dir)
	for _, p := range s.d.Projects {
		if p.ID == id {
			return p, errExists
		}
	}
	if len(s.d.Projects) >= maxProjects {
		return Project{}, fmt.Errorf("at most %d projects", maxProjects)
	}
	name := filepath.Base(dir)
	if name == "" || name == string(filepath.Separator) || name == "." {
		name = dir
	}
	p := Project{ID: id, Name: name, Path: dir, Added: now.UTC()}
	s.d.Projects = append(s.d.Projects, p)
	if err := s.saveLocked(); err != nil {
		s.d.Projects = s.d.Projects[:len(s.d.Projects)-1]
		return Project{}, err
	}
	return p, nil
}

func (s *store) remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.d.Projects, func(p Project) bool { return p.ID == id })
	if i < 0 {
		return errNotFound
	}
	old := slices.Clone(s.d.Projects)
	s.d.Projects = slices.Delete(s.d.Projects, i, i+1)
	if err := s.saveLocked(); err != nil {
		s.d.Projects = old
		return err
	}
	return nil
}

// remember puts a conversation first in its project's recent list.
func (s *store) remember(projectID string, r Recent) error {
	if r.ID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.d.Projects, func(p Project) bool { return p.ID == projectID })
	if i < 0 {
		return nil // removed meanwhile
	}
	p := &s.d.Projects[i]
	if j := slices.IndexFunc(p.Recent, func(x Recent) bool { return x.ID == r.ID && x.Tool == r.Tool }); j >= 0 {
		if r.Title == "" {
			r.Title = p.Recent[j].Title
		}
		if r.Account == "" {
			r.Account = p.Recent[j].Account
		}
		p.Recent = slices.Delete(p.Recent, j, j+1)
	}
	p.Recent = append([]Recent{r}, p.Recent...)
	if len(p.Recent) > maxRecent {
		p.Recent = p.Recent[:maxRecent]
	}
	return s.saveLocked()
}

var errNotFound = errors.New("not found")
