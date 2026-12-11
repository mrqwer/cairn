package config

import (
	"fmt"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Calendar intervals systemd timers are generated for.
var (
	watchIntervals  = []time.Duration{5 * time.Minute, 10 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour}
	wipIntervals    = []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute, 30 * time.Minute}
	targetIntervals = []time.Duration{15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 3 * time.Hour,
		4 * time.Hour, 6 * time.Hour, 8 * time.Hour, 12 * time.Hour, 24 * time.Hour}
)

var targetNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// reservedTargetNames name cairn's own backup units and doctor rows.
var reservedTargetNames = map[string]bool{"verify": true, "tool": true, "large": true}

func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

func spans(ds []time.Duration) string {
	var out []string
	for _, d := range ds {
		out = append(out, Duration{d}.SystemdSpan())
	}
	return strings.Join(out, ", ")
}

func checkInterval(key string, d time.Duration, allowed []time.Duration, zeroOK bool) *FieldError {
	if zeroOK && d == 0 || slices.Contains(allowed, d) {
		return nil
	}
	return &FieldError{key, fmt.Sprintf("%s is not one of %s", Duration{d}.SystemdSpan(), spans(allowed))}
}

// tildePath checks a "~/..." or absolute path and returns it in the form
// "~" or "/home-relative" independent form: home-relative paths come back
// with the "~/" kept, so callers compare against ~-spelled names.
func tildePath(p string) (string, string) {
	switch {
	case p == "~":
		return "~", ""
	case strings.HasPrefix(p, "~/"):
		if msg := checkPath("/" + p[2:]); msg != "" {
			return "", msg
		}
		return p, ""
	}
	if msg := checkPath(p); msg != "" {
		return "", msg
	}
	// Spell a path under $HOME with ~ so one list of protected names fits.
	if h := os.Getenv("HOME"); h != "" && checkPath(h) == "" && h != "/" {
		if p == h {
			return "~", ""
		}
		if strings.HasPrefix(p, h+"/") {
			return "~/" + p[len(h)+1:], ""
		}
	}
	return p, ""
}

// protectedPaths are never a cache or temp path themselves.
func protectedPaths() []string {
	out := []string{"~", "/", "~/.config", "~/.local/share"}
	for _, e := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		if v := os.Getenv(e); v != "" && checkPath(v) == "" {
			if t, _ := tildePath(v); t != "" {
				out = append(out, t)
			}
		}
	}
	return out
}

// secretTrees are directories nothing inside may be cleaned.
func secretTrees() []string {
	out := []string{"~/.ssh", "~/.gnupg", "~/.config/cairn/secrets"}
	if v := os.Getenv("XDG_CONFIG_HOME"); v != "" && checkPath(v) == "" {
		if t, _ := tildePath(v + "/cairn/secrets"); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func within(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

// checkCleanPath validates a path cleanup may delete under.
func checkCleanPath(key, p string) *FieldError {
	t, msg := tildePath(p)
	if msg != "" {
		return &FieldError{key, fmt.Sprintf("%q %s; use ~/... or an absolute clean path", p, msg)}
	}
	if slices.Contains(protectedPaths(), t) {
		return &FieldError{key, fmt.Sprintf("%q is too broad to clean", p)}
	}
	for _, s := range secretTrees() {
		if within(t, s) {
			return &FieldError{key, fmt.Sprintf("%q is inside %s, which is never cleaned", p, s)}
		}
	}
	return nil
}

func checkRoots(key string, roots []string) []FieldError {
	var errs []FieldError
	for _, r := range roots {
		if _, msg := tildePath(r); msg != "" {
			errs = append(errs, FieldError{key, fmt.Sprintf("%q %s; use ~, ~/... or an absolute clean path", r, msg)})
		}
	}
	return errs
}

// unset reports a Disk with no setting at all (a Host built without the
// disk section, as older snapshots and callers do); it is not validated.
func (d Disk) unset() bool {
	d.Watch.Roots, d.Caches, d.Tmp = nil, nil, nil
	return reflect.DeepEqual(d, Disk{})
}

// unset reports a WIP with no setting at all.
func (w WIP) unset() bool {
	w.Roots = nil
	return reflect.DeepEqual(w, WIP{})
}

// validateDiskRoot checks the disk keys root receives: journal, coredump
// and package cache.
func (c *Config) validateDiskRoot() []FieldError {
	var errs []FieldError
	d := c.Host.Disk
	if d.unset() {
		return nil
	}
	if d.PackageCache.Keep < 0 {
		errs = append(errs, FieldError{"host.disk.package_cache.keep", fmt.Sprintf("%d is negative", d.PackageCache.Keep)})
	}
	for _, s := range []struct {
		key string
		v   Size
	}{
		{"host.disk.journal.system_max_use", d.Journal.SystemMaxUse},
		{"host.disk.journal.system_keep_free", d.Journal.SystemKeepFree},
		{"host.disk.coredump.max_use", d.Coredump.MaxUse},
	} {
		if s.v.Bytes < 0 {
			errs = append(errs, FieldError{s.key, "is negative"})
		}
	}
	return errs
}

// validateDiskUser checks the user-side disk keys: watch, caches and tmp.
func (c *Config) validateDiskUser() []FieldError {
	var errs []FieldError
	d := c.Host.Disk
	if d.unset() {
		return nil
	}
	w := d.Watch
	if w.Warn.Value >= w.Critical.Value || w.Critical.Value > 100 {
		errs = append(errs, FieldError{"host.disk.watch.warn", fmt.Sprintf("warn %s must be below critical %s, and critical at most 100%%", w.Warn, w.Critical)})
	}
	if e := checkInterval("host.disk.watch.interval", w.Interval.Duration, watchIntervals, false); e != nil {
		errs = append(errs, *e)
	}
	errs = append(errs, checkRoots("host.disk.watch.roots", w.Roots)...)
	for _, ch := range d.Caches {
		if e := checkCleanPath("host.disk.cache", ch.Path); e != nil {
			errs = append(errs, *e)
		} else if h := os.Getenv("HOME"); h != "" {
			r := CacheRoots{Home: h, CacheHome: os.Getenv("XDG_CACHE_HOME")}
			if _, err := r.Check(ch.Path); err != nil {
				errs = append(errs, FieldError{"host.disk.cache", fmt.Sprintf("%q: %v", ch.Name, err)})
			}
		}
		if ch.Max.Bytes < 0 {
			errs = append(errs, FieldError{"host.disk.cache", fmt.Sprintf("%q: max is negative", ch.Name)})
		}
	}
	for _, tm := range d.Tmp {
		if e := checkCleanPath("host.disk.tmp", tm.Path); e != nil {
			errs = append(errs, *e)
		} else if h := os.Getenv("HOME"); h != "" {
			r := CacheRoots{Home: h, CacheHome: os.Getenv("XDG_CACHE_HOME"),
				Protect: TmpProtected(os.Getenv("XDG_CONFIG_HOME"), os.Getenv("XDG_STATE_HOME"), os.Getenv("XDG_DATA_HOME"))}
			if _, err := r.CheckTmp(tm.Path); err != nil {
				errs = append(errs, FieldError{"host.disk.tmp", err.Error()})
			}
		}
	}
	return errs
}

var backupSchemes = []string{"path", "sftp", "rest", "s3", "rclone"}

// checkURL validates a target URL. Messages name the target, never the URL,
// because it may carry a credential.
func checkURL(name, kind, url string) string {
	if hasControl(url) {
		return "url contains control characters"
	}
	scheme, rest, ok := strings.Cut(url, ":")
	if !ok || !slices.Contains(backupSchemes, scheme) || rest == "" {
		return "url must start with one of path:, sftp:, rest:, s3:, rclone:"
	}
	if kind == "mirror" && scheme != "path" && scheme != "sftp" {
		return "a mirror target supports only path: and sftp: urls"
	}
	if scheme != "path" {
		after := rest
		if _, tail, ok := strings.Cut(after, "//"); ok {
			after = tail
		}
		if i := strings.IndexAny(after, "/?#"); i >= 0 {
			after = after[:i]
		}
		if scheme != "sftp" && strings.Contains(after, "@") {
			return "url carries credentials; keep them in the keyring, a 0600 password file or the tool's own config"
		}
		if at := strings.LastIndex(after, "@"); at >= 0 && strings.Contains(after[:at], ":") {
			return "url carries a password; keep credentials in the keyring or a 0600 password file"
		}
	}
	return ""
}

// CheckBackupURL validates a target url for kind ("" means snapshot). It
// returns "" when the url is valid, else a message that never quotes it.
func CheckBackupURL(kind, url string) string { return checkURL("", kind, url) }

func (c *Config) validateBackup() []FieldError {
	var errs []FieldError
	b := c.Host.Backup
	errs = append(errs, checkRoots("host.backup.roots", b.Roots)...)
	if b.MinBattery < 0 || b.MinBattery > 100 {
		errs = append(errs, FieldError{"host.backup.min_battery", fmt.Sprintf("%d is outside 0..100", b.MinBattery)})
	}
	if b.LargeFile.Bytes < 0 {
		errs = append(errs, FieldError{"host.backup.large_file", "is negative"})
	}
	for _, k := range []struct {
		name string
		v    int
	}{{"hourly", b.Keep.Hourly}, {"daily", b.Keep.Daily}, {"weekly", b.Keep.Weekly}, {"monthly", b.Keep.Monthly}} {
		if k.v < 0 {
			errs = append(errs, FieldError{"host.backup.keep." + k.name, fmt.Sprintf("%d is negative", k.v)})
		}
	}
	seen := map[string]bool{}
	for i, t := range b.Targets {
		label := t.Name
		if reservedTargetNames[t.Name] {
			errs = append(errs, FieldError{"host.backup.target", fmt.Sprintf("target %s: the name is reserved (verify, tool and large name cairn's own backup units and rows)", label)})
		} else if !targetNameRe.MatchString(t.Name) {
			label = "#" + strconv.Itoa(i+1)
			errs = append(errs, FieldError{"host.backup.target", fmt.Sprintf("target %s: name must match [a-z0-9][a-z0-9_-]{0,31}", label)})
		} else if seen[t.Name] {
			errs = append(errs, FieldError{"host.backup.target", fmt.Sprintf("target %s: name is used twice", label)})
		}
		seen[t.Name] = true
		if t.Kind != "" && t.Kind != "snapshot" && t.Kind != "mirror" {
			errs = append(errs, FieldError{"host.backup.target", fmt.Sprintf("target %s: kind must be snapshot or mirror", label)})
		}
		if msg := checkURL(label, t.Kind, t.URL); msg != "" {
			errs = append(errs, FieldError{"host.backup.target", fmt.Sprintf("target %s: %s", label, msg)})
		}
		if e := checkInterval("host.backup.target", t.Interval.Duration, targetIntervals, true); e != nil {
			errs = append(errs, FieldError{e.Key, fmt.Sprintf("target %s: interval %s", label, e.Msg)})
		}
		errs = append(errs, checkRoots("host.backup.target", t.Roots)...)
	}
	return errs
}

func (c *Config) validateWIP() []FieldError {
	var errs []FieldError
	w := c.Host.WIP
	if w.unset() {
		return nil
	}
	if e := checkInterval("host.wip.interval", w.Interval.Duration, wipIntervals, false); e != nil {
		errs = append(errs, *e)
	}
	if w.MaxRepos < 1 || w.MaxRepos > 500 {
		errs = append(errs, FieldError{"host.wip.max_repos", fmt.Sprintf("%d is outside 1..500", w.MaxRepos)})
	}
	errs = append(errs, checkRoots("host.wip.roots", w.Roots)...)
	return errs
}

func list(items ...string) string { return strings.Join(items, ", ") }

// hygieneValue is Value for the host.disk, host.backup and host.wip keys.
// Targets show their names only: a url may carry a credential.
func (c *Config) hygieneValue(key string) (string, bool) {
	h := c.Host
	d, b, w := h.Disk, h.Backup, h.WIP
	bt := strconv.FormatBool
	switch key {
	case "host.disk.watch.warn":
		return d.Watch.Warn.String(), true
	case "host.disk.watch.critical":
		return d.Watch.Critical.String(), true
	case "host.disk.watch.interval":
		return d.Watch.Interval.SystemdSpan(), true
	case "host.disk.watch.roots":
		return list(d.Watch.Roots...), true
	case "host.disk.journal.system_max_use":
		return d.Journal.SystemMaxUse.String(), true
	case "host.disk.journal.system_keep_free":
		return d.Journal.SystemKeepFree.String(), true
	case "host.disk.coredump.max_use":
		return d.Coredump.MaxUse.String(), true
	case "host.disk.package_cache.manage":
		return bt(d.PackageCache.Manage), true
	case "host.disk.package_cache.keep":
		return strconv.Itoa(d.PackageCache.Keep), true
	case "host.disk.containers.manage":
		return bt(d.Containers.Manage), true
	case "host.disk.containers.build_cache_age":
		return d.Containers.BuildCacheAge.SystemdSpan(), true
	case "host.disk.containers.prune_dangling":
		return bt(d.Containers.PruneDangling), true
	case "host.disk.containers.prune_unused_images":
		return bt(d.Containers.PruneUnusedImages), true
	case "host.disk.containers.unused_image_age":
		return d.Containers.UnusedImageAge.SystemdSpan(), true
	case "host.disk.cache":
		var s []string
		for _, ch := range d.Caches {
			s = append(s, ch.Name+"="+ch.Max.String())
		}
		return list(s...), true
	case "host.disk.tmp":
		var s []string
		for _, t := range d.Tmp {
			s = append(s, t.Path+" "+t.Age.SystemdSpan())
		}
		return list(s...), true
	case "host.disk.trash.empty":
		return bt(d.Trash.Empty), true
	case "host.disk.trash.age":
		return d.Trash.Age.SystemdSpan(), true
	case "host.backup.roots":
		return list(b.Roots...), true
	case "host.backup.excludes":
		return list(b.Excludes...), true
	case "host.backup.git_ignore":
		return bt(b.GitIgnore), true
	case "host.backup.large_file":
		return b.LargeFile.String(), true
	case "host.backup.min_battery":
		return strconv.Itoa(b.MinBattery), true
	case "host.backup.keep.hourly":
		return strconv.Itoa(b.Keep.Hourly), true
	case "host.backup.keep.daily":
		return strconv.Itoa(b.Keep.Daily), true
	case "host.backup.keep.weekly":
		return strconv.Itoa(b.Keep.Weekly), true
	case "host.backup.keep.monthly":
		return strconv.Itoa(b.Keep.Monthly), true
	case "host.backup.target":
		var s []string
		for _, t := range b.Targets {
			s = append(s, t.Name)
		}
		return list(s...), true
	case "host.wip.enable":
		return bt(w.Enable), true
	case "host.wip.roots":
		return list(w.Roots...), true
	case "host.wip.interval":
		return w.Interval.SystemdSpan(), true
	case "host.wip.max_file_size":
		return w.MaxFileSize.String(), true
	case "host.wip.expire":
		return w.Expire.SystemdSpan(), true
	case "host.wip.size_cap":
		return w.SizeCap.String(), true
	case "host.wip.max_repos":
		return strconv.Itoa(w.MaxRepos), true
	}
	return "", false
}
