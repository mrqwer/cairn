package backup

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/host/disk"
)

// Verification cadence and sample bounds (§7, Builder's call 13).
const (
	CheckEvery    = 7 * 24 * time.Hour
	SampleEvery   = 30 * 24 * time.Hour
	SampleFiles   = 20
	SampleMaxSize = 64 << 20
	// LargeFilesKept is how many large files the weekly scan keeps.
	LargeFilesKept = 20
)

// Verify steps, as recorded in backup.verify events.
const (
	StepCheck  = "check"
	StepSample = "sample"
)

// LargeFile is a file at or above host.backup.large_file.
type LargeFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// VerifyState is <State>/host/backup-verify.json: when each target's check
// and sample last succeeded, its repository size, and the large files of
// the last scan.
type VerifyState struct {
	LastCheck  map[string]time.Time `json:"last_check,omitempty"`
	LastSample map[string]time.Time `json:"last_sample,omitempty"`
	RepoSize   map[string]int64     `json:"repo_size,omitempty"`
	Large      []LargeFile          `json:"large,omitempty"`
}

// VerifyStatePath is the state file under the user state directory.
func VerifyStatePath(state string) string {
	return filepath.Join(state, "host", "backup-verify.json")
}

// LoadVerifyState reads the state; a missing file is an empty state.
func LoadVerifyState(root fsx.Root, path string) (*VerifyState, error) {
	st := &VerifyState{}
	b, err := root.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, st); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return st, nil
}

// Save writes the state atomically.
func (s *VerifyState) Save(root fsx.Root, path string) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := root.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return root.WriteAtomic(path, append(b, '\n'), 0o644)
}

// Due reports which steps of target name are due at now: the check (restic
// targets only) after CheckEvery, the sample after SampleEvery.
func (s *VerifyState) Due(name string, snapshot bool, now time.Time) (check, sample bool) {
	due := func(m map[string]time.Time, every time.Duration) bool {
		last, ok := m[name]
		return !ok || now.Sub(last) >= every
	}
	return snapshot && due(s.LastCheck, CheckEvery), due(s.LastSample, SampleEvery)
}

func setTime(m *map[string]time.Time, k string, t time.Time) {
	if *m == nil {
		*m = map[string]time.Time{}
	}
	(*m)[k] = t
}

func (r Runner) hostname() string {
	if r.Hostname != "" {
		return r.Hostname
	}
	h, _ := os.Hostname()
	return h
}

func (r Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// steps lists the verify steps of tg that run now.
func (r Runner) steps(tg Target, st *VerifyState, due bool) []string {
	check, sample := tg.Snapshot(), true
	if due {
		check, sample = st.Due(tg.Name, tg.Snapshot(), r.now())
	}
	var out []string
	if check {
		out = append(out, StepCheck)
	}
	if sample {
		out = append(out, StepSample)
	}
	return out
}

// Verify verifies tg and updates st. Restic targets have a weekly check
// (check, forget --prune, stats) and a monthly sample restore; mirror
// targets have the monthly sample compare only. With due, a step runs only
// when its interval has passed; without, every step runs. The gates of Run
// apply (r.Config gives the battery threshold and the retention); a step a
// gate stops is "skipped". Every step that was due appends one
// backup.verify event, and a step's success is recorded in st. A failed
// check stops the sample. The returned error is only a failure to write an
// event.
func (r Runner) Verify(ctx context.Context, tg Target, st *VerifyState, due bool, rnd *rand.Rand) (Result, error) {
	steps := r.steps(tg, st, due)
	if len(steps) == 0 {
		return skipped(ReasonNotDue), nil
	}
	unlock, gated, stop := r.acquire(tg)
	var pw PasswordSource
	if !stop {
		defer unlock()
		pw, gated, stop = r.gates(ctx, tg, r.Config.MinBattery)
	}
	var errs []error
	if stop {
		for _, s := range steps {
			errs = append(errs, r.recordVerify(tg.Name, s, gated))
		}
		return gated, errors.Join(errs...)
	}
	var out []Result
	for _, s := range steps {
		var res Result
		if s == StepCheck {
			res = r.checkStep(ctx, tg, pw, st)
		} else {
			res = r.sampleStep(ctx, tg, pw, rnd)
		}
		if res.Status == StatusOK {
			m := &st.LastSample
			if s == StepCheck {
				m = &st.LastCheck
			}
			setTime(m, tg.Name, r.now())
		}
		if res.Reason != "" {
			res.Reason = s + ": " + res.Reason
		}
		errs = append(errs, r.recordVerify(tg.Name, s, res))
		out = append(out, res)
		if res.Status == StatusFailed {
			break
		}
	}
	return combine(out), errors.Join(errs...)
}

// combine merges step results: the worst status, reasons joined.
func combine(rs []Result) Result {
	rank := map[string]int{StatusOK: 0, StatusSkipped: 1, StatusPartial: 2, StatusFailed: 3}
	out := Result{Status: StatusOK}
	var reasons []string
	for _, r := range rs {
		if rank[r.Status] > rank[out.Status] {
			out.Status = r.Status
		}
		if r.Reason != "" {
			reasons = append(reasons, r.Reason)
		}
	}
	out.Reason = strings.Join(reasons, "; ")
	return out
}

// VerifyPlan lists the commands Verify would run, without running a gate
// or a command.
func (r Runner) VerifyPlan(tg Target, st *VerifyState, due bool) Result {
	steps := r.steps(tg, st, due)
	if len(steps) == 0 {
		return skipped(ReasonNotDue)
	}
	res := Result{Status: StatusOK, Reason: "dry run"}
	add := func(c Cmd) { res.Commands = append(res.Commands, strings.Join(c.Argv, " ")) }
	var pw PasswordSource
	for _, s := range steps {
		switch {
		case s == StepCheck:
			add(ResticCheck(tg, pw))
			add(ResticForget(tg, pw, r.Config.Keep, true))
			add(ResticStats(tg, pw))
		case tg.Snapshot():
			add(ResticLsLatest(tg, pw, r.hostname()))
			add(ResticRestore(tg, pw, "<snapshot id>", "<private temp dir>", []string{"<sampled files>"}))
		default:
			add(RsyncCompare(tg, r.Home, "<sample list>"))
		}
	}
	return res
}

func (r Runner) recordVerify(name, step string, res Result) error {
	boot, _ := events.CurrentBoot(r.Log.Root)
	data := map[string]any{"target": name, "step": step, "result": res.Status, "reason": res.Reason}
	return r.Log.Append(events.Event{TS: r.now().UTC(), Boot: boot, Source: "backup-verify", Kind: events.KindBackupVerify, Data: data})
}

// checkStep runs restic check, forget --prune and stats.
func (r Runner) checkStep(ctx context.Context, tg Target, pw PasswordSource, st *VerifyState) Result {
	if out, err := r.exec(ctx, ResticCheck(tg, pw)); err != nil {
		return failed("restic check: " + lastLine(out, err))
	}
	if out, err := r.exec(ctx, ResticForget(tg, pw, r.Config.Keep, true)); err != nil {
		return failed("forget --prune: " + lastLine(out, err))
	}
	out, err := r.exec(ctx, ResticStats(tg, pw))
	if err != nil {
		return failed("stats: " + lastLine(out, err))
	}
	var s struct {
		TotalSize int64 `json:"total_size"`
	}
	if i := bytes.IndexByte(out, '{'); i >= 0 && json.Unmarshal(bytes.TrimSpace(out[i:]), &s) == nil {
		if st.RepoSize == nil {
			st.RepoSize = map[string]int64{}
		}
		st.RepoSize[tg.Name] = s.TotalSize
	}
	return Result{Status: StatusOK}
}

func (r Runner) sampleStep(ctx context.Context, tg Target, pw PasswordSource, rnd *rand.Rand) Result {
	if tg.Snapshot() {
		return r.sampleRestore(ctx, tg, pw, rnd)
	}
	return r.sampleMirror(ctx, tg, rnd)
}

// lsEntry is one line of restic ls --json: the snapshot first, then nodes.
type lsEntry struct {
	StructType string    `json:"struct_type"`
	Message    string    `json:"message_type"`
	Time       time.Time `json:"time"`
	Type       string    `json:"type"`
	Path       string    `json:"path"`
	Size       int64     `json:"size"`
	ID         string    `json:"id"`
}

// sampleable reports whether the live file p can be compared with a copy
// made at: a regular file of at most SampleMaxSize not modified since.
func sampleable(p string, at time.Time) bool {
	if strings.ContainsAny(p, "\r\n") {
		return false
	}
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode().IsRegular() && fi.Size() <= SampleMaxSize && !fi.ModTime().After(at)
}

// pick returns n entries of in chosen with rnd, sorted.
func pick(rnd *rand.Rand, in []string, n int) []string {
	if rnd == nil {
		rnd = rand.New(rand.NewPCG(rand.Uint64(), rand.Uint64())) //nolint:gosec // a sample choice, not a secret
	}
	rnd.Shuffle(len(in), func(i, j int) { in[i], in[j] = in[j], in[i] })
	if len(in) > n {
		in = in[:n]
	}
	sort.Strings(in)
	return in
}

// sampleRestore restores up to SampleFiles unchanged files of the latest
// snapshot into a private (0700) directory under the cache dir, which is
// always removed, and compares each with the live file byte for byte.
func (r Runner) sampleRestore(ctx context.Context, tg Target, pw PasswordSource, rnd *rand.Rand) Result {
	out, err := r.exec(ctx, ResticLsLatest(tg, pw, r.hostname()))
	if err != nil {
		return failed("restic ls: " + lastLine(out, err))
	}
	var snap time.Time
	var snapID string
	var cands []string
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		var e lsEntry
		if len(line) == 0 || line[0] != '{' || json.Unmarshal(line, &e) != nil {
			continue
		}
		switch {
		case e.StructType == "snapshot" || e.Message == "snapshot":
			snap, snapID = e.Time, e.ID
		case e.Type == "file" && e.Size <= SampleMaxSize && filepath.IsAbs(e.Path) && !snap.IsZero():
			if sampleable(e.Path, snap) {
				cands = append(cands, e.Path)
			}
		}
	}
	if snap.IsZero() || snapID == "" {
		return failed("restic ls: no snapshot of this host listed")
	}
	if len(cands) == 0 {
		return Result{Status: StatusOK, Reason: "no unchanged files to sample"}
	}
	files := pick(rnd, cands, SampleFiles)
	if err := os.MkdirAll(r.Dirs.Cache, 0o700); err != nil {
		return failed("restore dir: " + err.Error())
	}
	sweepRestoreDirs(r.Dirs.Cache)
	dir, err := os.MkdirTemp(r.Dirs.Cache, "restore-")
	if err != nil {
		return failed("restore dir: " + err.Error())
	}
	res := r.restoreAndCompare(ctx, tg, pw, snapID, dir, files)
	if err := removeTree(dir); err != nil {
		return failed("restore dir " + dir + " not removed: " + err.Error())
	}
	return res
}

// restoreAndCompare restores files into dir and compares them with the
// live files; the caller removes dir.
func (r Runner) restoreAndCompare(ctx context.Context, tg Target, pw PasswordSource, snapID, dir string, files []string) Result {
	if err := os.Chmod(dir, 0o700); err != nil {
		return failed("restore dir: " + err.Error())
	}
	includes := make([]string, len(files))
	for i, f := range files {
		includes[i] = escapeRestic(f)
	}
	if out, err := r.exec(ctx, ResticRestore(tg, pw, snapID, dir, includes)); err != nil {
		return failed("restic restore: " + lastLine(out, err))
	}
	var bad []string
	for _, f := range files {
		if !sameContent(filepath.Join(dir, f), f) {
			bad = append(bad, f)
		}
	}
	if len(bad) > 0 {
		return failed("restored files differ: " + strings.Join(bad, ", "))
	}
	return Result{Status: StatusOK, Reason: fmt.Sprintf("%d files match", len(files))}
}

// removeTree removes a restore directory (a seam for tests).
var removeTree = forceRemove

// forceRemove removes dir and everything in it. restic restores directory
// modes, so each directory is first made u+rwx; the walk does not follow
// symlinks.
func forceRemove(dir string) error {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if d != nil && d.IsDir() {
			if fi, ierr := d.Info(); ierr == nil {
				_ = os.Chmod(p, fi.Mode().Perm()|0o700)
			}
		}
		return nil
	})
	return os.RemoveAll(dir)
}

// staleRestoreAge is the age past which a leftover restore-* directory is
// swept before a new sample restore.
const staleRestoreAge = 24 * time.Hour

// sweepRestoreDirs removes restore-* directories in cache that are older
// than staleRestoreAge and owned by this user (left by a crashed run).
func sweepRestoreDirs(cache string) {
	ents, err := os.ReadDir(cache)
	if err != nil {
		return
	}
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), "restore-") {
			continue
		}
		p := filepath.Join(cache, e.Name())
		fi, err := os.Lstat(p)
		if err != nil || !fi.IsDir() || time.Since(fi.ModTime()) < staleRestoreAge {
			continue
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
			continue
		}
		_ = removeTree(p)
	}
}

// sameContent compares two regular files byte for byte; a symlink at
// either path is not followed and counts as different.
func sameContent(a, b string) bool {
	open := func(p string) (*os.File, int64, bool) {
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() {
			return nil, 0, false
		}
		f, err := os.Open(p) //nolint:gosec // checked to be a regular file above
		if err != nil {
			return nil, 0, false
		}
		return f, fi.Size(), true
	}
	fa, sa, ok := open(a)
	if !ok {
		return false
	}
	defer func() { _ = fa.Close() }()
	fb, sb, ok := open(b)
	if !ok {
		return false
	}
	defer func() { _ = fb.Close() }()
	if sa != sb {
		return false
	}
	bufA, bufB := make([]byte, 32*1024), make([]byte, 32*1024)
	for {
		na, ea := io.ReadFull(fa, bufA)
		nb, eb := io.ReadFull(fb, bufB)
		if na != nb || !bytes.Equal(bufA[:na], bufB[:nb]) {
			return false
		}
		doneA := errors.Is(ea, io.EOF) || errors.Is(ea, io.ErrUnexpectedEOF)
		doneB := errors.Is(eb, io.EOF) || errors.Is(eb, io.ErrUnexpectedEOF)
		switch {
		case doneA && doneB:
			return true
		case ea != nil || eb != nil:
			return false
		}
	}
}

// lastSuccess is the time of name's last ok or partial backup.run event.
func (r Runner) lastSuccess(name string) time.Time {
	evs, _, _ := r.Log.ReadFrom(0)
	var last time.Time
	for _, e := range evs {
		if e.Kind != events.KindBackupRun || e.Data["target"] != name {
			continue
		}
		if s := e.Data["result"]; (s == StatusOK || s == StatusPartial) && e.TS.After(last) {
			last = e.TS
		}
	}
	return last
}

// sampleMirror picks up to SampleFiles live files under home that are not
// excluded and have not changed since the last successful mirror run, and
// has rsync compare their checksums with the mirror. An itemized regular
// file is a mismatch; directory attribute lines are not.
func (r Runner) sampleMirror(ctx context.Context, tg Target, rnd *rand.Rand) Result {
	last := r.lastSuccess(tg.Name)
	if last.IsZero() {
		return skipped("no successful mirror run to compare with")
	}
	ex, err := r.sampleExcluder(ctx, tg)
	if err != nil {
		return failed(err.Error())
	}
	home := filepath.Clean(r.Home)
	var cands []string
	seen := map[string]bool{}
	for _, root := range existing(tg.Roots) {
		files, _ := disk.Walker{}.Files(root)
		for _, f := range files {
			rel, ok := strings.CutPrefix(f.Path, home+"/")
			if !ok || seen[rel] || ex.excluded(f.Path) || !sampleable(f.Path, last) {
				continue
			}
			seen[rel] = true
			cands = append(cands, rel)
		}
	}
	if len(cands) == 0 {
		return Result{Status: StatusOK, Reason: "no unchanged files to sample"}
	}
	files := pick(rnd, cands, SampleFiles)
	if err := os.MkdirAll(r.Dirs.Runtime, 0o700); err != nil {
		return failed("sample list: " + err.Error())
	}
	dir, err := os.MkdirTemp(r.Dirs.Runtime, "verify-"+tg.Name+"-")
	if err != nil {
		return failed("sample list: " + err.Error())
	}
	defer func() { _ = os.RemoveAll(dir) }()
	list := filepath.Join(dir, "sample")
	if err := os.WriteFile(list, []byte(strings.Join(files, "\n")+"\n"), 0o600); err != nil {
		return failed("sample list: " + err.Error())
	}
	out, err := r.exec(ctx, RsyncCompare(tg, r.Home, list))
	if err != nil {
		return failed("rsync compare: " + lastLine(out, err))
	}
	var bad []string
	for l := range strings.SplitSeq(string(out), "\n") {
		// An itemized line is "YXcstpoguax <path>"; X 'f' is a regular file.
		if len(l) > 12 && l[1] == 'f' && strings.ContainsRune("<>ch*", rune(l[0])) {
			bad = append(bad, l[12:])
		}
	}
	if len(bad) > 0 {
		return failed("mirror differs: " + strings.Join(bad, ", "))
	}
	return Result{Status: StatusOK, Reason: fmt.Sprintf("%d files match", len(files))}
}

// excluder approximates a mirror's excludes when choosing sample files: a
// pattern without "/" matches any path component (credentials
// case-insensitively), an absolute one a path prefix, any other a path
// suffix. Gitignored paths are excluded with what is below them.
type excluder struct {
	creds, other, ignored []string
}

func (r Runner) sampleExcluder(ctx context.Context, tg Target) (excluder, error) {
	set, err := Excludes(r.Config, r.Dirs)
	if err != nil {
		return excluder{}, err
	}
	ex := excluder{creds: set.Credentials, other: set.Other}
	if tg.GitIgnore != nil && *tg.GitIgnore {
		ex.ignored, _ = GitIgnoreExcludes(ctx, r.Exec, existing(tg.Roots))
	}
	return ex, nil
}

func (e excluder) excluded(p string) bool {
	for _, ig := range e.ignored {
		if p == ig || strings.HasPrefix(p, ig+"/") {
			return true
		}
	}
	match := func(pat, path string) bool {
		pat = strings.TrimSuffix(pat, "/")
		switch {
		case strings.HasPrefix(pat, "/"):
			return path == pat || strings.HasPrefix(path, pat+"/")
		case strings.Contains(pat, "/"):
			return strings.HasSuffix(path, "/"+pat) || strings.Contains(path, "/"+pat+"/")
		}
		for c := range strings.SplitSeq(strings.TrimPrefix(path, "/"), "/") {
			if ok, _ := filepath.Match(pat, c); ok {
				return true
			}
		}
		return false
	}
	for _, c := range e.creds {
		if match(strings.ToLower(c), strings.ToLower(p)) {
			return true
		}
	}
	for _, o := range e.other {
		if match(o, p) {
			return true
		}
	}
	return false
}

// LargeFiles lists the limit largest regular files at or above min under
// roots, largest first. Missing roots are skipped; a walk that stops at
// its limit contributes what it saw.
func LargeFiles(w disk.Walker, roots []string, min int64, limit int) []LargeFile {
	seen := map[string]bool{}
	var out []LargeFile
	for _, root := range roots {
		files, _ := w.Files(root)
		for _, f := range files {
			if f.Size >= min && !seen[f.Path] {
				seen[f.Path] = true
				out = append(out, LargeFile{Path: f.Path, Size: f.Size})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Size != out[j].Size {
			return out[i].Size > out[j].Size
		}
		return out[i].Path < out[j].Path
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// ReasonNotDue is the reason Verify gives when no step is due.
const ReasonNotDue = "not due"

// ReasonTested is the reason of a successful Test.
const ReasonTested = "reachable, repository ok"

// Test runs the gates of a job on tg, then opens the repository (restic
// snapshots --json) or lists the mirror (rsync --dry-run --list-only). A
// path: mirror that does not exist yet is reachable: the first run creates it.
func (r Runner) Test(ctx context.Context, tg Target) Result {
	pw, gated, stop := r.gates(ctx, tg, r.Config.MinBattery)
	if stop {
		return gated
	}
	c := ResticSnapshots(tg, pw)
	if !tg.Snapshot() {
		if _, err := r.Root.Stat(tg.Dest); tg.Scheme == SchemePath && err != nil {
			return Result{Status: StatusOK, Reason: "reachable, the first run creates the mirror"}
		}
		c = RsyncProbe(tg)
	}
	if out, err := r.exec(ctx, c); err != nil {
		return failed(lastLine(out, err))
	}
	return Result{Status: StatusOK, Reason: ReasonTested}
}

// Reachable returns "" when tg's destination answers, else a short
// reason. For s3: and rclone: restic targets it needs the repository (the
// probe reads its config), so before `restic init` they count as reachable.
func (r Runner) Reachable(ctx context.Context, tg Target) string {
	if tg.Snapshot() && (tg.Scheme == SchemeS3 || tg.Scheme == SchemeRclone) {
		return ""
	}
	return r.reachable(ctx, tg, PasswordSource{})
}

// ReasonBusy is the reason of a job skipped because another job holds its
// repository's lock.
const ReasonBusy = "busy"

// lockKey identifies tg's repository (or mirror destination), so targets
// that share one share the lock.
func lockKey(tg Target) string {
	id := "restic " + tg.Repository()
	if !tg.Snapshot() {
		id = "mirror " + rsyncDest(tg)
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:8])
}

// lock takes the per-repository job lock without waiting, so backup runs,
// mount runs and verifications of one repository never overlap. busy is
// true when another job holds it. The lock file lives in the private
// runtime directory.
func (r Runner) lock(tg Target) (unlock func(), busy bool, err error) {
	dir := filepath.Join(r.Dirs.Runtime, "backup-locks")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(filepath.Join(dir, lockKey(tg)+".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, true, nil
		}
		return nil, false, err
	}
	var once sync.Once
	return func() {
		once.Do(func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); _ = f.Close() })
	}, false, nil
}

// acquire takes tg's lock for a job; stop is true with the result to
// record when the job must not run.
func (r Runner) acquire(tg Target) (unlock func(), res Result, stop bool) {
	unlock, busy, err := r.lock(tg)
	switch {
	case err != nil:
		return nil, failed("job lock: " + err.Error()), true
	case busy:
		return nil, skipped(ReasonBusy), true
	}
	return unlock, Result{}, false
}
