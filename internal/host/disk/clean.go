package disk

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/execx"
)

// Rule names.
const (
	RuleBuildCache   = "containers.build-cache"
	RuleDangling     = "containers.images-dangling"
	RuleUnusedImages = "containers.images-unused"
	RuleTrash        = "trash"
	cacheRulePrefix  = "cache."
)

// CleanStep is one rule's planned work: a command to run, or files to remove
// (absolute paths under the rule's declared root), with the bytes they hold.
type CleanStep struct {
	Rule   string   `json:"rule"`
	Desc   string   `json:"desc"`
	Cmd    []string `json:"cmd,omitempty"`
	Remove []string `json:"remove,omitempty"`
	Bytes  int64    `json:"bytes"`

	// root is the identity of the rule's root recorded by Plan; Run
	// refuses to remove anything when it no longer matches.
	root rootID
}

// rootID identifies an opened root directory.
type rootID struct {
	path          string
	dev, ino, mnt uint64
}

// Cleaner plans and runs the disk-clean job.
type Cleaner struct {
	Cfg  config.Disk
	Home string
	// CacheHome is $XDG_CACHE_HOME as set (no app suffix), Projects the
	// workspace project roots; both feed config.CacheRoots.
	CacheHome string
	Projects  []string
	Runner    execx.Runner
	LookPath  func(string) (string, error)
	Walker    Walker
	Now       func() time.Time
}

func (c Cleaner) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Plan lists the steps to run and, as "rule: reason", the rules skipped.
// It runs only read-only commands (docker info).
func (c Cleaner) Plan(ctx context.Context) ([]CleanStep, []string) {
	var steps []CleanStep
	var skipped []string
	if c.Cfg.Containers.Manage {
		s, sk := c.planContainers(ctx)
		steps, skipped = append(steps, s...), append(skipped, sk...)
	}
	for _, cc := range c.Cfg.Caches {
		s, reason := c.planCache(cc)
		switch {
		case reason != "":
			skipped = append(skipped, cacheRulePrefix+cc.Name+": "+reason)
		case s != nil:
			steps = append(steps, *s)
		}
	}
	if c.Cfg.Trash.Empty {
		s, reason := c.planTrash()
		switch {
		case reason != "":
			skipped = append(skipped, RuleTrash+": "+reason)
		case s != nil:
			steps = append(steps, *s)
		}
	}
	return steps, skipped
}

func hours(d time.Duration) string { return "until=" + hoursOf(d) }

func hoursOf(d time.Duration) string { return strconv.FormatInt(int64(d/time.Hour), 10) + "h" }

func (c Cleaner) engine(ctx context.Context) string {
	if _, err := c.LookPath("docker"); err == nil {
		if _, err := c.Runner.Run(ctx, "docker", "info"); err == nil {
			return "docker"
		}
	}
	if _, err := c.LookPath("podman"); err == nil {
		return "podman"
	}
	return ""
}

// planContainers never prunes volumes: no command here names one.
func (c Cleaner) planContainers(ctx context.Context) ([]CleanStep, []string) {
	cc := c.Cfg.Containers
	eng := c.engine(ctx)
	if eng == "" {
		return nil, []string{"containers: docker or podman not installed"}
	}
	build := []string{"docker", "builder", "prune", "--force", "--filter", hours(cc.BuildCacheAge.Duration)}
	if eng == "podman" {
		build = []string{"podman", "system", "prune", "--force", "--filter", hours(cc.BuildCacheAge.Duration)}
	}
	steps := []CleanStep{{Rule: RuleBuildCache, Desc: eng + " build cache older than " + hoursOf(cc.BuildCacheAge.Duration), Cmd: build}}
	if cc.PruneDangling {
		steps = append(steps, CleanStep{Rule: RuleDangling, Desc: eng + " dangling images", Cmd: []string{eng, "image", "prune", "--force"}})
	}
	if cc.PruneUnusedImages {
		steps = append(steps, CleanStep{Rule: RuleUnusedImages, Desc: eng + " images unused for " + hoursOf(cc.UnusedImageAge.Duration),
			Cmd: []string{eng, "image", "prune", "--all", "--force", "--filter", hours(cc.UnusedImageAge.Duration)}})
	}
	return steps, nil
}

// cleanRoot resolves a declared cache path through config.CacheRoots: no
// symlink below home, strictly inside home or the cache directory, clear
// of secrets, keyrings, config and project roots.
func (c Cleaner) cleanRoot(p string) (string, error) {
	return config.CacheRoots{Home: c.Home, CacheHome: c.CacheHome, Projects: c.Projects}.Check(p)
}

// rootFor returns the resolved root of a rule, from config (never from the
// step), so a step cannot widen what Run may delete.
func (c Cleaner) rootFor(rule string) (string, error) {
	if rule == RuleTrash {
		if !c.Cfg.Trash.Empty {
			return "", errors.New("trash emptying is not enabled")
		}
		return c.trashDir()
	}
	if name, ok := strings.CutPrefix(rule, cacheRulePrefix); ok {
		for _, cc := range c.Cfg.Caches {
			if cc.Name == name {
				return c.cleanRoot(cc.Path)
			}
		}
	}
	return "", fmt.Errorf("unknown rule %q", rule)
}

// openRoot opens the resolved path from "/" one component at a time with
// O_NOFOLLOW, so no symlink anywhere on the way is followed.
func openRoot(path string) (int, rootID, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return -1, rootID{}, errors.New("unclean root")
	}
	fd, err := unix.Open("/", dirFlags, 0)
	if err != nil {
		return -1, rootID{}, err
	}
	for _, comp := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if comp == "" {
			continue
		}
		nfd, err := unix.Openat(fd, comp, dirFlags, 0)
		_ = unix.Close(fd)
		if err != nil {
			return -1, rootID{}, err
		}
		fd = nfd
	}
	id, err := fdID(fd)
	if err != nil {
		_ = unix.Close(fd)
		return -1, rootID{}, err
	}
	id.path = path
	return fd, id, nil
}

func fdID(fd int) (rootID, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return rootID{}, err
	}
	m, err := mntID(fd, "")
	if err != nil {
		return rootID{}, err
	}
	return rootID{dev: uint64(st.Dev), ino: st.Ino, mnt: m}, nil //nolint:unconvert // Dev is not uint64 on every platform
}

// identify records the identity of a resolved root for Run.
func identify(path string) (rootID, error) {
	fd, id, err := openRoot(path)
	if err != nil {
		return rootID{}, err
	}
	_ = unix.Close(fd)
	return id, nil
}

func (c Cleaner) planCache(cc config.Cache) (*CleanStep, string) {
	root, err := c.cleanRoot(cc.Path)
	if err != nil {
		return nil, err.Error()
	}
	if cc.Max.Bytes <= 0 {
		return nil, "no size cap"
	}
	if _, err := os.Lstat(root); errors.Is(err, fs.ErrNotExist) {
		return nil, "" // nothing to trim
	}
	id, err := identify(root)
	if err != nil {
		return nil, err.Error()
	}
	files, err := c.Walker.Files(root)
	if errors.Is(err, ErrWalkLimit) {
		return nil, "walk limit reached, not trimmed"
	}
	if err != nil {
		return nil, err.Error()
	}
	var total int64
	for _, f := range files {
		total += f.Size
	}
	if total <= cc.Max.Bytes {
		return nil, ""
	}
	sort.Slice(files, func(i, j int) bool {
		if !files[i].MTime.Equal(files[j].MTime) {
			return files[i].MTime.Before(files[j].MTime)
		}
		return files[i].Path < files[j].Path
	})
	target := cc.Max.Bytes * 9 / 10
	s := &CleanStep{root: id, Rule: cacheRulePrefix + cc.Name, Desc: fmt.Sprintf("trim %s (%d bytes) to 90%% of %s, oldest first", cc.Path, total, cc.Max)}
	for _, f := range files {
		if total <= target {
			break
		}
		s.Remove = append(s.Remove, f.Path)
		s.Bytes += f.Freed()
		total -= f.Size
	}
	return s, ""
}

func (c Cleaner) trashDir() (string, error) {
	return config.CacheRoots{Home: c.Home}.Check("~/.local/share/Trash")
}

// trashName reports whether base is one plain path element: not empty,
// no "/", and not made of dots only (".", "..", "...").
func trashName(base string) bool {
	return base != "" && !strings.Contains(base, "/") && strings.Trim(base, ".") != ""
}

// planTrash pairs files/<x> with info/<x>.trashinfo older than the age. A
// trashed directory is listed in post-order; one that holds another device
// or is past the walk limits is left alone. An info file whose entry is
// already gone is removed alone.
func (c Cleaner) planTrash() (*CleanStep, string) {
	dir, err := c.trashDir()
	if err != nil {
		return nil, err.Error()
	}
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return nil, ""
	}
	id, err := identify(dir)
	if err != nil {
		return nil, err.Error()
	}
	infoDir := filepath.Join(dir, "info")
	names, err := readNames(infoDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ""
	}
	if err != nil {
		return nil, err.Error()
	}
	sort.Strings(names)
	cutoff := c.now().Add(-c.Cfg.Trash.Age.Duration)
	s := &CleanStep{root: id, Rule: RuleTrash, Desc: "empty trash entries deleted before " + cutoff.Format(time.DateOnly)}
	for _, n := range names {
		base, ok := strings.CutSuffix(n, ".trashinfo")
		if !ok || !trashName(base) {
			continue
		}
		info := filepath.Join(infoDir, n)
		ifi, err := os.Lstat(info)
		if err != nil || !ifi.Mode().IsRegular() {
			continue
		}
		when, ok := deletionDate(info)
		if !ok || !when.Before(cutoff) {
			continue
		}
		f := filepath.Join(dir, "files", base)
		if filepath.Dir(f) != filepath.Join(dir, "files") {
			continue
		}
		fi, err := os.Lstat(f)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			continue
		case fi.IsDir():
			es, foreign, werr := c.Walker.walk(f)
			if werr != nil || len(foreign) > 0 {
				continue
			}
			for _, e := range es {
				s.Remove = append(s.Remove, e.path)
				if e.info.Mode().IsRegular() && nlinkOf(e.info) <= 1 {
					s.Bytes += e.info.Size()
				}
			}
			s.Remove = append(s.Remove, f)
		default:
			s.Remove = append(s.Remove, f)
			if fi.Mode().IsRegular() && nlinkOf(fi) <= 1 {
				s.Bytes += fi.Size()
			}
		}
		s.Remove = append(s.Remove, info)
	}
	if len(s.Remove) == 0 {
		return nil, ""
	}
	return s, ""
}

func deletionDate(path string) (time.Time, bool) {
	b, err := os.ReadFile(path) //nolint:gosec // path is under the trash info dir
	if err != nil || len(b) > 64<<10 {
		return time.Time{}, false
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(strings.TrimSpace(sc.Text()), "DeletionDate="); ok {
			t, err := time.ParseInLocation("2006-01-02T15:04:05", v, time.Local)
			return t, err == nil
		}
	}
	return time.Time{}, false
}

// Run runs each step and appends one disk.clean event per rule. A failing
// rule does not stop the others; the failures are returned joined.
func (c Cleaner) Run(ctx context.Context, steps []CleanStep, log events.Log) error {
	var errs []error
	for _, s := range steps {
		freed, skipped, err := c.runStep(ctx, s)
		data := map[string]any{"target": s.Rule, "bytes_freed": freed, "result": "ok"}
		if skipped > 0 {
			data["skipped_paths"] = skipped
		}
		if err != nil {
			data["result"], data["reason"] = "failed", err.Error()
			errs = append(errs, fmt.Errorf("%s: %w", s.Rule, err))
		}
		if lerr := Record(log, data); lerr != nil {
			errs = append(errs, lerr)
		}
	}
	return errors.Join(errs...)
}

// RecordSkipped appends a skipped disk.clean event for each "rule: reason".
func RecordSkipped(log events.Log, skipped []string) error {
	var errs []error
	for _, sk := range skipped {
		rule, reason, _ := strings.Cut(sk, ": ")
		errs = append(errs, Record(log, map[string]any{"target": rule, "result": "skipped", "reason": reason}))
	}
	return errors.Join(errs...)
}

// Record appends one disk.clean event.
func Record(log events.Log, data map[string]any) error {
	boot, _ := events.CurrentBoot(log.Root)
	return log.Append(events.Event{TS: time.Now().UTC(), Boot: boot, Source: "disk-clean", Kind: events.KindDiskClean, Data: data})
}

func (c Cleaner) runStep(ctx context.Context, s CleanStep) (freed int64, skipped int, err error) {
	if len(s.Cmd) > 0 {
		if !strings.HasPrefix(s.Rule, "containers.") || (s.Cmd[0] != "docker" && s.Cmd[0] != "podman") {
			return 0, 0, errors.New("refusing a command outside the container rules")
		}
		if out, err := c.Runner.Run(ctx, s.Cmd[0], s.Cmd[1:]...); err != nil {
			return 0, 0, fmt.Errorf("%w: %s", err, firstLine(out))
		}
	}
	if len(s.Remove) == 0 {
		return 0, 0, nil
	}
	root, err := c.rootFor(s.Rule)
	if err != nil {
		return 0, 0, err
	}
	if s.root.path == "" || s.root.path != root {
		return 0, 0, errors.New("root not recorded by plan or changed since")
	}
	rfd, id, err := openRoot(root)
	if err != nil {
		return 0, 0, fmt.Errorf("open root: %w", err)
	}
	defer func() { _ = unix.Close(rfd) }()
	if id != s.root {
		return 0, 0, errors.New("root changed since plan (device, inode or mount)")
	}
	trash := s.Rule == RuleTrash
	for _, p := range s.Remove {
		if ctx.Err() != nil {
			return freed, skipped, ctx.Err()
		}
		if trash && filepath.Dir(p) == filepath.Join(root, "info") {
			// Keep the info while its entry is still there.
			base := strings.TrimSuffix(filepath.Base(p), ".trashinfo")
			if !trashName(base) {
				skipped++
				continue
			}
			if _, err := os.Lstat(filepath.Join(root, "files", base)); !errors.Is(err, fs.ErrNotExist) {
				skipped++
				continue
			}
		}
		n, err := removeUnder(rfd, id, p, trash)
		if err != nil {
			skipped++
			continue
		}
		freed += n
	}
	return freed, skipped, nil
}

func firstLine(b []byte) string {
	l, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	return l
}

const dirFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

// sameMount checks that fd (opened as name under parent) is on the root's
// device and mount.
func sameMount(parent, fd int, name string, id rootID) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	m1, err1 := mntID(fd, "")
	m2, err2 := mntID(parent, name)
	if uint64(st.Dev) != id.dev || err1 != nil || err2 != nil || m1 != id.mnt || m2 != id.mnt { //nolint:unconvert // Dev is not uint64 on every platform
		return errors.New("other device or mount")
	}
	return nil
}

// removeUnder removes p, which must be strictly below the opened root,
// descending from rfd one directory at a time with O_NOFOLLOW and checking
// every directory and p against the root's device and mount id. Only
// regular files are removed, plus (when trash) symlinks themselves and
// empty directories. It returns the bytes freed; a file with other hard
// links frees nothing.
func removeUnder(rfd int, id rootID, p string, trash bool) (int64, error) {
	if !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return 0, errors.New("unclean path")
	}
	rel, err := filepath.Rel(id.path, p)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return 0, errors.New("outside root")
	}
	parts := strings.Split(rel, "/")
	fd, err := unix.Dup(rfd)
	if err != nil {
		return 0, err
	}
	defer func() { _ = unix.Close(fd) }()
	for _, d := range parts[:len(parts)-1] {
		nfd, err := unix.Openat(fd, d, dirFlags, 0)
		if err != nil {
			return 0, err
		}
		merr := sameMount(fd, nfd, d, id)
		_ = unix.Close(fd)
		fd = nfd
		if merr != nil {
			return 0, merr
		}
	}
	leaf := parts[len(parts)-1]
	var st unix.Stat_t
	if err := unix.Fstatat(fd, leaf, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return 0, err
	}
	if m, err := mntID(fd, leaf); uint64(st.Dev) != id.dev || err != nil || m != id.mnt { //nolint:unconvert // Dev is not uint64 on every platform
		return 0, errors.New("other device or mount")
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG:
		freed := st.Size
		if st.Nlink > 1 {
			freed = 0
		}
		return freed, unix.Unlinkat(fd, leaf, 0)
	case unix.S_IFLNK:
		if trash {
			return 0, unix.Unlinkat(fd, leaf, 0)
		}
	case unix.S_IFDIR:
		if trash {
			return 0, unix.Unlinkat(fd, leaf, unix.AT_REMOVEDIR)
		}
	}
	return 0, errors.New("not a regular file")
}
