// Package inventory records the files and settings cairn manages on a host.
package inventory

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sort"

	"github.com/mrqwer/cairn/v4/internal/fsx"
)

// Class describes what kind of managed object an entry is.
type Class string

const (
	DropIn      Class = "dropin"
	Mask        Class = "mask"
	ManagedDir  Class = "dir"
	UserSetting Class = "user-setting"
	UnitEnable  Class = "unit-enable"
	// Repaired marks a foreign file rewritten once by cairn host repair (a
	// boot entry); uninstall leaves it alone.
	Repaired Class = "repaired"

	// Config hub ownership (spec confighub 8.1). For these, Policy holds the
	// item key "<layer>:<ref>@<tool>" and SHA256 the normalised content or
	// semantic value hash. An adopted entry's ownership mode follows from
	// its Key: "" a whole file, "native:<id>" a native value, else an entry.
	HubFile    Class = "hub-file"
	HubBlock   Class = "hub-block"
	HubEntry   Class = "hub-entry"
	HubNative  Class = "hub-native"
	HubAdopted Class = "hub-adopted"
)

const formatVersion = 1

// Entry is one managed object. Key (empty for host entries) names the
// owned part of a file: a JSON pointer, dotted TOML path or "native:<id>".
// Backup is the path of a saved pre-existing file, Previous the prior
// value of a setting or unit state, and Upstream* describe the vendor file
// a mask hides.
type Entry struct {
	Path           string `json:"path"`
	Key            string `json:"key,omitempty"`
	Policy         string `json:"policy,omitempty"`
	Class          Class  `json:"class,omitempty"`
	SHA256         string `json:"sha256,omitempty"`
	Backup         string `json:"backup,omitempty"`
	Previous       string `json:"previous,omitempty"`
	Upstream       string `json:"upstream,omitempty"`
	UpstreamSHA256 string `json:"upstream_sha256,omitempty"`
	// Sep (hub-block) is what the block editor inserted around a block it
	// appended, in its versioned text form, so removing the block gives the
	// file back byte for byte; Created (hub-block) says cairn created the
	// file, so removing the block may remove an emptied file.
	Sep     string `json:"sep,omitempty"`
	Created bool   `json:"created,omitempty"`
}

// Inventory is the set of managed entries, unique by (Path, Key).
type Inventory struct {
	Entries []Entry
}

type file struct {
	Version int     `json:"version"`
	Entries []Entry `json:"entries"`
}

// Load reads the inventory at path. A missing file yields an empty inventory;
// malformed content is an error.
func Load(root fsx.Root, path string) (*Inventory, error) {
	data, err := root.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &Inventory{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read inventory %s: %w", path, err)
	}
	var f file
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse inventory %s: %w", path, err)
	}
	if f.Version != formatVersion {
		return nil, fmt.Errorf("parse inventory %s: unsupported version %d", path, f.Version)
	}
	seen := map[[2]string]bool{}
	for _, e := range f.Entries {
		k := [2]string{e.Path, e.Key}
		if seen[k] {
			return nil, fmt.Errorf("parse inventory %s: duplicate entry for path %q key %q", path, e.Path, e.Key)
		}
		seen[k] = true
	}
	inv := &Inventory{Entries: f.Entries}
	inv.sort()
	return inv, nil
}

// Save writes the inventory atomically with mode 0644, sorted by (path, key).
func (i *Inventory) Save(root fsx.Root, path string) error { return i.SavePerm(root, path, 0o644) }

// SavePerm writes the inventory atomically with mode perm (also over an
// existing file), sorted by (path, key).
func (i *Inventory) SavePerm(root fsx.Root, path string, perm fs.FileMode) error {
	i.sort()
	entries := i.Entries
	if entries == nil {
		entries = []Entry{}
	}
	data, err := json.MarshalIndent(file{Version: formatVersion, Entries: entries}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode inventory: %w", err)
	}
	return root.WriteAtomic(path, append(data, '\n'), perm)
}

// Get returns the keyless entry for path (a host entry or a whole file).
func (i *Inventory) Get(path string) (Entry, bool) { return i.GetKey(path, "") }

// GetKey returns the entry for (path, key).
func (i *Inventory) GetKey(path, key string) (Entry, bool) {
	for _, e := range i.Entries {
		if e.Path == path && e.Key == key {
			return e, true
		}
	}
	return Entry{}, false
}

// Upsert adds e or replaces the entry with the same (path, key).
func (i *Inventory) Upsert(e Entry) {
	for n := range i.Entries {
		if i.Entries[n].Path == e.Path && i.Entries[n].Key == e.Key {
			i.Entries[n] = e
			i.sort()
			return
		}
	}
	i.Entries = append(i.Entries, e)
	i.sort()
}

// Delete removes the keyless entry for path, if present.
func (i *Inventory) Delete(path string) { i.DeleteKey(path, "") }

// DeleteKey removes the entry for (path, key), if present.
func (i *Inventory) DeleteKey(path, key string) {
	out := i.Entries[:0]
	for _, e := range i.Entries {
		if e.Path != path || e.Key != key {
			out = append(out, e)
		}
	}
	i.Entries = out
}

func (i *Inventory) sort() {
	sort.SliceStable(i.Entries, func(a, b int) bool {
		x, y := i.Entries[a], i.Entries[b]
		if x.Path != y.Path {
			return x.Path < y.Path
		}
		return x.Key < y.Key
	})
}
