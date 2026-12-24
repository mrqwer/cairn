// Package hubcli is the `hub` and `handoff` commands, shared by cairn and cairn-desk. It
// builds on every OS: what differs per program (where state lives, how the hub.url setting is
// read and written) comes in through Env.
package hubcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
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

// Token is what `hub join` stores: the hub, who joined and their two tokens.
type Token struct {
	URL    string    `json:"url"`
	Member string    `json:"member"`
	Role   string    `json:"role"`
	Person string    `json:"person_token"`
	Agent  string    `json:"agent_token"`
	Joined time.Time `json:"joined"`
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

// SaveToken writes the token file 0600 in a 0700 directory, atomically.
func SaveToken(state string, t Token) error {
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
	tok := t.Person
	if agent {
		tok = t.Agent
	}
	return &client.Client{URL: u, Token: tok}, t, nil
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
