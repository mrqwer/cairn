// Package xdg resolves cairn's per-user directories from the environment.
package xdg

import "path/filepath"

const app = "cairn"

// Dirs holds the cairn subdirectory under each XDG base directory.
// Home is the plain home directory.
type Dirs struct {
	Home, Config, State, Data, Cache, Runtime string
}

// Resolve computes Dirs using getenv. Relative XDG_* values are ignored
// per the XDG Base Directory spec. Without an absolute XDG_RUNTIME_DIR
// (macOS, ssh without a login session, env -i) the runtime dir is
// $TMPDIR/cairn-$UID (else /tmp/cairn-$UID): created 0700, and refused when
// it is a symlink, not a directory or owned by another user.
//
// On Windows (see xdg_windows.go) an absolute XDG_* still wins; otherwise
// Config is %APPDATA%\cairn and State, Data, Cache and Runtime are
// %LOCALAPPDATA%\cairn\{state,data,cache,runtime}.
func Resolve(getenv func(string) string) (Dirs, error) {
	home, err := homeDir(getenv)
	if err != nil {
		return Dirs{}, err
	}
	def := defaults(getenv, home)
	base := func(env, def string) string {
		if v := getenv(env); filepath.IsAbs(v) {
			return filepath.Join(v, app)
		}
		return def
	}
	runtime := filepath.Join(getenv("XDG_RUNTIME_DIR"), app)
	if !filepath.IsAbs(getenv("XDG_RUNTIME_DIR")) {
		if runtime, err = fallbackRuntime(getenv, def); err != nil {
			return Dirs{}, err
		}
	}
	return Dirs{
		Home:    home,
		Config:  base("XDG_CONFIG_HOME", def.Config),
		State:   base("XDG_STATE_HOME", def.State),
		Data:    base("XDG_DATA_HOME", def.Data),
		Cache:   base("XDG_CACHE_HOME", def.Cache),
		Runtime: runtime,
	}, nil
}
