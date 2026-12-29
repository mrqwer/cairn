package host

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// settingsPath is the per-host claude settings file (hooks).
func settingsPath(dir, id string) string { return filepath.Join(dir, id+"-settings.json") }

// writeInfo writes the registry file atomically (0600).
func writeInfo(dir string, info Info) error {
	b, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+info.ID+"-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(append(b, '\n'))
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Chmod(name, 0o600)
	}
	if werr == nil {
		werr = os.Rename(name, filepath.Join(dir, info.ID+".json"))
	}
	if werr != nil {
		_ = os.Remove(name)
	}
	return werr
}

// removeHostFiles removes everything a host left in dir.
func removeHostFiles(dir string, info Info) {
	_ = os.Remove(filepath.Join(dir, info.ID+".json"))
	_ = os.Remove(settingsPath(dir, info.ID))
	removeEndpoint(info)
}
