// Package hubcli is the `hub` and `handoff` commands, shared by cairn and cairn-desk. It
// builds on every OS: what differs per program (where state lives, how the hub.url setting is
// read and written) comes in through Env.
package hubcli

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
	"github.com/mrqwer/cairn/v4/internal/keychain"
)

// Env is what the commands need from the program that registers them.
type Env struct {
	// Prog names the program in messages ("cairn", "cairn-desk").
	Prog string
	// StateDir is the program's state directory; the tokens live in <state>/hub/token.json.
	StateDir func() (string, error)
	// URL returns the hub.url setting ("" when unset).
	URL func() (string, error)
	// SetURL stores the hub.url setting after a join; nil stores nothing (the token file
	// keeps the URL too).
	SetURL func(cmd *cobra.Command, url string) error
	// DefaultMode returns the hub.mode setting, the mode of a new handoff when none is given;
	// nil or "" leaves it to the hub (facts-auto).
	DefaultMode func() string
	// ContractDir is where `handoff contract ID --save` writes when no folder is given: the
	// current project's contract folder; nil = "contracts" in the working directory.
	ContractDir func() (string, error)
	// StartWork runs `handoff work` once the handoff checked out: add the board task, start
	// the agent or say how; nil prints the prompt for the person to paste.
	StartWork func(cmd *cobra.Command, w Work) error
}

// Mode is the mode for a new handoff: m when set, else the program's default.
func (e Env) Mode(m handoff.Mode) handoff.Mode {
	if m == "" && e.DefaultMode != nil {
		m = handoff.Mode(e.DefaultMode())
	}
	return m
}

// NewCmds returns the `hub` and `handoff` command trees.
func NewCmds(env Env) []*cobra.Command {
	return []*cobra.Command{NewHubCmd(env), NewHandoffCmd(env)}
}

// Token is what `hub join` stores: the hub, who joined and their two tokens. The agent token
// stays in the file, for the MCP server the agents start. The person token goes to the OS
// keychain when there is one (PersonIn "keychain", Person "" in the file); else it stays in
// the file too. CA is a PEM file of the hub's certificate authority (hub join --ca).
type Token struct {
	URL      string    `json:"url"`
	Member   string    `json:"member"`
	Role     string    `json:"role"`
	Person   string    `json:"person_token,omitempty"`
	PersonIn string    `json:"person_in,omitempty"`
	Agent    string    `json:"agent_token"`
	CA       string    `json:"ca,omitempty"`
	Joined   time.Time `json:"joined"`
}

// keychainService is the keychain item's service; the account names the state dir, so
// cairn and cairn-desk (and test homes) keep separate items.
const keychainService = "cairn-hub"

func keychainAccount(state string) string {
	if abs, err := filepath.Abs(state); err == nil {
		state = abs
	}
	sum := sha256.Sum256([]byte(state))
	return "person-" + hex.EncodeToString(sum[:8])
}

// personCache keeps person tokens read from the keychain (one lookup per process and join).
var personCache sync.Map // state|url|member|joined -> string

func cacheKey(state string, t Token) string {
	return state + "|" + t.URL + "|" + t.Member + "|" + t.Joined.String()
}

// PersonStore says where the person token is kept: the keychain's name, or the token file and
// why (no keychain on this machine, or hub token --store file).
func PersonStore(state string) string {
	t, err := LoadToken(state)
	if err == nil && t.PersonIn == "keychain" {
		if ks, _ := keychain.OSSecrets(); ks != nil {
			return ks.Name()
		}
		return "the OS keychain"
	}
	if err == nil && t.PersonIn == "file" {
		return TokenPath(state) + " (kept there by hub token --store file)"
	}
	_, why := keychain.OSSecrets()
	if why == "" {
		why = "it moves to the OS keychain at the next person command"
	}
	return TokenPath(state) + " (" + why + ")"
}

// forget drops the cached person tokens of a state dir (after the token moved).
func forget(state string) {
	personCache.Range(func(k, _ any) bool {
		if strings.HasPrefix(k.(string), state+"|") {
			personCache.Delete(k)
		}
		return true
	})
}

// personToken returns t's person token: from the keychain, or from the file (moving it to the
// keychain when one is there: the first use after an older join; not when hub token --store
// file pinned it there).
func personToken(prog, state string, t Token) (string, error) {
	key := cacheKey(state, t)
	if v, ok := personCache.Load(key); ok {
		return v.(string), nil
	}
	ks, why := keychain.OSSecrets()
	ctx := context.Background()
	if t.PersonIn != "keychain" {
		if ks != nil && t.Person != "" && t.PersonIn != "file" {
			if err := ks.Set(ctx, keychainService, keychainAccount(state), "cairn hub person token ("+t.Member+")", t.Person); err == nil {
				moved := t
				moved.Person, moved.PersonIn = "", "keychain"
				if err := writeToken(state, moved); err != nil {
					return "", err
				}
			}
		}
		personCache.Store(key, t.Person)
		return t.Person, nil
	}
	if ks == nil {
		return "", fmt.Errorf("the person token is in the OS keychain, which is not reachable here (%s). "+
			"Over SSH, reach your desktop's keychain (export DBUS_SESSION_BUS_ADDRESS from the desktop session, or run under dbus-run-session with the keyring unlocked), "+
			"or keep the token in %s: run `%s hub token --store file` once in the desktop session", why, TokenPath(state), prog)
	}
	p, err := ks.Get(ctx, keychainService, keychainAccount(state))
	if err != nil {
		return "", fmt.Errorf("reading the person token from %s: %w; run hub join again", ks.Name(), err)
	}
	personCache.Store(key, p)
	return p, nil
}

// StorePerson moves the person token of the joined state dir to "file" (token.json, 0600:
// for SSH and headless use; agents with a shell can read it) or "keychain"; it returns where
// the token is now.
func StorePerson(state, to string) (string, error) {
	if to != "file" && to != "keychain" {
		return "", fmt.Errorf("--store is file or keychain, not %q", to)
	}
	t, err := LoadToken(state)
	if err != nil {
		return "", err
	}
	ks, why := keychain.OSSecrets()
	ctx := context.Background()
	acct := keychainAccount(state)
	defer forget(state)
	if to == "file" {
		if t.PersonIn == "keychain" {
			if ks == nil {
				return "", fmt.Errorf("the OS keychain is not reachable here (%s); run this in the desktop session", why)
			}
			p, err := ks.Get(ctx, keychainService, acct)
			if err != nil {
				return "", fmt.Errorf("reading the person token from %s: %w", ks.Name(), err)
			}
			t.Person = p
		}
		if t.Person == "" {
			return "", fmt.Errorf("no person token in %s; run hub join again", TokenPath(state))
		}
		t.PersonIn = "file"
		if err := writeToken(state, t); err != nil {
			return "", err
		}
		if ks != nil {
			if err := ks.Delete(ctx, keychainService, acct); err != nil && !errors.Is(err, keychain.ErrNotFound) {
				return TokenPath(state), fmt.Errorf("token kept in %s, but the keychain item was not removed: %w", TokenPath(state), err)
			}
		}
		return TokenPath(state), nil
	}
	if ks == nil {
		return "", fmt.Errorf("no OS keychain here (%s)", why)
	}
	if t.PersonIn == "keychain" {
		return ks.Name(), nil
	}
	if t.Person == "" {
		return "", fmt.Errorf("no person token in %s; run hub join again", TokenPath(state))
	}
	if err := ks.Set(ctx, keychainService, acct, "cairn hub person token ("+t.Member+")", t.Person); err != nil {
		return "", err
	}
	t.Person, t.PersonIn = "", "keychain"
	if err := writeToken(state, t); err != nil {
		return "", err
	}
	return ks.Name(), nil
}

// TokenPath is the token file under a state directory.
func TokenPath(state string) string { return filepath.Join(state, "hub", "token.json") }

// LoadToken reads the token file; an error matching fs.ErrNotExist means not joined.
func LoadToken(state string) (Token, error) {
	var t Token
	b, err := os.ReadFile(TokenPath(state))
	if err != nil {
		return t, err
	}
	if err := json.Unmarshal(b, &t); err != nil {
		return t, fmt.Errorf("%s: %w", TokenPath(state), err)
	}
	return t, nil
}

// SaveToken stores t: the person token in the OS keychain when there is one, the rest (and
// otherwise the person token too) in the token file, 0600 in a 0700 directory, atomically.
func SaveToken(state string, t Token) error {
	if ks, _ := keychain.OSSecrets(); ks != nil && t.Person != "" {
		if err := ks.Set(context.Background(), keychainService, keychainAccount(state), "cairn hub person token ("+t.Member+")", t.Person); err == nil {
			t.Person, t.PersonIn = "", "keychain"
		}
	} else if t.Person != "" {
		t.PersonIn = ""
	}
	return writeToken(state, t)
}

func writeToken(state string, t Token) error {
	p := TokenPath(state)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".token.json.tmp*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(b)
	if err == nil {
		err = tmp.Chmod(0o600)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), p)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}

// Client returns a client of the joined hub with the person token (agent false) or the
// agent token (agent true), and the stored token.
func (e Env) Client(agent bool) (*client.Client, Token, error) {
	state, err := e.StateDir()
	if err != nil {
		return nil, Token{}, err
	}
	t, err := LoadToken(state)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, t, fmt.Errorf("not joined to a hub; run: %s hub join <url> <code>", e.prog())
	}
	if err != nil {
		return nil, t, err
	}
	u := t.URL
	if e.URL != nil {
		set, err := e.URL()
		if err != nil {
			return nil, t, err
		}
		if set != "" && strings.TrimRight(set, "/") != strings.TrimRight(t.URL, "/") {
			return nil, t, fmt.Errorf("hub.url is %s but the token is for %s; run %s hub join again", set, t.URL, e.prog())
		}
	}
	tok := t.Agent
	if !agent {
		if tok, err = personToken(e.prog(), state, t); err != nil {
			return nil, t, err
		}
		t.Person = tok
	}
	hc, err := httpClient(t.CA)
	if err != nil {
		return nil, t, err
	}
	return &client.Client{URL: u, Token: tok, HTTP: hc}, t, nil
}

func (e Env) prog() string {
	if e.Prog == "" {
		return "cairn"
	}
	return e.Prog
}

// checkURL accepts an http(s) URL with a host and no query; it returns it without a
// trailing slash and whether it is plain http to another machine.
func checkURL(raw string) (string, bool, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", false, fmt.Errorf("%q is not a hub URL such as https://hub.example.com:8740", raw)
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	plain := u.Scheme == "http" && host != "localhost" && (ip == nil || !ip.IsLoopback())
	return strings.TrimRight(u.String(), "/"), plain, nil
}

// safe makes hub text (written by other members) harmless on a terminal: control characters
// other than newline and tab become '?'. line also folds newlines.
func safe(s string, line bool) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' && line, r == '\t' && line:
			return ' '
		case r == '\n', r == '\t':
			return r
		case r < 0x20, r == 0x7f, r >= 0x80 && r < 0xa0, r == '\u2028', r == '\u2029', r >= '\u202a' && r <= '\u202e', r >= '\u2066' && r <= '\u2069':
			return '?'
		}
		return r
	}, s)
}

func sl(s string) string { return safe(s, true) }

// ago is a short duration: 45s, 12m, 3h, 2d.
func ago(sec int64) string {
	d := time.Duration(sec) * time.Second
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", sec)
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func printJSON(cmd *cobra.Command, v any) error {
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// httpClient is nil (the default client) without a CA file, else a client that also trusts
// the CA in that PEM file (hub join --ca: a self-signed or company CA).
func httpClient(caFile string) (*http.Client, error) {
	if caFile == "" {
		return nil, nil
	}
	b, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("hub CA file (hub join --ca): %w", err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(b) {
		return nil, fmt.Errorf("hub CA file %s holds no PEM certificate", caFile)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return &http.Client{Timeout: 30 * time.Second, Transport: tr}, nil
}
