// Package usage reports the plan limits of every account of every AI tool
// (how much of each window is used, when it resets) and the local activity
// on each account. A refresher asks each tool's own source in parallel,
// with short timeouts, and writes the result to a cache (0600, no
// credential in it); readers show the cache at once with its age.
//
// Credentials are read in-process only (a regular file of this user, not
// a link, owner-only permissions), sent only to the tool's own endpoint,
// and never printed, logged, cached or put in an error.
package usage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/events"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// The limit sources an adapter's limits key names.
const (
	// SourceClaudeOAuth asks the endpoint Claude Code's /usage asks, with
	// the account's OAuth token.
	SourceClaudeOAuth = "claude-oauth@1"
	// SourceCodexAppServer asks codex app-server (JSON-RPC on stdio) run
	// on the account.
	SourceCodexAppServer = "codex-app-server@1"
	// SourceAgyLanguageServer asks the local API of a running agy.
	SourceAgyLanguageServer = "agy-language-server@1"
)

// Timeouts of one fetch, per source.
var Timeouts = map[string]time.Duration{
	SourceClaudeOAuth:       5 * time.Second,
	SourceCodexAppServer:    8 * time.Second,
	SourceAgyLanguageServer: 1 * time.Second,
}

// Account states.
const (
	StateOK = "ok"
	// StateExpired: the tool's endpoint refused the login, or it cannot
	// be read; it must be renewed (Note says how).
	StateExpired = "login-expired"
	// StateIdle: the token is past its expiry because the tool has not
	// run on the account lately (it renews the token when it runs); the
	// last figures are kept, stale.
	StateIdle = "idle"
	// StateLoggedOut: the account has no login file.
	StateLoggedOut = "logged-out"
	// StateNotRunning: the source is a running program that is not running.
	StateNotRunning = "not-running"
	// StateError: the fetch failed; Windows may hold the last figures
	// (Stale).
	StateError = "error"
)

// MaxAge is how old the cache may be before a reader asks for a refresh.
const MaxAge = 60 * time.Second

// Thresholds of the tones: below Warn ok, below Crit warn, else crit.
const (
	Warn = 70.0
	Crit = 90.0
)

// Window is one limit window: how much of it is used and when it resets.
type Window struct {
	// Label is "5h", "7d" or a per-model window ("7d opus").
	Label    string    `json:"label"`
	Percent  float64   `json:"percent"`
	ResetsAt time.Time `json:"resets_at,omitzero"`
}

// Account is the usage of one account of one tool.
type Account struct {
	Tool  string `json:"tool"`
	Name  string `json:"name"`
	Email string `json:"email,omitempty"`
	Plan  string `json:"plan,omitempty"`
	State string `json:"state"`
	// Note is one line for a state other than ok: what to do.
	Note    string   `json:"note,omitempty"`
	Windows []Window `json:"windows"`
	// FetchedAt is when Windows were fetched; Stale marks figures kept
	// from an earlier fetch after this one failed.
	FetchedAt time.Time `json:"fetched_at,omitzero"`
	Stale     bool      `json:"stale,omitempty"`
	// The local activity: conversations running and waiting on the
	// account, and the tokens of the transcripts of its conversations.
	Running     int   `json:"running"`
	Waiting     int   `json:"waiting"`
	TokensToday int64 `json:"tokens_today"`
	Tokens7d    int64 `json:"tokens_7d"`
	// secrets are the credentials the source read: scrubbed from every
	// string before the account leaves Fetch.
	secrets []string
}

// Worst is the highest percent of a's windows (-1 when it has none).
func (a Account) Worst() float64 {
	w := -1.0
	for _, x := range a.Windows {
		w = max(w, x.Percent)
	}
	return w
}

// Report is the cache: every account, and when it was refreshed.
type Report struct {
	UpdatedAt time.Time `json:"updated_at,omitzero"`
	Accounts  []Account `json:"accounts"`
}

// Worst is the highest window percent over every account, and its
// account (-1 when no account has a window).
func (r Report) Worst() (float64, Account) {
	w, at := -1.0, Account{}
	for _, a := range r.Accounts {
		if p := a.Worst(); p > w {
			w, at = p, a
		}
	}
	return w, at
}

// Tone is ok, warn or crit for a percent.
func Tone(p float64) string {
	switch {
	case p >= Crit:
		return "crit"
	case p >= Warn:
		return "warn"
	}
	return "ok"
}

// Path is the cache file.
func Path(dirs xdg.Dirs) string { return filepath.Join(dirs.State, "usage.json") }

// maxCache bounds the cache file read.
const maxCache = 4 << 20

// Load reads the cache (ok false when there is none or it cannot be read:
// readers then show no figures and ask for a refresh).
func Load(dirs xdg.Dirs) (Report, bool) {
	b, err := ReadPrivate(Path(dirs), maxCache, false)
	if err != nil {
		return Report{}, false
	}
	var r Report
	if json.Unmarshal(b, &r) != nil {
		return Report{}, false
	}
	return r, true
}

// Save writes the cache atomically, 0600, and announces it on the change
// bus at once (the web server's refresher runs for long; a bus that cannot
// be written is left to the views' poll).
func Save(dirs xdg.Dirs, r Report) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dirs.State, 0o700); err != nil {
		return err
	}
	if err := (fsx.Root{Dir: "/"}).WriteAtomic(Path(dirs), append(b, '\n'), 0o600); err != nil {
		return err
	}
	_, _ = events.Bump(dirs.Runtime, events.ChangeUsage)
	return nil
}

// ErrBusy: another refresh holds the lock.
var ErrBusy = errors.New("a usage refresh is already running")

// Lock takes the refresh lock, waiting up to wait (0: not at all, then
// ErrBusy). The returned func releases it.
func Lock(dirs xdg.Dirs, wait time.Duration) (func(), error) {
	if err := os.MkdirAll(dirs.State, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dirs.State, "usage.lock"), os.O_RDWR|os.O_CREATE|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) || !time.Now().Before(deadline) {
			_ = f.Close()
			if errors.Is(err, unix.EWOULDBLOCK) {
				return nil, ErrBusy
			}
			return nil, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// ErrNotPrivate refuses a credential file others can read or that is not
// a regular file of this user. The reason comes before the path in the
// error, so a note cut to its length keeps it with a long home.
var ErrNotPrivate = errors.New("not a regular file of yours with owner-only permissions (chmod 600)")

// ReadPrivate reads at most max bytes of path: opened without following a
// link and without blocking, it must be a regular file of this user; with
// ownerOnly its permissions must give nothing to group or others.
// A missing file is fs.ErrNotExist.
func ReadPrivate(path string, max int64, ownerOnly bool) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0) //nolint:gosec // a tool's own file of this account
	if errors.Is(err, unix.ELOOP) {
		return nil, fmt.Errorf("%w: %s", ErrNotPrivate, path)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.Mode().IsRegular() || !ok || int(st.Uid) != os.Getuid() || (ownerOnly && fi.Mode().Perm()&0o077 != 0) {
		return nil, fmt.Errorf("%w: %s", ErrNotPrivate, path)
	}
	if fi.Size() > max {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, max)
	}
	return io.ReadAll(io.LimitReader(f, max))
}

// loggedOut reports whether err is a missing file.
func loggedOut(err error) bool { return errors.Is(err, fs.ErrNotExist) }
