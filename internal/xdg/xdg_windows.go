//go:build windows

package xdg

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// homeDir is $HOME when absolute (tests, Git Bash), else %USERPROFILE%.
func homeDir(getenv func(string) string) (string, error) {
	for _, k := range []string{"HOME", "USERPROFILE"} {
		if v := getenv(k); filepath.IsAbs(v) {
			return v, nil
		}
	}
	return "", errors.New("xdg: neither HOME nor USERPROFILE is set to an absolute path")
}

// defaults map the XDG dirs onto the Windows known folders:
//
//	Config  %APPDATA%\cairn               (roams with the profile)
//	State   %LOCALAPPDATA%\cairn\state
//	Data    %LOCALAPPDATA%\cairn\data
//	Cache   %LOCALAPPDATA%\cairn\cache
//	Runtime %LOCALAPPDATA%\cairn\runtime  (see fallbackRuntime)
//
// A missing or relative APPDATA/LOCALAPPDATA falls back to
// <home>\AppData\Roaming and <home>\AppData\Local.
func defaults(getenv func(string) string, home string) Dirs {
	known := func(env, def string) string {
		if v := getenv(env); filepath.IsAbs(v) {
			return v
		}
		return filepath.Join(home, "AppData", def)
	}
	local := filepath.Join(known("LOCALAPPDATA", "Local"), app)
	return Dirs{
		Config:  filepath.Join(known("APPDATA", "Roaming"), app),
		State:   filepath.Join(local, "state"),
		Data:    filepath.Join(local, "data"),
		Cache:   filepath.Join(local, "cache"),
		Runtime: filepath.Join(local, "runtime"),
	}
}

// fallbackRuntime is the per-user runtime dir under %LOCALAPPDATA%: the
// profile's ACL already keeps other users out, so there is no shared /tmp
// to guard against.
func fallbackRuntime(_ func(string) string, def Dirs) (string, error) {
	if err := os.MkdirAll(def.Runtime, 0o700); err != nil {
		return "", fmt.Errorf("xdg: runtime dir: %w", err)
	}
	return def.Runtime, nil
}
