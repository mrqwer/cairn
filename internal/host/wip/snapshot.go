package wip

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/host/backup"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Results of one Snapshot.
const (
	ResultSnapshot  = "snapshot"
	ResultUnchanged = "unchanged"
	ResultBusy      = "busy"
	ResultCapped    = "capped"
	ResultClean     = "clean"
	ResultFailed    = "failed"
	// ResultNotAttempted marks repos left when the run was cancelled or hit
	// RunDeadline; it is not a failure.
	ResultNotAttempted = "not attempted"
)

// RepoTimeout bounds the work on one repository in RunAll.
const RepoTimeout = 60 * time.Second

// Identity is the fixed author and committer of every snapshot, so neither
// the user's config nor signing is involved.
const (
	IdentityName  = "cairn wip"
	IdentityEmail = "wip@cairn.invalid"
)

// Git runs git in a repository's worktree. Env holds additions to the
// runner's environment.
type Git struct {
	Runner execx.Runner
	Env    []string
}

// gitEnv is added to every git call: no optional locks (git status must
// not refresh the real index), never a prompt, stable output.
// Paths are always literal: a file named "*.txt" or ":(top)x" is that file.
var gitEnv = []string{"GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C", "GIT_LITERAL_PATHSPECS=1"}

// gitStrip are inherited variables that would point git at another
// repository or index.
var gitStrip = []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_NAMESPACE", "GIT_PREFIX"}

// Run runs `git -C <worktree> args...` with env added after gitEnv and
// stdin as its input. Only stdout is returned; stderr goes into the error.
func (g Git) Run(ctx context.Context, r Repo, env []string, stdin []byte, args ...string) ([]byte, error) {
	argv := append([]string{"-C", r.WorkTree}, args...)
	add := append(append(append([]string(nil), g.Env...), gitEnv...), env...)
	var out []byte
	var err error
	switch rn := g.Runner.(type) {
	case nil:
		out, err = runOS(ctx, execx.OSRunner{}, add, stdin, argv)
	case execx.OSRunner:
		out, err = runOS(ctx, rn, add, stdin, argv)
	case *execx.OSRunner:
		out, err = runOS(ctx, *rn, add, stdin, argv)
	case execx.EnvRunner:
		// Only test fakes take this path: EnvRunner has no stdin and the
		// inherited GIT_* variables are not stripped. Production always
		// passes an OSRunner; stdin is not added to EnvRunner because no
		// real runner other than OSRunner exists.
		out, err = rn.RunEnv(ctx, add, "git", argv...)
	default:
		return nil, errors.New("wip: the git runner cannot set the environment")
	}
	if err != nil {
		return out, fmt.Errorf("git %s: %w", args[0], err)
	}
	return out, nil
}

func runOS(ctx context.Context, rn execx.OSRunner, add []string, stdin []byte, argv []string) ([]byte, error) {
	base := rn.Env
	if base == nil {
		base = os.Environ()
	}
	env := make([]string, 0, len(base)+len(add))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if !contains(gitStrip, k) {
			env = append(env, kv)
		}
	}
	rn.Env = append(env, add...)
	if stdin != nil {
		rn.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	rn.Stdout, rn.Stderr = &out, &errb
	if rn.Interrupt == nil {
		rn.Interrupt = syscall.SIGTERM
	}
	if _, err := rn.Run(ctx, "git", argv...); err != nil {
		if msg := strings.TrimSpace(errb.String()); msg != "" {
			if i := strings.IndexByte(msg, '\n'); i > 0 {
				msg = msg[:i]
			}
			return out.Bytes(), fmt.Errorf("%w: %s", err, msg)
		}
		return out.Bytes(), err
	}
	return out.Bytes(), nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// HeadInfo is what HEAD of a worktree points at.
type HeadInfo struct {
	Branch, Commit   string
	Unborn, Detached bool
}

// Head reads HEAD of r.
func (g Git) Head(ctx context.Context, r Repo) (HeadInfo, error) {
	sym, symErr := g.Run(ctx, r, nil, nil, "symbolic-ref", "-q", "HEAD")
	commit, cErr := g.Run(ctx, r, nil, nil, "rev-parse", "-q", "--verify", "HEAD^{commit}")
	h := HeadInfo{Commit: strings.TrimSpace(string(commit))}
	switch {
	case symErr == nil:
		h.Branch = strings.TrimPrefix(strings.TrimSpace(string(sym)), "refs/heads/")
		h.Unborn = cErr != nil
		if h.Unborn {
			h.Commit = ""
		}
	case cErr != nil:
		return HeadInfo{}, cErr
	default:
		h.Detached = true
	}
	return h, nil
}

// RefName is the snapshot ref of r at head: refs/wip/<id>/<branch>, or
// refs/wip/<id>/detached-<sha[:12]>.
func RefName(r Repo, head HeadInfo) string {
	if head.Detached {
		c := head.Commit
		if len(c) > 12 {
			c = c[:12]
		}
		return "refs/wip/" + r.WorktreeID + "/detached-" + c
	}
	return "refs/wip/" + r.WorktreeID + "/" + head.Branch
}

// State is the WIP job's memory, at StatePath.
type State struct {
	Repos map[string]RepoState `json:"repos"`
}

// RepoState is one worktree's entry in State, keyed by its path.
type RepoState struct {
	ChangeHash string        `json:"change_hash,omitempty"`
	LastTree   string        `json:"last_tree,omitempty"`
	LastSnap   time.Time     `json:"last_snap,omitzero"`
	LastRun    time.Time     `json:"last_run,omitzero"`
	Ledger     []LedgerEntry `json:"ledger,omitempty"`
	Failures   int           `json:"failures,omitempty"`
	LastError  string        `json:"last_error,omitempty"`
	Capped     bool          `json:"capped,omitempty"`
	// CapNeed is the upper bound of new bytes that hit the cap; a capped,
	// unchanged repo is retried once the ledger has that much room.
	CapNeed int64 `json:"cap_need,omitempty"`
	// Refspecs are the remote settings that would fetch or push refs/wip
	// (CheckRefspecs), refreshed on each run for doctor.
	Refspecs []string `json:"refspecs,omitempty"`
}

// LedgerEntry is the new blob bytes of one snapshot.
type LedgerEntry struct {
	TS    time.Time `json:"ts"`
	Bytes int64     `json:"bytes"`
}

// StatePath is <State>/wip/state.json.
func StatePath(state string) string { return filepath.Join(state, "wip", "state.json") }

// LoadState reads the state; a missing file is an empty state.
func LoadState(root fsx.Root, path string) (*State, error) {
	st := &State{}
	b, err := root.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err := json.Unmarshal(b, st); err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
	}
	if st.Repos == nil {
		st.Repos = map[string]RepoState{}
	}
	return st, nil
}

// Save writes the state atomically.
func (s *State) Save(root fsx.Root, path string) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := root.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return root.WriteAtomic(path, append(b, '\n'), 0o644)
}

// Snapshotter takes WIP snapshots. RuntimeDir is $XDG_RUNTIME_DIR; the
// temporary index lives in <RuntimeDir>/cairn/wip.
type Snapshotter struct {
	Git        Git
	Cfg        config.WIP
	RuntimeDir string
	Now        func() time.Time
}

// Outcome is the result of one repository.
type Outcome struct {
	Result   string   `json:"result"` // snapshot|unchanged|busy|capped|clean|failed
	Ref      string   `json:"ref,omitempty"`
	Commit   string   `json:"commit,omitempty"`
	Skipped  []string `json:"skipped,omitempty"`
	NewBytes int64    `json:"new_bytes,omitempty"`
	Repo     string   `json:"repo"`
	Busy     string   `json:"busy,omitempty"`
	Dropped  []string `json:"dropped,omitempty"`
	Error    string   `json:"error,omitempty"`
}

func (s Snapshotter) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// window is the retention and cap window (Cfg.Expire, 14 days by default).
func (s Snapshotter) window() time.Duration {
	if s.Cfg.Expire.Duration > 0 {
		return s.Cfg.Expire.Duration
	}
	return 14 * 24 * time.Hour
}

// Snapshot saves r's working tree and untracked files under its refs/wip
// ref when they changed since st, in the order of spec §8. Only the ref,
// its reflog and objects are written; st is updated in place.
func (s Snapshotter) Snapshot(ctx context.Context, r Repo, st *RepoState) (Outcome, error) {
	now := s.now()
	out := Outcome{Repo: r.WorkTree}
	if b := Busy(r); b != "" {
		out.Result, out.Busy = ResultBusy, b
		return out, nil
	}
	head, err := s.Git.Head(ctx, r)
	if err != nil {
		return out, err
	}
	out.Ref = RefName(r, head)
	status, err := s.Git.Run(ctx, r, nil, nil, "status", "--porcelain=v2", "-z", "--untracked-files=all", "--no-renames")
	if err != nil {
		return out, err
	}
	paths := parseStatus(status)
	hash := changeHash(r, head, status, paths)
	if len(paths) == 0 {
		st.ChangeHash, st.Capped = hash, false
		out.Result = ResultClean
		return out, nil
	}
	used := s.pruneLedger(st, now)
	capBytes := s.Cfg.SizeCap.Bytes
	if hash == st.ChangeHash {
		if !st.Capped {
			out.Result = ResultUnchanged
			return out, nil
		}
		// Capped and unchanged: retry only once the ledger frees room.
		if capBytes > 0 && used+st.CapNeed > capBytes {
			out.Result, out.NewBytes = ResultCapped, st.CapNeed
			return out, nil
		}
	}
	c := s.classify(r, paths)
	out.Skipped = c.skipped
	if capBytes > 0 && used+c.upper > capBytes {
		// Files already held by the last snapshot are not new content.
		c.upper -= s.alreadyHeld(ctx, r, st.LastTree, c.adds)
	}
	// The cap is checked on the file sizes (an upper bound of the new
	// blobs) before update-index writes any object.
	if capBytes > 0 && used+c.upper > capBytes {
		st.ChangeHash, st.Capped, st.CapNeed = hash, true, c.upper
		out.Result, out.NewBytes = ResultCapped, c.upper
		return out, nil
	}
	tree, err := s.buildTree(ctx, r, head, c.stdin)
	if err != nil {
		return out, err
	}
	clean := head.Unborn && len(c.stdin) == 0
	if !head.Unborn {
		ht, err := s.Git.Run(ctx, r, nil, nil, "rev-parse", head.Commit+"^{tree}")
		if err != nil {
			return out, err
		}
		clean = strings.TrimSpace(string(ht)) == tree
	}
	if clean || tree == st.LastTree {
		// Nothing a snapshot could hold beyond HEAD or the last snapshot.
		st.ChangeHash, st.Capped = hash, false
		out.Result = ResultUnchanged
		if clean {
			out.Result = ResultClean
		}
		return out, nil
	}
	newBytes, err := s.newBytes(ctx, r, head, tree, st.LastTree)
	if err != nil {
		return out, err
	}
	out.NewBytes = newBytes
	ident := []string{
		"GIT_AUTHOR_NAME=" + IdentityName, "GIT_AUTHOR_EMAIL=" + IdentityEmail,
		"GIT_COMMITTER_NAME=" + IdentityName, "GIT_COMMITTER_EMAIL=" + IdentityEmail,
		"GIT_AUTHOR_DATE=@" + strconv.FormatInt(now.Unix(), 10) + " +0000",
		"GIT_COMMITTER_DATE=@" + strconv.FormatInt(now.Unix(), 10) + " +0000",
	}
	args := []string{"commit-tree", "--no-gpg-sign", tree}
	if !head.Unborn {
		args = append(args, "-p", head.Commit)
	}
	args = append(args, "-m", s.message(now, c.skipped))
	cm, err := s.Git.Run(ctx, r, ident, nil, args...)
	if err != nil {
		return out, err
	}
	out.Commit = strings.TrimSpace(string(cm))
	dropped, err := s.clearConflicts(ctx, r, out.Ref)
	out.Dropped = dropped
	if err != nil {
		return out, err
	}
	if _, err := s.Git.Run(ctx, r, nil, nil, "update-ref", "--create-reflog", "-m", "cairn wip", out.Ref, out.Commit); err != nil {
		return out, err
	}
	st.ChangeHash, st.LastTree, st.LastSnap, st.Capped, st.CapNeed = hash, tree, now, false, 0
	st.Ledger = append(st.Ledger, LedgerEntry{TS: now, Bytes: newBytes})
	out.Result = ResultSnapshot
	span := expireSpan(s.Cfg.Expire.Duration)
	if _, err := s.Git.Run(ctx, r, nil, nil, "reflog", "expire", "--expire="+span, "--expire-unreachable="+span, out.Ref); err != nil {
		return out, err
	}
	return out, nil
}

// pruneLedger drops ledger entries older than the window and returns the
// bytes of the ones left.
func (s Snapshotter) pruneLedger(st *RepoState, now time.Time) int64 {
	var ledger []LedgerEntry
	var used int64
	for _, e := range st.Ledger {
		if now.Sub(e.TS) < s.window() {
			ledger = append(ledger, e)
			used += e.Bytes
		}
	}
	st.Ledger = ledger
	return used
}

// clearConflicts deletes the refs under refs/wip/<id> that would stop ref
// from being created: a ref that is a directory prefix of it (a deleted
// branch foo when foo/bar is snapshotted) or one below it. Nothing outside
// refs/wip is ever touched.
// It returns each deleted ref as "<ref> <tip>", so the caller can log the
// tip and it stays findable while unreachable.
func (s Snapshotter) clearConflicts(ctx context.Context, r Repo, ref string) ([]string, error) {
	prefix := "refs/wip/" + r.WorktreeID
	b, err := s.Git.Run(ctx, r, nil, nil, "for-each-ref", "--format=%(refname) %(objectname)", prefix)
	if err != nil {
		return nil, err
	}
	var dropped []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		x, tip, _ := strings.Cut(line, " ")
		if x == "" || x == ref || !strings.HasPrefix(x, prefix+"/") {
			continue
		}
		if strings.HasPrefix(ref, x+"/") || strings.HasPrefix(x, ref+"/") {
			if _, err := s.Git.Run(ctx, r, nil, nil, "update-ref", "-d", x, tip); err != nil {
				return dropped, err
			}
			dropped = append(dropped, x+" "+tip)
		}
	}
	return dropped, nil
}

// message is "cairn wip <RFC3339>", plus the files left out for size.
func (s Snapshotter) message(now time.Time, skipped []string) string {
	msg := "cairn wip " + now.UTC().Format(time.RFC3339)
	if len(skipped) == 0 {
		return msg
	}
	names := make([]string, len(skipped))
	for i, p := range skipped {
		names[i] = p
		if strings.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			names[i] = strconv.Quote(p)
		}
	}
	return msg + "\n\nskipped (> " + s.Cfg.MaxFileSize.Journald() + "B): " + strings.Join(names, ", ")
}

// expireSpan renders d for git's --expire: whole days as "N.days", else
// hours; zero means the 14-day default.
func expireSpan(d time.Duration) string {
	if d <= 0 {
		d = 14 * 24 * time.Hour
	}
	if d%(24*time.Hour) == 0 {
		return strconv.FormatInt(int64(d/(24*time.Hour)), 10) + ".days"
	}
	return strconv.FormatInt(int64((d+time.Hour-1)/time.Hour), 10) + ".hours"
}

// parseStatus returns the paths listed by `git status --porcelain=v2 -z`,
// rename sources included. Submodules and untracked directories (nested
// repositories) are left out.
func parseStatus(b []byte) []string {
	toks := strings.Split(string(b), "\x00")
	var out []string
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t == "" {
			continue
		}
		var f []string
		switch t[0] {
		case '1':
			f = strings.SplitN(t, " ", 9)
		case '2':
			f = strings.SplitN(t, " ", 10)
			i++ // the rename source follows
			if len(f) == 10 && f[2][0] != 'S' && i < len(toks) && toks[i] != "" {
				out = append(out, toks[i])
			}
		case 'u':
			f = strings.SplitN(t, " ", 11)
		case '?':
			if p := t[min(2, len(t)):]; p != "" && !strings.HasSuffix(p, "/") {
				out = append(out, p)
			}
			continue
		default:
			continue
		}
		if len(f) < 9 || f[2] == "" || f[2][0] == 'S' {
			continue
		}
		out = append(out, f[len(f)-1])
	}
	return out
}

// changeHash is the SHA-256 of HEAD, the status output and each listed
// path's size and mtime, so a second edit to a modified file is a change.
func changeHash(r Repo, head HeadInfo, status []byte, paths []string) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\x00", r.WorktreeID, head.Branch, head.Commit)
	h.Write(status)
	for _, p := range paths {
		fi, err := os.Lstat(filepath.Join(r.WorkTree, p))
		if err != nil {
			_, _ = fmt.Fprintf(h, "%s\x00-\x00", p)
			continue
		}
		_, _ = fmt.Fprintf(h, "%s\x00%d\x00%d\x00", p, fi.Size(), fi.ModTime().UnixNano())
	}
	return hex.EncodeToString(h.Sum(nil))
}

// candidates is what classify decided for the listed paths: the
// update-index input, the files left out for size and the sum of the sizes
// of the files to add (an upper bound of the new blob bytes).
type candidates struct {
	stdin   []byte
	skipped []string
	upper   int64
	adds    map[string]int64 // regular files to add and their sizes
}

// classify sorts the listed paths from their lstat alone: gone ones are
// removed, credentials and directories (nested repositories) left out,
// files over max_file_size skipped, the rest added.
func (s Snapshotter) classify(r Repo, paths []string) candidates {
	creds := credentialMatcher()
	var c candidates
	for _, p := range paths {
		fi, err := os.Lstat(filepath.Join(r.WorkTree, p))
		switch {
		case err != nil:
			// Gone: --remove drops it.
		case creds.match(r.WorkTree, p):
			continue
		case fi.IsDir():
			continue
		case fi.Mode().IsRegular() && s.Cfg.MaxFileSize.Bytes > 0 && fi.Size() > s.Cfg.MaxFileSize.Bytes:
			c.skipped = append(c.skipped, p)
			continue
		default:
			c.upper += fi.Size()
			if fi.Mode().IsRegular() {
				if c.adds == nil {
					c.adds = map[string]int64{}
				}
				c.adds[p] = fi.Size()
			}
		}
		c.stdin = append(append(c.stdin, p...), 0)
	}
	return c
}

// buildTree writes the tree of HEAD plus the update-index input stdin into
// a temporary index and returns it.
func (s Snapshotter) buildTree(ctx context.Context, r Repo, head HeadInfo, stdin []byte) (string, error) {
	idx, cleanup, err := s.tempIndex()
	if err != nil {
		return "", err
	}
	defer cleanup()
	env := []string{"GIT_INDEX_FILE=" + idx}
	readArgs := []string{"read-tree", head.Commit}
	if head.Unborn {
		readArgs = []string{"read-tree", "--empty"}
	}
	if _, err := s.Git.Run(ctx, r, env, nil, readArgs...); err != nil {
		return "", err
	}
	_ = os.Chmod(idx, 0o600)
	if len(stdin) > 0 {
		if _, err := s.Git.Run(ctx, r, env, stdin, "update-index", "--add", "--remove", "-z", "--stdin"); err != nil {
			return "", err
		}
		_ = os.Chmod(idx, 0o600)
	}
	t, err := s.Git.Run(ctx, r, env, nil, "write-tree")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(t)), nil
}

type blob struct {
	sha  string
	size int64
}

// treeBlobs lists the regular-file blobs of tree by path; "" or an
// unreadable tree gives none.
func (s Snapshotter) treeBlobs(ctx context.Context, r Repo, tree string) map[string]blob {
	if tree == "" {
		return nil
	}
	b, err := s.Git.Run(ctx, r, nil, nil, "ls-tree", "-r", "-l", "-z", tree)
	if err != nil {
		return nil
	}
	out := map[string]blob{}
	for _, line := range strings.Split(string(b), "\x00") {
		meta, p, ok := strings.Cut(line, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 4 || f[1] != "blob" {
			continue
		}
		n, err := strconv.ParseInt(f[3], 10, 64)
		if err == nil {
			out[p] = blob{sha: f[2], size: n}
		}
	}
	return out
}

// alreadyHeld returns the bytes of adds whose content is the blob at the
// same path in lastTree: same size first, then `git hash-object` (which
// writes nothing) on those candidates only.
func (s Snapshotter) alreadyHeld(ctx context.Context, r Repo, lastTree string, adds map[string]int64) int64 {
	last := s.treeBlobs(ctx, r, lastTree)
	var held int64
	for p, size := range adds {
		b, ok := last[p]
		if !ok || b.size != size {
			continue
		}
		h, err := s.Git.Run(ctx, r, nil, nil, "hash-object", "--", p)
		if err == nil && strings.TrimSpace(string(h)) == b.sha {
			held += size
		}
	}
	return held
}

// tempIndex returns a fresh index path in <RuntimeDir>/cairn/wip (0700)
// and a cleanup removing it and its lock. Without a runtime directory it
// uses a private temp directory.
func (s Snapshotter) tempIndex() (string, func(), error) {
	var rnd [12]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", nil, err
	}
	name := hex.EncodeToString(rnd[:]) + ".index"
	if s.RuntimeDir == "" {
		dir, err := os.MkdirTemp("", "cairn-wip-")
		if err != nil {
			return "", nil, err
		}
		return filepath.Join(dir, name), func() { _ = os.RemoveAll(dir) }, nil
	}
	dir := filepath.Join(s.RuntimeDir, "cairn", "wip")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	_ = os.Chmod(dir, 0o700)
	p := filepath.Join(dir, name)
	return p, func() { _ = os.Remove(p); _ = os.Remove(p + ".lock") }, nil
}

// newBytes sums the sizes of the blobs tree adds or changes versus HEAD
// (every blob when unborn).
func (s Snapshotter) newBytes(ctx context.Context, r Repo, head HeadInfo, tree, lastTree string) (int64, error) {
	seen := map[string]bool{}
	// Blobs of the last snapshot are stored already: not new.
	for _, b := range s.treeBlobs(ctx, r, lastTree) {
		seen[b.sha] = true
	}
	var shas []string
	add := func(mode, sha string) {
		if (mode == "100644" || mode == "100755") && !seen[sha] {
			seen[sha] = true
			shas = append(shas, sha)
		}
	}
	if head.Unborn {
		b, err := s.Git.Run(ctx, r, nil, nil, "ls-tree", "-r", "-z", tree)
		if err != nil {
			return 0, err
		}
		for _, line := range strings.Split(string(b), "\x00") {
			meta, _, ok := strings.Cut(line, "\t")
			if f := strings.Fields(meta); ok && len(f) == 3 && f[1] == "blob" {
				add(f[0], f[2])
			}
		}
	} else {
		b, err := s.Git.Run(ctx, r, nil, nil, "diff-tree", "-r", "-z", "--no-renames", head.Commit, tree)
		if err != nil {
			return 0, err
		}
		for _, tok := range strings.Split(string(b), "\x00") {
			f := strings.Fields(strings.TrimPrefix(tok, ":"))
			if strings.HasPrefix(tok, ":") && len(f) == 5 && f[4] != "D" {
				add(f[1], f[3])
			}
		}
	}
	if len(shas) == 0 {
		return 0, nil
	}
	b, err := s.Git.Run(ctx, r, nil, []byte(strings.Join(shas, "\n")+"\n"), "cat-file", "--batch-check=%(objectsize)")
	if err != nil {
		return 0, err
	}
	var total int64
	for _, f := range strings.Fields(string(b)) {
		n, err := strconv.ParseInt(f, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("git cat-file: unexpected %q", f)
		}
		total += n
	}
	return total, nil
}

// credMatcher holds the credential patterns backups exclude.
type credMatcher struct{ abs, names []string }

// credentialMatcher takes the never-backed-up credential patterns from the
// backup excludes.
func credentialMatcher() credMatcher {
	var m credMatcher
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		dirs = xdg.Dirs{}
	}
	set, err := backup.Excludes(config.Backup{}, dirs)
	if err != nil {
		return m
	}
	for _, p := range set.Credentials {
		p = strings.TrimSuffix(p, "/")
		if filepath.IsAbs(p) {
			if dirs.Config != "" {
				m.abs = append(m.abs, p)
			}
			continue
		}
		if p != "" && !strings.Contains(p, "/") {
			m.names = append(m.names, strings.ToLower(p))
		}
	}
	return m
}

// match reports whether rel (relative to worktree) is a credential: any
// path component matches a name pattern (case-insensitively), or the path
// is inside an absolute excluded directory.
func (m credMatcher) match(worktree, rel string) bool {
	full := filepath.Join(worktree, rel)
	for _, a := range m.abs {
		if full == a || strings.HasPrefix(full, a+"/") {
			return true
		}
	}
	for _, comp := range strings.Split(strings.ToLower(rel), "/") {
		for _, pat := range m.names {
			if ok, _ := filepath.Match(pat, comp); ok {
				return true
			}
		}
	}
	return false
}

// CheckRefspecs lists the remote settings of r that would fetch or push
// refs/wip: a refspec whose source matches refs/wip/, or mirror = true.
// Each entry is "<config key> <value>".
func CheckRefspecs(ctx context.Context, g Git, r Repo) []string {
	b, err := g.Run(ctx, r, nil, nil, "config", "--get-regexp", `^remote\..*\.(fetch|push|mirror)$`)
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		key, val, _ := strings.Cut(line, " ")
		switch {
		case key == "":
			continue
		case strings.HasSuffix(key, ".mirror"):
			switch strings.ToLower(strings.TrimSpace(val)) {
			case "", "true", "yes", "on", "1":
				out = append(out, key+" true")
			}
		case refspecMatchesWIP(val):
			out = append(out, key+" "+val)
		}
	}
	sort.Strings(out)
	return out
}

// RemoteOf returns the remote name of a CheckRefspecs entry.
func RemoteOf(entry string) string {
	key, _, _ := strings.Cut(entry, " ")
	key = strings.TrimPrefix(key, "remote.")
	if i := strings.LastIndexByte(key, '.'); i >= 0 {
		return key[:i]
	}
	return key
}

// refspecMatchesWIP reports whether the source side of a refspec could
// match a ref under refs/wip/.
func refspecMatchesWIP(spec string) bool {
	s := strings.TrimPrefix(strings.TrimSpace(spec), "+")
	if strings.HasPrefix(s, "^") {
		return false
	}
	src, _, _ := strings.Cut(s, ":")
	if src == "" {
		return false
	}
	if i := strings.IndexByte(src, '*'); i >= 0 {
		prefix := src[:i]
		return strings.HasPrefix("refs/wip/", prefix) || strings.HasPrefix(prefix, "refs/wip/")
	}
	return strings.HasPrefix(src, "refs/wip/")
}

// Lock takes the WIP job lock in runtimeDir without waiting, so the timer,
// a manual run and the snapshot before a worktree restore never
// load-modify-save the state at once. busy is true when another run holds
// it.
func Lock(runtimeDir string) (unlock func(), busy bool, err error) {
	if err := os.MkdirAll(runtimeDir, 0o700); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(filepath.Join(runtimeDir, "wip.lock"), os.O_RDWR|os.O_CREATE, 0o600)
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

// ErrBusy is returned when another WIP run holds the lock.
var ErrBusy = errors.New("another WIP run is in progress")

// RunDeadline bounds a whole run, below the service's TimeoutStartSec
// (10min), so the job ends on its own and saves what it did.
const RunDeadline = 9 * time.Minute

// RunAll snapshots at most max repos, those run longest ago first, each
// within RepoTimeout and all within RunDeadline. A failure is recorded in
// st and the log, and the run goes on. Once ctx is done the remaining repos
// are "not attempted", which is not a failure. save, when set, is called
// after each attempted repo. It appends one wip.snapshot summary event, one
// per failure, and a wip.cap event when a repository becomes capped.
func RunAll(ctx context.Context, s Snapshotter, repos []Repo, st *State, log events.Log, max int, save func() error) []Outcome {
	if st.Repos == nil {
		st.Repos = map[string]RepoState{}
	}
	ctx, cancelRun := context.WithTimeout(ctx, RunDeadline)
	defer cancelRun()
	order := Order(repos, st, max)
	boot, _ := events.CurrentBoot(log.Root)
	record := func(kind string, data map[string]any) {
		_ = log.Append(events.Event{TS: s.now().UTC(), Boot: boot, Source: "wip-snapshot", Kind: kind, Data: data})
	}
	var outs []Outcome
	counts := map[string]int{}
	for _, r := range order {
		if ctx.Err() != nil {
			outs = append(outs, Outcome{Result: ResultNotAttempted, Repo: r.WorkTree})
			counts[ResultNotAttempted]++
			continue
		}
		rs := st.Repos[r.WorkTree]
		wasCapped := rs.Capped
		cctx, cancel := context.WithTimeout(ctx, RepoTimeout)
		out, err := s.Snapshot(cctx, r, &rs)
		if err == nil {
			rs.Refspecs = CheckRefspecs(cctx, s.Git, r)
		}
		cancel()
		if err != nil && ctx.Err() != nil {
			// Cut short by the run ending, not by the repository.
			outs = append(outs, Outcome{Result: ResultNotAttempted, Repo: r.WorkTree})
			counts[ResultNotAttempted]++
			continue
		}
		rs.LastRun = s.now()
		if err != nil {
			out = Outcome{Result: ResultFailed, Repo: r.WorkTree, Ref: out.Ref, Error: err.Error()}
			rs.Failures++
			rs.LastError = err.Error()
			record(events.KindWIPSnapshot, map[string]any{"repo": r.WorkTree, "result": ResultFailed, "error": rs.LastError, "failures": rs.Failures})
		} else {
			rs.Failures, rs.LastError = 0, ""
			if out.Result == ResultCapped && !wasCapped {
				record(events.KindWIPCap, map[string]any{"repo": r.WorkTree, "new_bytes": out.NewBytes, "size_cap": s.Cfg.SizeCap.Bytes})
			}
		}
		for _, d := range out.Dropped {
			ref, tip, _ := strings.Cut(d, " ")
			record(events.KindWIPSnapshot, map[string]any{"repo": r.WorkTree, "result": "dropped-ref", "ref": ref, "tip": tip})
		}
		st.Repos[r.WorkTree] = rs
		counts[out.Result]++
		outs = append(outs, out)
		if save != nil {
			_ = save()
		}
	}
	record(events.KindWIPSnapshot, map[string]any{
		"repos": len(order), "snapshots": counts[ResultSnapshot],
		"skipped":       counts[ResultBusy] + counts[ResultCapped],
		"unchanged":     counts[ResultUnchanged] + counts[ResultClean],
		"failed":        counts[ResultFailed],
		"not_attempted": counts[ResultNotAttempted],
	})
	return outs
}

// Order returns repos by oldest LastRun first (never run first), cut to max
// when max > 0.
func Order(repos []Repo, st *State, max int) []Repo {
	order := append([]Repo(nil), repos...)
	sort.SliceStable(order, func(i, j int) bool {
		return st.Repos[order[i].WorkTree].LastRun.Before(st.Repos[order[j].WorkTree].LastRun)
	})
	if max > 0 && len(order) > max {
		order = order[:max]
	}
	return order
}
