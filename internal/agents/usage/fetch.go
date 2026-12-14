package usage

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mrqwer/cairn/internal/ui"
)

// Target is one account to ask: its tool's limit source and where the
// tool keeps the account.
type Target struct {
	Tool, Name string
	// Source is the adapter's limits key.
	Source string
	// Dir is the tool's directory on this account (its base dir for
	// main); Home the user's home.
	Dir, Home string
	// LoggedIn is the login file (relative to Dir) whose absence means
	// logged out ("" when the tool has no accounts).
	LoggedIn string
	// Binary is the tool's program (a source that runs it); Env the
	// account's variable (none for main) and EnvVar its name, removed
	// from the inherited environment.
	Binary string
	Env    []string
	EnvVar string
}

// Fetcher asks the sources. The zero value works; tests replace the
// endpoints.
type Fetcher struct {
	// Client is used for every request (nil: a client of its own).
	Client *http.Client
	// ClaudeURL is the usage endpoint (default the real one).
	ClaudeURL string
	// AgyPorts lists the loopback ports a running agy of home listens on
	// (default: from /proc).
	AgyPorts func(home string) []int
	// AgyHost is the address agy ports are asked on (default 127.0.0.1).
	AgyHost string
	// Environ is the environment a tool runs with (default os.Environ()).
	Environ []string
	// LookPath finds a tool's program (default exec.LookPath).
	LookPath func(string) (string, error)
	Now      func() time.Time
}

func (f Fetcher) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

func (f Fetcher) client() *http.Client {
	if f.Client != nil {
		return f.Client
	}
	return &http.Client{}
}

// Fetch asks t's source, bounded by its timeout. It never returns a
// credential: a failure is a state and a one-line note.
func (f Fetcher) Fetch(ctx context.Context, t Target) Account {
	a := Account{Tool: t.Tool, Name: t.Name, Windows: []Window{}}
	timeout, ok := Timeouts[t.Source]
	if !ok {
		a.State, a.Note = StateError, fmt.Sprintf("limits source %q is not one cairn knows", t.Source)
		return a
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	switch t.Source {
	case SourceClaudeOAuth:
		f.claude(ctx, t, &a)
	case SourceCodexAppServer:
		f.codex(ctx, t, &a)
	case SourceAgyLanguageServer:
		f.agy(ctx, t, &a)
	}
	if a.State == StateOK {
		a.FetchedAt = f.now().UTC()
	}
	a.Note = oneLine(a.Note)
	sort.SliceStable(a.Windows, func(i, j int) bool { return windowRank(a.Windows[i].Label) < windowRank(a.Windows[j].Label) })
	return a
}

// windowRank puts 5h first, then 7d, then the per-model windows.
func windowRank(l string) int {
	switch l {
	case "5h":
		return 0
	case "7d":
		return 1
	}
	return 2
}

// FetchAll asks every target in parallel; the result keeps targets'
// order. A failed fetch keeps prev's figures of the account, marked stale.
func (f Fetcher) FetchAll(ctx context.Context, targets []Target, prev Report) []Account {
	out := make([]Account, len(targets))
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = f.Fetch(ctx, t)
		}()
	}
	wg.Wait()
	old := map[string]Account{}
	for _, a := range prev.Accounts {
		old[a.Tool+"/"+a.Name] = a
	}
	for i := range out {
		a := &out[i]
		p, ok := old[a.Tool+"/"+a.Name]
		if !ok {
			continue
		}
		if a.Email == "" {
			a.Email = p.Email
		}
		if a.Plan == "" {
			a.Plan = p.Plan
		}
		if (a.State == StateError || a.State == StateNotRunning) && len(p.Windows) > 0 {
			a.Windows, a.FetchedAt, a.Stale = p.Windows, p.FetchedAt, true
		}
	}
	return out
}

// loginNote is the note of an expired login.
func loginNote(t Target) string {
	return "login expired — cairn account login " + t.Tool + " " + t.Name
}

// oneLine is a safe line of at most 160 bytes.
func oneLine(s string) string {
	s = ui.SafeLine(s)
	if len(s) > 160 {
		s = strings.ToValidUTF8(s[:160], "") + "…"
	}
	return s
}
