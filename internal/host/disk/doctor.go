package disk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
)

// genericCacheMin is the size from which a ~/.cache child is listed (a seam
// for tests).
var genericCacheMin int64 = 1 << 30

// IDContainers is the doctor id of the container cleanup row.
const IDContainers = "disk.containers"

type containersCheck struct {
	cfg      config.Containers
	lookPath func(string) (string, error)
}

// ContainersCheck reports, as information, that container cleanup is off
// while docker or podman is installed, and names the setting to enable.
func ContainersCheck(cfg config.Containers, lookPath func(string) (string, error)) doctor.Check {
	return containersCheck{cfg, lookPath}
}

func (c containersCheck) ID() string    { return IDContainers }
func (c containersCheck) Title() string { return "Container cleanup" }

func (c containersCheck) Run(context.Context) doctor.Result {
	r := doctor.Result{ID: IDContainers, Title: c.Title()}
	tool := ""
	for _, n := range []string{"docker", "podman"} {
		if _, err := c.lookPath(n); err == nil {
			tool = n
			break
		}
	}
	switch {
	case tool == "":
		r.Status, r.Evidence = doctor.Skip, "docker or podman not installed"
	case c.cfg.Manage:
		r.Status, r.Evidence = doctor.OK, tool+" build cache and dangling images are pruned weekly"
	default:
		r.Status, r.Evidence = doctor.OK, "info: "+tool+" is installed; container cleanup is off (opt-in)"
		r.Fix = "set host.disk.containers.manage = true to prune build cache and dangling images weekly"
	}
	return r
}

// CheckEnv is everything the disk rows read. Every field is a seam: a test
// fills it with temp dirs and fakes.
type CheckEnv struct {
	Root       fsx.Root
	Home       string
	PkgManager string
	Mounts     func() ([]Usage, error)
	State      WatchState
	Events     []events.Event
	Runner     execx.Runner
	LookPath   func(string) (string, error)
	// UnitState answers `systemctl [--user] is-enabled unit`.
	UnitState func(user bool, unit string) string
	Now       func() time.Time
	Walker    Walker
	// TimerMTime is the mtime of the cairn-disk-clean.timer unit file; ok
	// is false when it does not exist.
	TimerMTime func() (mtime time.Time, ok bool)
}

// Doctor row ids.
const (
	IDUsage    = "host.disk.usage"
	IDClean    = "host.disk.clean"
	IDVolumes  = "host.disk.volumes"
	IDPkgCache = "host.disk.pkgcache"
	IDTmpfiles = "host.disk.tmpfiles"
	IDCache    = "host.disk.cache"

	cleanStale     = 14 * 24 * time.Hour
	volumesTimeout = 5 * time.Second
	maxVolumeNames = 10
	volumesCmdText = "docker system df -v --format '{{json .}}'"
)

// rowCheck adapts a function to doctor.Check.
type rowCheck struct {
	id, title string
	run       func(context.Context) doctor.Result
}

func (c rowCheck) ID() string    { return c.id }
func (c rowCheck) Title() string { return c.title }
func (c rowCheck) Run(ctx context.Context) doctor.Result {
	r := c.run(ctx)
	r.ID, r.Title = c.id, c.title
	return r
}

func (e CheckEnv) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e CheckEnv) have(name string) bool {
	if e.LookPath == nil {
		return false
	}
	_, err := e.LookPath(name)
	return err == nil
}

func (e CheckEnv) unitState(user bool, unit string) string {
	if e.UnitState == nil {
		return "unknown"
	}
	return e.UnitState(user, unit)
}

// Checks returns the disk doctor rows. They only read: the watch state, the
// event log, `docker system df` (5 s at most) and sizes of declared caches.
// The tmpfiles row exists only when temp rules are configured.
func Checks(cfg config.Disk, env CheckEnv) []doctor.Check {
	out := []doctor.Check{
		rowCheck{IDUsage, "Disk usage", func(context.Context) doctor.Result { return usageRow(cfg.Watch, env) }},
		rowCheck{IDClean, "Disk cleanup", func(context.Context) doctor.Result { return cleanRow(env) }},
		rowCheck{IDVolumes, "Unused container volumes", func(ctx context.Context) doctor.Result { return volumesRow(ctx, env) }},
		rowCheck{IDPkgCache, "Package cache", func(context.Context) doctor.Result { return pkgCacheRow(cfg.PackageCache, env) }},
	}
	if len(cfg.Tmp) > 0 {
		out = append(out, rowCheck{IDTmpfiles, "Temp file cleanup", func(context.Context) doctor.Result { return tmpfilesRow(env) }})
	}
	return append(out, rowCheck{IDCache, "User caches", func(context.Context) doctor.Result { return cacheRow(cfg, env) }})
}

func usageRow(w config.DiskWatch, env CheckEnv) doctor.Result {
	us, err := env.Mounts()
	if err != nil && len(us) == 0 {
		return doctor.Result{Status: doctor.Unknown, Evidence: "cannot read disk usage: " + err.Error()}
	}
	status := doctor.OK
	var parts []string
	for _, u := range us {
		if u.Failed {
			continue
		}
		switch lvl := levelOf(u.Pct, w); lvl {
		case LevelCrit:
			status = doctor.Crit
			parts = append(parts, fmt.Sprintf("%s %d%% (crit %s)", u.Dir, u.Pct, w.Critical))
		case LevelWarn:
			if status != doctor.Crit {
				status = doctor.Warn
			}
			parts = append(parts, fmt.Sprintf("%s %d%% (warn %s)", u.Dir, u.Pct, w.Warn))
		default:
			parts = append(parts, fmt.Sprintf("%s %d%%", u.Dir, u.Pct))
		}
	}
	if len(parts) == 0 {
		parts = []string{"no watched filesystems"}
	}
	ev := strings.Join(parts, ", ")
	if top := recentGrowth(w.Roots, env); len(top) > 0 {
		var gs []string
		for i, g := range top {
			if i == topGrowth {
				break
			}
			gs = append(gs, fmt.Sprintf("%s +%s", g.Dir, humanBytes(g.Delta)))
		}
		ev += "; top growth: " + strings.Join(gs, ", ")
	}
	for _, n := range GrowthNotes(&env.State) {
		ev += "; " + n
	}
	r := doctor.Result{Status: status, Evidence: ev}
	if status != doctor.OK {
		r.Fix = "cairn host disk-clean"
	}
	return r
}

// recentGrowth is the growth of the newest sample against the newest sample
// at least a week older.
func recentGrowth(roots []string, env CheckEnv) []Growth {
	ss := env.State.Samples
	if len(ss) == 0 {
		return nil
	}
	last := ss[len(ss)-1]
	return growth(last.Dirs, roots, env.Home, baseline(ss[:len(ss)-1], last.TS))
}

func cleanRow(env CheckEnv) doctor.Result {
	type last struct {
		ts     time.Time
		result string
		freed  int64
	}
	rules := map[string]last{}
	var newest time.Time
	for _, e := range env.Events {
		if e.Kind != events.KindDiskClean {
			continue
		}
		rule, _ := e.Data["target"].(string)
		if rule == "" {
			continue
		}
		if p, ok := rules[rule]; ok && p.ts.After(e.TS) {
			continue
		}
		res, _ := e.Data["result"].(string)
		rules[rule] = last{e.TS, res, intOf(e.Data["bytes_freed"])}
		if e.TS.After(newest) {
			newest = e.TS
		}
	}
	fix := "systemctl --user start cairn-disk-clean.service"
	if len(rules) == 0 {
		if env.TimerMTime != nil {
			if mt, ok := env.TimerMTime(); ok && env.now().Sub(mt) > cleanStale {
				return doctor.Result{Status: doctor.Warn,
					Evidence: "cleanup has not run in " + ageText(env.now().Sub(mt)) + " since the timer was installed", Fix: fix}
			}
		}
		return doctor.Result{Status: doctor.OK, Evidence: "not run yet"}
	}
	names := make([]string, 0, len(rules))
	for n := range rules {
		names = append(names, n)
	}
	sort.Strings(names)
	status := doctor.OK
	var parts []string
	for _, n := range names {
		l := rules[n]
		switch l.result {
		case "failed":
			status = doctor.Warn
			parts = append(parts, n+" failed")
		case "skipped":
			parts = append(parts, n+" skipped")
		default:
			parts = append(parts, fmt.Sprintf("%s %s freed", n, humanBytes(l.freed)))
		}
	}
	age := env.now().Sub(newest)
	ev := fmt.Sprintf("last run %s ago: %s", ageText(age), strings.Join(parts, ", "))
	if age > cleanStale {
		status = doctor.Warn
	}
	r := doctor.Result{Status: status, Evidence: ev}
	if status != doctor.OK {
		r.Fix = fix
	}
	return r
}

func ageText(d time.Duration) string {
	if d >= 24*time.Hour {
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	}
	if d >= time.Hour {
		return strconv.Itoa(int(d/time.Hour)) + "h"
	}
	return "under 1h"
}

func intOf(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case int:
		return int64(n)
	case float64:
		return int64(n)
	}
	return 0
}

type volume struct {
	Name  string
	Links any
	Size  string
}

func (v volume) unused() bool {
	switch l := v.Links.(type) {
	case string:
		return l == "0"
	case float64:
		return l == 0
	}
	return false
}

// parseVolumes reads the output of `docker system df -v --format '{{json .}}'`:
// a JSON object with a Volumes array (or a stream of volume objects).
func parseVolumes(b []byte) ([]volume, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	var out []volume
	for {
		var o struct {
			Volumes []volume
			Name    string
			Links   any
			Size    string
		}
		err := dec.Decode(&o)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		out = append(out, o.Volumes...)
		if o.Name != "" {
			out = append(out, volume{o.Name, o.Links, o.Size})
		}
	}
}

// parseDecimalSize reads docker's "2.1GB", "12.29kB", "0B".
func parseDecimalSize(s string) int64 {
	s = strings.TrimSpace(s)
	for _, u := range []struct {
		suffix string
		mult   float64
	}{{"TB", 1e12}, {"GB", 1e9}, {"MB", 1e6}, {"kB", 1e3}, {"KB", 1e3}, {"B", 1}} {
		if n, ok := strings.CutSuffix(s, u.suffix); ok {
			f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
			if err != nil {
				return 0
			}
			return int64(f * u.mult)
		}
	}
	return 0
}

func decimalText(n int64) string {
	switch {
	case n >= 1e12:
		return fmt.Sprintf("%.1fT", float64(n)/1e12)
	case n >= 1e9:
		return fmt.Sprintf("%.1fG", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.1fK", float64(n)/1e3)
	}
	return fmt.Sprintf("%dB", n)
}

// volumesRow only reports: it is never warn or critical, and no command it
// runs can remove anything. docker is preferred; podman lists names only.
func volumesRow(ctx context.Context, env CheckEnv) doctor.Result {
	if env.have("docker") {
		return dockerVolumes(ctx, env)
	}
	if env.have("podman") {
		return podmanVolumes(ctx, env)
	}
	return doctor.Result{Status: doctor.Skip, Evidence: "docker or podman not installed"}
}

func podmanVolumes(ctx context.Context, env CheckEnv) doctor.Result {
	ctx, cancel := context.WithTimeout(ctx, volumesTimeout)
	defer cancel()
	b, err := env.Runner.Run(ctx, "podman", "volume", "ls", "--filter", "dangling=true", "--format", "{{.Name}}")
	if err != nil {
		return doctor.Result{Status: doctor.Skip, Evidence: "cannot list volumes (podman volume ls failed)"}
	}
	names := strings.Fields(string(b))
	if len(names) == 0 {
		return doctor.Result{Status: doctor.OK, Evidence: "no unused volumes"}
	}
	return doctor.Result{Status: doctor.OK,
		Evidence: fmt.Sprintf("%d unused volumes: %s", len(names), nameList(names)),
		Fix:      "podman volume rm <name> (your data: review first)"}
}

func dockerVolumes(ctx context.Context, env CheckEnv) doctor.Result {
	ctx, cancel := context.WithTimeout(ctx, volumesTimeout)
	defer cancel()
	b, err := env.Runner.Run(ctx, "docker", "system", "df", "-v", "--format", "{{json .}}")
	if err != nil {
		return doctor.Result{Status: doctor.Skip, Evidence: "cannot list volumes (" + volumesCmdText + " failed)"}
	}
	vs, err := parseVolumes(b)
	if err != nil {
		return doctor.Result{Status: doctor.Skip, Evidence: "cannot read the volume list: " + err.Error()}
	}
	var names []string
	var total int64
	for _, v := range vs {
		if v.unused() {
			names = append(names, v.Name)
			total += parseDecimalSize(v.Size)
		}
	}
	if len(names) == 0 {
		return doctor.Result{Status: doctor.OK, Evidence: "no unused volumes"}
	}
	return doctor.Result{Status: doctor.OK,
		Evidence: fmt.Sprintf("%d unused volumes, %s: %s", len(names), decimalText(total), nameList(names)),
		Fix:      "docker volume rm <name> (your data: review first)"}
}

func pkgCacheRow(pc config.PackageCache, env CheckEnv) doctor.Result {
	if !pc.Manage {
		return doctor.Result{Status: doctor.Skip, Evidence: "package cache cleanup is off (host.disk.package_cache.manage)"}
	}
	switch env.PkgManager {
	case "pacman":
		if !env.have("paccache") {
			return doctor.Result{Status: doctor.Warn, Evidence: "pacman-contrib is not installed, so the package cache is never trimmed",
				Fix: "install pacman-contrib, then cairn host apply"}
		}
		if st := env.unitState(false, "paccache.timer"); st != "enabled" {
			return doctor.Result{Status: doctor.Warn, Evidence: "paccache.timer is " + st, Fix: "cairn host apply"}
		}
		return doctor.Result{Status: doctor.OK, Evidence: fmt.Sprintf("paccache.timer enabled, keeps %d versions", pc.Keep)}
	case "apt":
		return doctor.Result{Status: doctor.Skip, Evidence: "not automatic on apt; run `sudo apt-get autoclean` now and then"}
	case "dnf":
		return doctor.Result{Status: doctor.Skip, Evidence: "not automatic on dnf; run `sudo dnf clean packages` now and then"}
	}
	return doctor.Result{Status: doctor.Skip, Evidence: "no supported package manager"}
}

func tmpfilesRow(env CheckEnv) doctor.Result {
	const unit = "systemd-tmpfiles-clean.timer"
	switch st := env.unitState(true, unit); st {
	case "enabled", "enabled-runtime", "static":
		return doctor.Result{Status: doctor.OK, Evidence: unit + " " + st}
	default:
		return doctor.Result{Status: doctor.Warn, Evidence: "user " + unit + " is " + st + ", so the temp rules never run",
			Fix: "systemctl --user enable --now " + unit}
	}
}

// dirBytes sums the regular files under p, not following symlinks; ok is
// false when the walk was cut short or failed.
func dirBytes(w Walker, p string) (n int64, ok bool) {
	fs, err := w.Files(p)
	for _, f := range fs {
		n += f.Size
	}
	return n, err == nil
}

// cacheRow warns for a known cache over its cap, and lists the other
// ~/.cache children over genericCacheMin. The listing is information only:
// those directories are never trimmed.
func cacheRow(cfg config.Disk, env CheckEnv) doctor.Result {
	var over, unknown []string
	declared := map[string]bool{}
	for _, c := range cfg.Caches {
		p := filepath.Clean(expandHome(c.Path, env.Home))
		declared[p] = true
		n, ok := dirBytes(env.Walker, p)
		switch {
		case !ok && n == 0:
			continue // absent or unreadable
		case n > c.Max.Bytes:
			over = append(over, fmt.Sprintf("%s %s (cap %s)", c.Name, humanBytes(n), c.Max))
		case !ok:
			unknown = append(unknown, c.Name)
		}
	}
	var generic []string
	home := filepath.Join(env.Home, ".cache")
	if es, err := os.ReadDir(home); err == nil {
		for _, e := range es {
			p := filepath.Join(home, e.Name())
			if declared[p] || !e.IsDir() {
				continue
			}
			if n, _ := dirBytes(env.Walker, p); n >= genericCacheMin {
				generic = append(generic, fmt.Sprintf("~/.cache/%s %s", e.Name(), humanBytes(n)))
			}
		}
	}
	r := doctor.Result{Status: doctor.OK, Evidence: "known caches within their caps"}
	var ev []string
	if len(over) > 0 {
		r.Status = doctor.Warn
		r.Fix = "cairn host disk-clean"
		ev = append(ev, "over cap: "+strings.Join(over, ", "))
	}
	if len(generic) > 0 {
		ev = append(ev, "large, not trimmed by cairn: "+strings.Join(generic, ", "))
	}
	if len(unknown) > 0 {
		ev = append(ev, "too large to measure: "+strings.Join(unknown, ", "))
	}
	if len(ev) > 0 {
		r.Evidence = strings.Join(ev, "; ")
	}
	return r
}

const unitProbeTimeout = 5 * time.Second

// UnitStateProbe returns a CheckEnv.UnitState that asks
// `systemctl [--user] is-enabled` through r, 5 s at most per call.
func UnitStateProbe(ctx context.Context, r execx.Runner) func(user bool, unit string) string {
	return func(user bool, unit string) string {
		args := []string{"is-enabled", unit}
		if user {
			args = []string{"--user", "is-enabled", unit}
		}
		ctx, cancel := context.WithTimeout(ctx, unitProbeTimeout)
		defer cancel()
		// is-enabled exits non-zero for disabled units; its output is the state.
		out, _ := r.Run(ctx, "systemctl", args...)
		if s, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n"); s != "" {
			return s
		}
		return "unknown"
	}
}

// nameList joins up to maxVolumeNames names, then "... and N more".
func nameList(names []string) string {
	if len(names) <= maxVolumeNames {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s ... and %d more", strings.Join(names[:maxVolumeNames], ", "), len(names)-maxVolumeNames)
}
