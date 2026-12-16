// Package confighub is the config hub: one layered, validated source of
// truth (Markdown and TOML under the cairn config directory) for the
// configuration of AI coding tools.
package confighub

import (
	"sync"
	"time"

	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Env is everything the hub reads from outside its own files. Tests build
// it over a temporary home; nothing here touches the real environment.
type Env struct {
	XDG      xdg.Dirs
	Getenv   func(string) string
	LookPath func(string) (string, error)
	Runner   execx.Runner
	// Profile is the active profile of cairn.toml ("" for none).
	Profile string
	// Tools is confighub.tools: the default tools of a portable item.
	Tools []string
	// FollowRoots is confighub.follow_roots.
	FollowRoots []string
	Projects    []Project
	Now         func() time.Time
	// KnownTool reports whether a tool has a descriptor; nil skips the
	// check (descriptors arrive with the target model).
	KnownTool func(string) bool

	memo *baseMemo
	// hubBytes, when set, is the content Load uses for the layer file it
	// names instead of reading it (rm plans the edited hub before writing
	// hub.toml).
	hubBytes map[string][]byte
}

// baseMemo caches the symlink-resolved bases of one Env; only successes are
// kept, so a base created later is found.
type baseMemo struct {
	mu sync.Mutex
	m  map[string]string
}

// WithMemo returns e with a fresh base cache: Resolve computes each base's
// EvalSymlinks once per returned Env.
func (e Env) WithMemo() Env {
	e.memo = &baseMemo{m: map[string]string{}}
	return e
}

// Project is a registered project: its id and root directory.
type Project struct{ ID, Root string }
