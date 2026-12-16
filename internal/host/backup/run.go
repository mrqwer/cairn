package backup

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Run results.
const (
	StatusOK      = "ok"
	StatusSkipped = "skipped"
	StatusFailed  = "failed"
	// StatusPartial: restic exit 3, the snapshot was made but some files
	// could not be read.
	StatusPartial = "partial"
)

// resticPartialExit is restic's exit status for an incomplete snapshot.
const resticPartialExit = 3

// Power is the machine's power state. Known reports that a battery was
// found; without one OnAC is true.
type Power struct {
	OnAC    bool
	Percent int
	Known   bool
}

// ReadPower reads /sys/class/power_supply/*/{type,online,capacity} under
// root. The first battery gives Percent; any online mains or USB supply
// means AC.
func ReadPower(root fsx.Root) Power {
	dir := "/sys/class/power_supply"
	ents, err := os.ReadDir(root.Path(dir))
	if err != nil {
		return Power{OnAC: true}
	}
	read := func(name, f string) string {
		b, err := root.ReadFile(filepath.Join(dir, name, f))
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	var p Power
	mains := false
	for _, e := range ents {
		switch read(e.Name(), "type") {
		case "Battery":
			if p.Known {
				continue
			}
			if n, err := strconv.Atoi(read(e.Name(), "capacity")); err == nil {
				p.Known, p.Percent = true, n
			}
		case "Mains", "USB":
			if read(e.Name(), "online") == "1" {
				mains = true
			}
		}
	}
	p.OnAC = mains || !p.Known
	return p
}

// Result is the outcome of one target's run. Commands holds the argv of
// each command a dry run would run (never environment values).
type Result struct {
	Status   string   `json:"status"`
	Reason   string   `json:"reason"`
	Bytes    int64    `json:"bytes"`
	Snapshot string   `json:"snapshot"`
	Commands []string `json:"commands,omitempty"`
}

// Runner runs backup targets. Exec runs every external command; restic
// gets its environment through RunEnv, other commands get none. Root is where /sys and the
// destination of path: targets are looked up. HTTPHead and KeyringLocked
// default to DefaultHTTPHead and a gdbus query through Exec.
type Runner struct {
	Exec          execx.EnvRunner
	Root          fsx.Root
	Tools         Tools
	Dirs          xdg.Dirs
	Home          string
	Log           events.Log
	Now           func() time.Time
	HTTPHead      func(ctx context.Context, url string) error
	KeyringLocked func(ctx context.Context) (bool, error)
	// Config gives Verify the retention and the battery threshold.
	Config config.Backup
	// OnMount marks a run started by the disk's mount unit: it is skipped
	// as "recent" when the last ok or partial run is younger than the
	// target's interval.
	OnMount bool
	// Hostname filters the snapshot a sample restore reads (restic --host);
	// empty means os.Hostname.
	Hostname string
	// Mounted reports whether an existing directory sits on a filesystem
	// mounted below "/"; nil compares st_dev up the tree through Root.
	Mounted func(dir string) bool
}

const (
	probeTimeout   = 30 * time.Second
	httpTimeout    = 10 * time.Second
	maxReasonBytes = 200
)

// gdbusLocked asks the secret service whether the default collection is
// locked. It reads a property only, so it never prompts.
var gdbusLocked = []string{"call", "--session", "--dest", "org.freedesktop.secrets",
	"--object-path", "/org/freedesktop/secrets/aliases/default",
	"--method", "org.freedesktop.DBus.Properties.Get", "org.freedesktop.Secret.Collection", "Locked"}

// Run backs tg up. Gates, in order: tools, power, reachability, keyring
// (restic targets that read the password from it). A gate that stops the
// run gives "skipped". Every outcome of a real run appends one backup.run
// event; a dry run evaluates the gates, lists the commands and records
// nothing. A real run first takes the repository's job lock and is
// "skipped: busy" while another backup, mount run or verify holds it. The returned error is only a failure to write the event.
func (r Runner) Run(ctx context.Context, tg Target, b config.Backup, dryRun bool) (Result, error) {
	if dryRun {
		return r.run(ctx, tg, b, true), nil
	}
	unlock, res, stop := r.acquire(tg)
	if stop {
		return res, r.Record(tg.Name, res)
	}
	defer unlock()
	res = r.run(ctx, tg, b, false)
	return res, r.Record(tg.Name, res)
}

// gates runs the gates of a job on tg, in order: tools, power,
// reachability, keyring (restic targets that read the password from it).
// stop is true when one stopped the job, with its result: "skipped", or
// "failed" when the password source is unusable.
func (r Runner) gates(ctx context.Context, tg Target, minBattery int) (pw PasswordSource, res Result, stop bool) {
	if m := r.Tools.Missing(tg); len(m) > 0 {
		return pw, skipped(strings.Join(m, ", ") + " not installed"), true
	}
	if p := ReadPower(r.Root); !p.OnAC && p.Known && p.Percent < minBattery {
		return pw, skipped(fmt.Sprintf("on battery at %d%% (< %d%%)", p.Percent, minBattery)), true
	}
	password := func() error {
		if !tg.Snapshot() {
			return nil
		}
		var err error
		pw, err = Password(tg, r.Dirs, r.Tools, fsx.Root{Dir: "/"})
		return err
	}
	// restic cat config reads the password, so for s3: and rclone: the
	// keyring is checked and the password source resolved before that
	// probe. Elsewhere an unreachable target is skipped first.
	probeNeedsPassword := tg.Snapshot() && (tg.Scheme == SchemeS3 || tg.Scheme == SchemeRclone)
	if probeNeedsPassword {
		if res, stop := r.keyringGate(ctx, tg); stop {
			return pw, res, true
		}
		if err := password(); err != nil {
			return pw, failed(err.Error()), true
		}
	}
	if reason := r.reachable(ctx, tg, pw); reason != "" {
		if reason == ReasonNotMounted || reason == ReasonMissing {
			return pw, skipped(reason), true
		}
		return pw, skipped("unreachable: " + reason), true
	}
	if !probeNeedsPassword {
		if res, stop := r.keyringGate(ctx, tg); stop {
			return pw, res, true
		}
		if err := password(); err != nil {
			return pw, failed(err.Error()), true
		}
	}
	return pw, Result{}, false
}

func (r Runner) run(ctx context.Context, tg Target, b config.Backup, dryRun bool) Result {
	if r.OnMount {
		if last := r.lastSuccess(tg.Name); !last.IsZero() && r.now().Sub(last) < tg.Interval.Duration {
			return skipped("recent")
		}
	}
	pw, gated, stop := r.gates(ctx, tg, b.MinBattery)
	if stop {
		return gated
	}
	tg.Roots = existing(tg.Roots)
	if len(tg.Roots) == 0 {
		return failed("none of the backup roots exist")
	}
	if dryRun {
		return r.plan(tg, b, pw)
	}
	ex, err := r.excludeLines(ctx, tg, b)
	if err != nil {
		return failed(err.Error())
	}
	dir, files, err := r.writeExcludes(tg, ex)
	if dir != "" {
		defer func() { _ = os.RemoveAll(dir) }()
	}
	if err != nil {
		return failed(err.Error())
	}
	if !tg.Snapshot() {
		if out, err := r.exec(ctx, RsyncMirror(tg, r.Home, files.rsync)); err != nil {
			return failed(lastLine(out, err))
		}
		return Result{Status: StatusOK, Reason: keptNote(ex.keptRsync)}
	}
	out, err := r.exec(ctx, ResticBackup(tg, pw, files.exclude, files.iexclude))
	bytesAdded, snap := summary(out)
	res := Result{Status: StatusOK, Bytes: bytesAdded, Snapshot: snap, Reason: keptNote(ex.keptRestic)}
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee) && ee.ExitCode() == resticPartialExit:
		res.Status = StatusPartial
		res.Reason = truncate(strings.TrimPrefix(strings.Join([]string{res.Reason, "some files could not be read: " + lastLine(out, err)}, "; "), "; "))
	default:
		res := failed(lastLine(out, err))
		res.Bytes, res.Snapshot = bytesAdded, snap
		return res
	}
	if out, err := r.exec(ctx, ResticForget(tg, pw, b.Keep, false)); err != nil {
		res.Status, res.Reason = StatusFailed, "forget: "+lastLine(out, err)
		res.Reason = truncate(res.Reason)
	}
	return res
}

func keptNote(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("%d gitignored paths kept (unexpressible)", n)
}

func skipped(reason string) Result { return Result{Status: StatusSkipped, Reason: reason} }
func failed(reason string) Result {
	return Result{Status: StatusFailed, Reason: truncate(safeReason(reason))}
}

// plan lists the commands of a run without writing the exclude files.
func (r Runner) plan(tg Target, b config.Backup, pw PasswordSource) Result {
	res := Result{Status: StatusOK, Reason: "dry run"}
	add := func(c Cmd) { res.Commands = append(res.Commands, strings.Join(c.Argv, " ")) }
	if !tg.Snapshot() {
		add(RsyncMirror(tg, r.Home, "<rsync-exclude-file>"))
		return res
	}
	add(ResticBackup(tg, pw, "<exclude-file>", "<iexclude-file>"))
	add(ResticForget(tg, pw, b.Keep, false))
	return res
}

func (r Runner) keyringGate(ctx context.Context, tg Target) (Result, bool) {
	if !tg.Snapshot() || tg.Headless {
		return Result{}, false
	}
	locked, err := r.keyringLocked(ctx)
	switch {
	case err != nil:
		return skipped("keyring state unknown: " + truncate(safeReason(err.Error()))), true
	case locked:
		return skipped("keyring locked"), true
	}
	return Result{}, false
}

func (r Runner) keyringLocked(ctx context.Context) (bool, error) {
	if r.KeyringLocked != nil {
		return r.KeyringLocked(ctx)
	}
	if r.Tools.Gdbus == "" {
		return false, errors.New("gdbus not installed")
	}
	ctx, cancel := context.WithTimeout(ctx, httpTimeout)
	defer cancel()
	out, err := r.Exec.Run(ctx, "gdbus", gdbusLocked...)
	if err != nil {
		return false, errors.New(lastLine(out, err))
	}
	switch s := string(out); {
	case strings.Contains(s, "<true>"):
		return true, nil
	case strings.Contains(s, "<false>"):
		return false, nil
	}
	return false, errors.New("unexpected answer from the secret service")
}

// ReasonNotMounted skips a path: target under a mount tree whose
// destination is not on a mounted filesystem; ReasonMissing a local
// directory target that does not exist.
const (
	ReasonNotMounted = "not mounted"
	ReasonMissing    = "missing"
)

// MountTree reports a destination under /mnt, /media or /run/media, where
// an unmounted disk silently becomes the root filesystem. Every other
// path: destination is a local directory.
func MountTree(dest string) bool {
	for _, t := range []string{"/mnt/", "/media/", "/run/media/"} {
		if strings.HasPrefix(dest, t) {
			return true
		}
	}
	return false
}

// mounted reports whether dir sits on a filesystem mounted below "/": some
// directory from dir up to, not including, "/" has another device than its
// parent.
func (r Runner) mounted(dir string) bool {
	if r.Mounted != nil {
		return r.Mounted(dir)
	}
	dev := func(p string) (uint64, bool) {
		fi, err := r.Root.Stat(p)
		if err != nil {
			return 0, false
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return 0, false
		}
		return uint64(st.Dev), true //nolint:unconvert // Dev is uint32 on some platforms
	}
	for d := filepath.Clean(dir); d != "/" && d != "."; d = filepath.Dir(d) {
		a, ok1 := dev(d)
		b, ok2 := dev(filepath.Dir(d))
		if !ok1 || !ok2 {
			return false
		}
		if a != b {
			return true
		}
	}
	return false
}

// reachable returns "" when tg's destination answers, else a short reason.
func (r Runner) reachable(ctx context.Context, tg Target, pw PasswordSource) string {
	switch tg.Scheme {
	case SchemePath:
		if !MountTree(tg.Dest) {
			// A local directory: it must already exist; a run never
			// creates it.
			if fi, err := r.Root.Stat(tg.Dest); err != nil || !fi.IsDir() {
				return ReasonMissing
			}
			return ""
		}
		check := filepath.Dir(tg.Dest)
		if strings.HasPrefix(tg.Dest, "/run/media/") || strings.HasPrefix(tg.Dest, "/media/") {
			check = tg.Dest
		}
		fi, err := r.Root.Stat(check)
		if err != nil {
			return check + " is not there (disk not mounted?)"
		}
		if !fi.IsDir() {
			return check + " is not a directory"
		}
		// Under the mount trees the destination must be on a mounted
		// filesystem: an unplugged disk leaves an empty mount point on the
		// root filesystem, which would fill up instead.
		dir := check
		if st, err := r.Root.Stat(tg.Dest); err == nil && st.IsDir() {
			dir = tg.Dest
		}
		if !r.mounted(dir) {
			return ReasonNotMounted
		}
	case SchemeSFTP:
		host, _, _ := strings.Cut(tg.Dest, ":")
		ctx, cancel := context.WithTimeout(ctx, probeTimeout)
		defer cancel()
		if out, err := r.Exec.Run(ctx, "ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", host, "true"); err != nil {
			return lastLine(out, err)
		}
	case SchemeREST:
		head := r.HTTPHead
		if head == nil {
			head = DefaultHTTPHead
		}
		ctx, cancel := context.WithTimeout(ctx, httpTimeout)
		defer cancel()
		if err := head(ctx, strings.TrimPrefix(tg.Dest, "rest:")); err != nil {
			return truncate(safeReason(err.Error()))
		}
	case SchemeS3, SchemeRclone:
		if !tg.Snapshot() {
			return ""
		}
		ctx, cancel := context.WithTimeout(ctx, probeTimeout)
		defer cancel()
		if out, err := r.exec(ctx, restic(tg, pw, "cat", "config")); err != nil {
			return lastLine(out, err)
		}
	}
	return ""
}

// DefaultHTTPHead sends a HEAD request without following redirects. Any
// HTTP answer counts as reachable. The error never carries the url.
func DefaultHTTPHead(ctx context.Context, u string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
	if err != nil {
		return errors.New("bad url")
	}
	c := &http.Client{Timeout: httpTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			return ue.Err
		}
		return err
	}
	return resp.Body.Close()
}

// exec runs c with c.Env added to the inherited environment.
func (r Runner) exec(ctx context.Context, c Cmd) ([]byte, error) {
	return r.Exec.RunEnv(ctx, c.Env, c.Argv[0], c.Argv[1:]...)
}

// excludes are the exclude file lines. keptRestic and keptRsync count the
// gitignored paths left out because the tool cannot match them exactly:
// they are backed up rather than risk excluding more than they name.
type excludes struct {
	restic, iexclude, rsync []string
	keptRestic, keptRsync   int
}

// excludeLines builds the exclude lists of tg. Paths git ignores are
// escaped so restic and rsync match them literally.
func (r Runner) excludeLines(ctx context.Context, tg Target, b config.Backup) (excludes, error) {
	set, err := Excludes(b, r.Dirs)
	if err != nil {
		return excludes{}, err
	}
	var resticExtra, rsyncExtra []string
	var keptRestic, keptRsync int
	if tg.GitIgnore != nil && *tg.GitIgnore {
		// A repository whose list fails still gets backed up whole.
		paths, _ := GitIgnoreExcludes(ctx, r.Exec, tg.Roots)
		for _, p := range paths {
			if resticExpressible(p) {
				resticExtra = append(resticExtra, escapeRestic(p))
			} else {
				keptRestic++
			}
			if !strings.ContainsAny(p, "\r\n") {
				rsyncExtra = append(rsyncExtra, escapeRsync(p))
			} else {
				keptRsync++
			}
		}
	}
	ex := excludes{keptRestic: keptRestic, keptRsync: keptRsync}
	ex.restic, ex.iexclude = set.Restic(resticExtra)
	ex.rsync = set.Rsync(r.Home, rsyncExtra)
	return ex, nil
}

// resticExpressible reports whether restic can match p literally: one
// line, no surrounding whitespace (restic trims it) and no "$" (restic
// expands $VAR in exclude files and has no escape for it).
func resticExpressible(p string) bool {
	return !strings.ContainsAny(p, "\r\n$") && strings.TrimSpace(p) == p
}

// escapeRestic escapes filepath.Match's special characters.
func escapeRestic(p string) string {
	var b strings.Builder
	for _, c := range p {
		switch c {
		case '\\', '*', '?', '[':
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// escapeRsync escapes wildcards. rsync treats a backslash as an escape only
// in patterns that hold a wildcard, so plain paths stay as they are.
func escapeRsync(p string) string {
	if !strings.ContainsAny(p, "*?[") {
		return p
	}
	var b strings.Builder
	for _, c := range p {
		if c == '\\' || c == '*' || c == '?' || c == '[' {
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	return b.String()
}

type excludeFiles struct{ exclude, iexclude, rsync string }

// writeExcludes writes the exclude files (0600) into a new private
// directory under the runtime dir; the caller removes the directory.
func (r Runner) writeExcludes(tg Target, ex excludes) (string, excludeFiles, error) {
	if err := os.MkdirAll(r.Dirs.Runtime, 0o700); err != nil {
		return "", excludeFiles{}, fmt.Errorf("exclude files: %w", err)
	}
	dir, err := os.MkdirTemp(r.Dirs.Runtime, "backup-"+tg.Name+"-")
	if err != nil {
		return "", excludeFiles{}, fmt.Errorf("exclude files: %w", err)
	}
	write := func(name string, lines []string) (string, error) {
		p := filepath.Join(dir, name)
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return "", fmt.Errorf("exclude files: %w", err)
		}
		_, werr := f.WriteString(strings.Join(lines, "\n") + "\n")
		if err := errors.Join(werr, f.Close()); err != nil {
			return "", fmt.Errorf("exclude files: %w", err)
		}
		return p, nil
	}
	base := "backup-" + tg.Name
	var files excludeFiles
	if tg.Snapshot() {
		if files.exclude, err = write(base+".exclude", ex.restic); err != nil {
			return dir, files, err
		}
		files.iexclude, err = write(base+".iexclude", ex.iexclude)
		return dir, files, err
	}
	files.rsync, err = write(base+".rsync-exclude", ex.rsync)
	return dir, files, err
}

// existing drops roots that do not exist.
func existing(roots []string) []string {
	var out []string
	for _, p := range roots {
		if _, err := os.Stat(p); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// summary returns data_added and snapshot_id of the last restic --json
// summary line in out.
func summary(out []byte) (int64, string) {
	var n int64
	var id string
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var s struct {
			Type      string `json:"message_type"`
			DataAdded int64  `json:"data_added"`
			ID        string `json:"snapshot_id"`
		}
		if json.Unmarshal(line, &s) == nil && s.Type == "summary" {
			n, id = s.DataAdded, s.ID
		}
	}
	return n, id
}

// lastLine is the last plain (non-JSON) line of out, else the last line,
// else err, made safe and at most maxReasonBytes long.
func lastLine(out []byte, err error) string {
	var last, lastPlain string
	for l := range strings.SplitSeq(string(out), "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		last = l
		if !strings.HasPrefix(l, "{") {
			lastPlain = l
		}
	}
	s := lastPlain
	if s == "" {
		s = last
	}
	if s == "" && err != nil {
		s = err.Error()
	}
	return truncate(safeReason(s))
}

var userinfo = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/\s@]*@`)

// safeReason strips terminal controls and url userinfo.
func safeReason(s string) string {
	return ui.SafeLine(userinfo.ReplaceAllString(s, "$1"))
}

func truncate(s string) string {
	if len(s) <= maxReasonBytes {
		return s
	}
	s = s[:maxReasonBytes]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// Record appends the backup.run event of res for the target name.
func (r Runner) Record(name string, res Result) error {
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	boot, _ := events.CurrentBoot(r.Log.Root)
	data := map[string]any{"target": name, "result": res.Status, "reason": res.Reason, "bytes": res.Bytes, "snapshot": res.Snapshot}
	if res.Status == StatusPartial {
		data["level"] = "warn"
	}
	return r.Log.Append(events.Event{TS: now().UTC(), Boot: boot, Source: "backup-run", Kind: events.KindBackupRun, Data: data})
}
