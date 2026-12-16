package profile

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	"github.com/mrqwer/cairn/v3/internal/fsx"
)

// Quota statuses.
const (
	// QuotaKnown: the tool wrote its limits locally; AsOf says when.
	QuotaKnown = "known"
	// QuotaUnknown: the tool exposes nothing cairn can read; Reason says why.
	QuotaUnknown = "unknown"
)

// QuotaCodexRollout reads the rate limits codex writes into its session
// files (event_msg / token_count / rate_limits).
const QuotaCodexRollout = "codex-rollout@1"

// MaxQuotaTail is how much of the end of a session file is read.
const MaxQuotaTail = 4 << 20

// Limit is one usage window of a tool's plan.
type Limit struct {
	// ID is the tool's name of the limit (codex: "codex").
	ID string `json:"id"`
	// Window is primary or secondary.
	Window        string    `json:"window"`
	UsedPercent   float64   `json:"used_percent"`
	WindowMinutes int       `json:"window_minutes"`
	ResetsAt      time.Time `json:"resets_at,omitzero"`
	// Reset is set when ResetsAt has passed: the figure is from before
	// the window started again.
	Reset bool `json:"reset"`
}

// Quota is what a tool exposes locally about its limits. Nothing is asked
// over the network.
type Quota struct {
	Tool   string    `json:"tool"`
	Status string    `json:"status"`
	Reason string    `json:"reason,omitempty"`
	Source string    `json:"source,omitempty"`
	File   string    `json:"file,omitempty"`
	AsOf   time.Time `json:"as_of,omitzero"`
	Plan   string    `json:"plan,omitempty"`
	Limits []Limit   `json:"limits"`
}

// ReadQuota reads the quota of the tool a describes from its local files,
// as its adapter's quota source says; every other tool is unknown.
func ReadQuota(root fsx.Root, home string, a adapter.Adapter, now time.Time) Quota {
	q := Quota{Tool: a.Name, Status: QuotaUnknown, Source: a.Quota, Limits: []Limit{}}
	switch a.Quota {
	case "":
		q.Reason = a.Name + " keeps no limit data on disk that cairn can read"
		return q
	case QuotaCodexRollout:
	default:
		q.Reason = fmt.Sprintf("quota source %q is not one cairn knows", a.Quota)
		return q
	}
	p, err := newestHistory(root, home, a)
	if err != nil {
		q.Reason = err.Error()
		return q
	}
	q.File = p
	tail, err := readTail(root.Path(p), MaxQuotaTail)
	if err != nil {
		q.Reason = err.Error()
		return q
	}
	if !codexLimits(&q, tail, now) {
		q.Reason = "the newest " + a.Name + " session holds no rate limits yet"
	}
	return q
}

// newestHistory is the most recently modified file matching the adapter's
// history.locator.
func newestHistory(root fsx.Root, home string, a adapter.Adapter) (string, error) {
	loc := a.History.Locator
	if loc == "" {
		return "", fmt.Errorf("adapter %s declares no history.locator", a.Name)
	}
	if strings.HasPrefix(loc, "~/") {
		loc = filepath.Join(home, loc[2:])
	}
	ms, err := filepath.Glob(root.Path(strings.ReplaceAll(loc, "{native_id}", "*")))
	if err != nil {
		return "", err
	}
	var best string
	var bestAt time.Time
	for _, m := range ms {
		fi, err := os.Lstat(m)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if best == "" || fi.ModTime().After(bestAt) {
			best, bestAt = m, fi.ModTime()
		}
	}
	if best == "" {
		return "", fmt.Errorf("no %s session found", a.Name)
	}
	return strings.TrimPrefix(best, strings.TrimSuffix(root.Path("/"), "/")), nil
}

// readTail reads at most max bytes from the end of the regular file p
// (not a symlink), without the first
// (partial) line when it starts mid-file.
func readTail(p string, max int64) ([]byte, error) {
	// No symlink, and no blocking open (a FIFO swapped in after the scan);
	// the open file itself must be a regular file.
	f, err := os.OpenFile(p, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0) //nolint:gosec // a tool's own session file, found through its adapter
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", p)
	}
	off := max64(fi.Size()-max, 0)
	b := make([]byte, fi.Size()-off)
	if _, err := f.ReadAt(b, off); err != nil && err != io.EOF {
		return nil, err
	}
	if off > 0 {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		} else {
			b = nil
		}
	}
	return b, nil
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

type codexWindow struct {
	UsedPercent   *float64 `json:"used_percent"`
	WindowMinutes int      `json:"window_minutes"`
	ResetsAt      int64    `json:"resets_at"`
}

type codexLine struct {
	Timestamp time.Time `json:"timestamp"`
	Type      string    `json:"type"`
	Payload   struct {
		Type       string `json:"type"`
		RateLimits *struct {
			LimitID   string       `json:"limit_id"`
			Primary   *codexWindow `json:"primary"`
			Secondary *codexWindow `json:"secondary"`
			PlanType  string       `json:"plan_type"`
		} `json:"rate_limits"`
	} `json:"payload"`
}

// codexLimits fills q from the last token_count event with a usage window
// (codex also reports limits without windows, e.g. "premium"; those are
// skipped). Malformed lines are skipped.
func codexLimits(q *Quota, data []byte, now time.Time) bool {
	lines := bytes.Split(data, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		if !bytes.Contains(line, []byte(`"rate_limits"`)) {
			continue
		}
		var l codexLine
		if json.Unmarshal(line, &l) != nil || l.Type != "event_msg" || l.Payload.Type != "token_count" || l.Payload.RateLimits == nil {
			continue
		}
		rl := l.Payload.RateLimits
		var out []Limit
		for _, w := range []struct {
			name string
			v    *codexWindow
		}{{"primary", rl.Primary}, {"secondary", rl.Secondary}} {
			if w.v == nil || w.v.UsedPercent == nil {
				continue
			}
			lim := Limit{ID: rl.LimitID, Window: w.name, UsedPercent: *w.v.UsedPercent, WindowMinutes: w.v.WindowMinutes}
			if w.v.ResetsAt > 0 {
				lim.ResetsAt = time.Unix(w.v.ResetsAt, 0).UTC()
				lim.Reset = !now.Before(lim.ResetsAt)
			}
			out = append(out, lim)
		}
		if len(out) == 0 {
			continue
		}
		q.Status, q.Reason, q.AsOf, q.Plan, q.Limits = QuotaKnown, "", l.Timestamp.UTC(), rl.PlanType, out
		return true
	}
	return false
}
