package desk

import (
	"os"
	"path/filepath"
	"slices"

	"github.com/mrqwer/cairn/v4/internal/agents/account"
	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// The desk's accounts are cairn's (internal/agents/account): "main" is the
// tool's own folder, the others are the ones `cairn account add` made. A
// conversation on an account runs with the account's config-dir variable
// and its transcripts are read from the account's folder.

// deskTools are the tools the desk runs.
var deskTools = []string{"claude", "codex"}

// deskAccount is one account of a tool.
type deskAccount struct {
	Tool, Name, Dir string
	LoggedIn        bool
}

// adapters are the built-in adapters of the desk's tools, overridden by
// cairn's own tool files when cairn's config folder is known.
func (s *Server) adapters() map[string]adapter.Adapter {
	s.adOnce.Do(func() {
		dirs := s.o.Dirs
		if dirs.Config == "" {
			// No cairn config folder: built-ins only (a folder that
			// does not exist, never a path relative to the cwd).
			dirs.Config = filepath.Join(s.o.State, "no-cairn-config")
		}
		as, _, err := adapter.Load(fsx.Root{}, dirs)
		if err != nil {
			s.logf("cairn-desk: tool adapters: %v", err)
		}
		s.ads = map[string]adapter.Adapter{}
		for _, a := range as {
			if slices.Contains(deskTools, a.Name) {
				s.ads[a.Name] = a
			}
		}
	})
	return s.ads
}

// dirs are cairn's folders with the desk's home.
func (s *Server) dirs() xdg.Dirs {
	d := s.o.Dirs
	d.Home = s.hist.home
	return d
}

// accountsOf are tool's accounts: main first, then the registry's.
func (s *Server) accountsOf(tool string) []deskAccount {
	a, ok := s.adapters()[tool]
	if !ok || s.hist.home == "" {
		return nil
	}
	names := []string{account.Main}
	if a.HasAccounts() && s.o.Dirs.Config != "" {
		if b, err := os.ReadFile(account.RegistryPath(s.o.Dirs)); err == nil {
			if r, err := account.DecodeRegistry(b); err == nil {
				names = append(names, r[tool]...)
			}
		}
	}
	out := make([]deskAccount, 0, len(names))
	for _, n := range names {
		dir := account.Path(a, s.dirs(), n)
		out = append(out, deskAccount{Tool: tool, Name: n, Dir: dir, LoggedIn: a.Account.LoggedIn != "" && account.LoggedIn(a, dir)})
	}
	return out
}

// accountEnv is what a conversation of tool on account name adds to the
// environment; ok is false for an account that is not listed.
func (s *Server) accountEnv(tool, name string) (env []string, ok bool) {
	if name == "" || name == account.Main {
		return nil, true
	}
	for _, x := range s.accountsOf(tool) {
		if x.Name == name {
			return account.Env(s.adapters()[tool], s.dirs(), name), true
		}
	}
	return nil, false
}

// histBases are the folders of every account of every tool, main first.
func (s *Server) histBases() []histBase {
	var out []histBase
	for _, t := range deskTools {
		for _, a := range s.accountsOf(t) {
			out = append(out, histBase{tool: t, account: a.Name, dir: a.Dir})
		}
	}
	return out
}
