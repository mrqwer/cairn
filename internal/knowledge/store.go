package knowledge

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// ErrBusy means another cairn knowledge command holds the write lock.
var ErrBusy = errors.New("busy: another cairn note command is writing; try again")

// Limits bound the walk; anything beyond is skipped and reported.
type Limits struct {
	MaxNotes, MaxDepth int
	MaxNoteBytes       int64
}

// DefaultLimits: 50 000 notes, 32 path segments, 1 MiB per note.
var DefaultLimits = Limits{50000, 32, 1 << 20}

// Skip is something the walk did not index. Ref is a path relative to the
// root and Reason a short text; both may come from file names, so callers
// print them through ui.SafeLine.
type Skip struct {
	Ref    string `json:"ref"`
	Reason string `json:"reason"`
}

// Report is the outcome of Refresh.
type Report struct {
	Notes     int    `json:"notes"`
	Read      int    `json:"read"`
	Unchanged int    `json:"unchanged"`
	Busy      bool   `json:"busy"`
	Skipped   []Skip `json:"skipped"`
}

// Store is the knowledge base of one root: the notes, the rebuildable index
// cache and the write lock.
type Store struct {
	Root       Root
	FS         fsx.Root
	CacheDir   string
	LockPath   string
	EditDir    string
	Projects   []Project
	Ignore     []string
	StaleLines int
	Limits     Limits
	Git        Git
	// LockWait is the bounded wait of writers (cairn knowledge add/edit/...,
	// Task 6), which must use it; Refresh never waits (see Report.Busy).
	LockWait time.Duration
	Now      func() time.Time
	// NoRefresh makes Refresh return the last complete manifest without
	// walking, so a caller that refreshes on its own schedule (the MCP
	// server, at most every 2 s) can query without a walk per call.
	NoRefresh bool
}

// NewStore resolves the root and derives the cache, lock and edit paths.
func NewStore(d xdg.Dirs, cfg config.Knowledge, projects []Project) (Store, error) {
	root, err := ResolveRoot(d, cfg.Root, func(p string) bool {
		st, err := os.Stat(p)
		return err == nil && st.IsDir()
	})
	if err != nil {
		return Store{}, err
	}
	return Store{
		Root:       root,
		FS:         fsx.Root{Dir: "/"},
		CacheDir:   filepath.Join(d.Cache, "knowledge", RootKey(root.Resolved)),
		LockPath:   LockPath(d),
		EditDir:    filepath.Join(d.State, "knowledge", "edit"),
		Projects:   projects,
		Ignore:     cfg.Ignore,
		StaleLines: cfg.StaleLines,
		Limits:     DefaultLimits,
		LockWait:   30 * time.Second,
		Now:        time.Now,
	}, nil
}

func (s Store) now() time.Time {
	if s.Now == nil {
		return time.Now()
	}
	return s.Now()
}
