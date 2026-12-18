package config

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

//go:embed defaults.toml
var defaultsTOML []byte

const (
	systemFile = "/etc/cairn/cairn.toml"
	envPrefix  = "CAIRN_"
)

// RemovedSections are the config tables of the modules removed in v4 (the
// host module, the knowledge notes, the config hub, the module switches)
// and RemovedKeys single keys removed with them. A file that still sets
// them loads: the keys are ignored and listed in Config.Removed.
var (
	RemovedSections = []string{"host", "knowledge", "confighub", "modules"}
	RemovedKeys     = []string{"tasks.gate_banned"}
)

// removedKey reports a key RemovedSections or RemovedKeys covers.
func removedKey(k string) bool {
	if slices.Contains(RemovedKeys, k) {
		return true
	}
	for _, s := range RemovedSections {
		if k == s || strings.HasPrefix(k, s+".") {
			return true
		}
	}
	return false
}

// defaults and knownKeys are derived once from the embedded defaults file,
// which therefore doubles as the schema of valid keys and value types.
var (
	defaults  map[string]any
	knownKeys map[string]struct{}
)

func init() {
	var m map[string]any
	if err := toml.Unmarshal(defaultsTOML, &m); err != nil {
		panic("config: embedded defaults.toml: " + err.Error())
	}
	defaults = flatten("", m, nil)
	knownKeys = make(map[string]struct{}, len(defaults))
	for k := range defaults {
		knownKeys[k] = struct{}{}
	}
}

func flatten(prefix string, m map[string]any, out map[string]any) map[string]any {
	if out == nil {
		out = map[string]any{}
	}
	for k, v := range m {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		if sub, ok := v.(map[string]any); ok {
			flatten(key, sub, out)
			continue
		}
		out[key] = v
	}
	return out
}

func nest(flat map[string]any) map[string]any {
	root := map[string]any{}
	for key, v := range flat {
		parts := strings.Split(key, ".")
		cur := root
		for _, p := range parts[:len(parts)-1] {
			next, ok := cur[p].(map[string]any)
			if !ok {
				next = map[string]any{}
				cur[p] = next
			}
			cur = next
		}
		cur[parts[len(parts)-1]] = v
	}
	return root
}

// EnvName returns the environment variable that overrides key.
func EnvName(key string) string {
	return envPrefix + strings.ToUpper(strings.ReplaceAll(key, ".", "_"))
}

type loader struct {
	flat map[string]any
	prov Provenance
	read func(string) ([]byte, error)
	// removed collects the removed keys the files set.
	removed []string
}

func (l *loader) set(key string, v any, o Origin) {
	l.flat[key] = v
	l.prov[key] = o
}

// applyFile merges one TOML layer file; a missing file is skipped.
func (l *loader) applyFile(layer, file string) error {
	data, err := l.read(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) { // it names the file and the operation already
			return fmt.Errorf("config: %w", err)
		}
		return fmt.Errorf("config: read %s: %w", file, err)
	}
	var m map[string]any
	if err := toml.Unmarshal(data, &m); err != nil {
		var de *toml.DecodeError
		if errors.As(err, &de) {
			if row, _ := de.Position(); row > 0 {
				return fmt.Errorf("config: parse %s: line %d: %w", file, row, err)
			}
		}
		return fmt.Errorf("config: parse %s: %w", file, err)
	}
	leaves := flatten("", m, nil)
	keys := make([]string, 0, len(leaves))
	for k := range leaves {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if removedKey(k) {
			if !slices.Contains(l.removed, k) {
				l.removed = append(l.removed, k)
			}
			continue
		}
		if _, ok := knownKeys[k]; !ok && !openKey(k) {
			return fmt.Errorf("config: %s: unknown key %q", file, k)
		}
		if layer == "profile" && k == "profile" {
			return fmt.Errorf("config: %s: key %q is not allowed in a profile file", file, k)
		}
		l.set(k, leaves[k], Origin{Layer: layer, File: file})
	}
	return nil
}

// openKey reports a key of a table whose keys are names chosen by the
// user (agents.account.<tool>).
func openKey(k string) bool {
	rest, ok := strings.CutPrefix(k, "agents.account.")
	return ok && rest != "" && !strings.Contains(rest, ".")
}

func (l *loader) applyEnv(getenv func(string) string) error {
	for k := range knownKeys {
		name := EnvName(k)
		raw := getenv(name)
		if raw == "" {
			continue
		}
		var v any = raw
		switch defaults[k].(type) {
		case []any:
			// A list: comma separated, blanks dropped.
			list := []any{}
			for _, e := range strings.Split(raw, ",") {
				if e = strings.TrimSpace(e); e != "" {
					list = append(list, e)
				}
			}
			v = list
		case bool:
			b, err := strconv.ParseBool(raw)
			if err != nil {
				return fmt.Errorf("config: %s: %q is not a boolean", name, raw)
			}
			v = b
		case int64:
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				return fmt.Errorf("config: %s: %q is not an integer", name, raw)
			}
			v = n
		}
		l.set(k, v, Origin{Layer: "env", File: name})
	}
	return nil
}

// Load merges defaults, system, user, profile and env layers (in that
// order) and returns the result with per-key provenance. Missing layer
// files are skipped; unknown keys and malformed values are errors.
func Load(root fsx.Root, dirs xdg.Dirs, getenv func(string) string) (*Config, Provenance, error) {
	return load(root.ReadFile, dirs, getenv)
}

// LoadWithUser is Load with user as the content of the user's cairn.toml
// in place of the file: what a write of user would load (cairn settings
// checks a change with it before writing).
func LoadWithUser(root fsx.Root, dirs xdg.Dirs, getenv func(string) string, user []byte) (*Config, Provenance, error) {
	userFile := UserFile(dirs)
	return load(func(p string) ([]byte, error) {
		if p == userFile {
			return user, nil
		}
		return root.ReadFile(p)
	}, dirs, getenv)
}

// UserFile is the user layer's file, the one cairn settings writes.
func UserFile(dirs xdg.Dirs) string { return filepath.Join(dirs.Config, "cairn.toml") }

func load(read func(string) ([]byte, error), dirs xdg.Dirs, getenv func(string) string) (*Config, Provenance, error) {
	l := &loader{flat: map[string]any{}, prov: Provenance{}, read: read}
	for k, v := range defaults {
		l.set(k, v, Origin{Layer: "defaults", File: "embedded"})
	}
	if err := l.applyFile("system", systemFile); err != nil {
		return nil, nil, err
	}
	if err := l.applyFile("user", UserFile(dirs)); err != nil {
		return nil, nil, err
	}

	name, _ := l.flat["profile"].(string)
	if e := getenv(EnvName("profile")); e != "" {
		name = e
	}
	if name != "" {
		if name != filepath.Base(name) || name == "." || name == ".." {
			return nil, nil, fmt.Errorf("config: invalid profile name %q", name)
		}
		pf := filepath.Join(dirs.Config, "profiles", name+".toml")
		if err := l.applyFile("profile", pf); err != nil {
			return nil, nil, err
		}
	}
	if err := l.applyEnv(getenv); err != nil {
		return nil, nil, err
	}

	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(nest(l.flat)); err != nil {
		return nil, nil, fmt.Errorf("config: encode merged: %w", err)
	}
	var cfg Config
	dec := toml.NewDecoder(&buf)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return nil, nil, l.decodeError(err)
	}
	sort.Strings(l.removed)
	cfg.Removed = l.removed
	return &cfg, l.prov, nil
}

func (l *loader) decodeError(err error) error {
	var de *toml.DecodeError
	if errors.As(err, &de) {
		key := strings.Join(de.Key(), ".")
		if o, ok := l.prov[key]; ok {
			return fmt.Errorf("config: %s (set by %s layer, %s): %s", key, o.Layer, o.File, de.Error())
		}
	}
	return fmt.Errorf("config: %w", err)
}

// Defaults returns the configuration from the embedded defaults layer alone,
// with no system, user, profile or environment layers. Root-side code that
// runs without XDG state uses it when no host snapshot exists.
func Defaults() (*Config, error) {
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(nest(defaults)); err != nil {
		return nil, fmt.Errorf("config: encode defaults: %w", err)
	}
	var cfg Config
	if err := toml.NewDecoder(&buf).Decode(&cfg); err != nil {
		return nil, fmt.Errorf("config: decode defaults: %w", err)
	}
	return &cfg, nil
}
