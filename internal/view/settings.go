package view

import (
	"net/url"

	"github.com/mrqwer/cairn/v4/internal/config"
	"github.com/mrqwer/cairn/v4/internal/ui"
)

// SettingJSON is one configuration key in config explain --json: its
// effective value, the layer and file that set it, and whether that layer
// is not the built-in defaults.
type SettingJSON struct {
	Key     string `json:"key"`
	Value   string `json:"value"`
	Layer   string `json:"layer"`
	File    string `json:"file"`
	Changed bool   `json:"changed"`
}

// Settings lists every known key of cfg (sorted, [] when none), with the
// layer prov records for it.
func Settings(cfg *config.Config, prov config.Provenance) []SettingJSON {
	out := []SettingJSON{}
	for _, k := range config.Keys() {
		out = append(out, Setting(cfg, prov, k))
	}
	return out
}

// Setting is key of cfg; an unknown key has an empty value. The value is
// Safe; the key, layer and file (a path) are one-line.
func Setting(cfg *config.Config, prov config.Provenance, key string) SettingJSON {
	v, _ := cfg.Value(key)
	v = MaskSetting(key, v)
	o := prov[key]
	return SettingJSON{Key: ui.SafeLine(key), Value: Safe(v), Layer: ui.SafeLine(o.Layer), File: ui.SafeLine(o.File), Changed: o.Layer != "defaults"}
}

// MaskSetting is v as a list shows it: notify.url's path is a bearer
// secret (an ntfy topic), so only its scheme and host show, then "/…".
// Only the single-key get (cairn settings notify.url) prints it whole.
func MaskSetting(key, v string) string {
	if key != "notify.url" || v == "" {
		return v
	}
	u, err := url.Parse(v)
	if err != nil || u.Host == "" {
		return "…"
	}
	if (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == "" {
		return u.Scheme + "://" + u.Host
	}
	return u.Scheme + "://" + u.Host + "/…"
}
