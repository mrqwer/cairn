package desk

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

// Account is one config folder of a tool (its login, settings and
// conversations). Dir identifies it; Name is only a label.
type Account struct {
	Tool string `json:"tool"`
	Name string `json:"name"`
	Dir  string `json:"dir"`
}

// toolHome is where a tool keeps its config: the variable that moves it and
// the folder under the home directory it uses without that variable.
type toolHome struct{ env, base string }

var toolHomes = map[string]toolHome{
	"claude": {"CLAUDE_CONFIG_DIR", ".claude"},
	"codex":  {"CODEX_HOME", ".codex"},
}

const maxAccountName = 40

// accountInfo is an account as the page lists it. Builtin ones (the tool's
// own folder, the one from cairn-desk's environment) are not stored.
type accountInfo struct {
	Account
	Default bool `json:"default"`
	Builtin bool `json:"builtin"`
	Enabled bool `json:"enabled"`
}

func (s *Server) getenv(k string) string {
	if s.o.Getenv == nil {
		return ""
	}
	return s.o.Getenv(k)
}

// envHome is the tool's folder set in cairn-desk's own environment, or "".
func (s *Server) envHome(tool string) string {
	if d := s.getenv(toolHomes[tool].env); filepath.IsAbs(d) {
		return filepath.Clean(d)
	}
	return ""
}

// mainHome is the folder the tool uses with no variable set, or "".
func (s *Server) mainHome(tool string) string {
	if s.hist.home == "" {
		return ""
	}
	return filepath.Join(s.hist.home, toolHomes[tool].base)
}

// accounts lists the tool's accounts, switched off ones too, in a fixed order:
// the tool's own folder, the one from the environment, then the added ones.
// The default is the folder the person chose, else the one from the
// environment, else the tool's own, else the first: whichever is switched on.
func (s *Server) accounts(tool string) []accountInfo {
	var out []accountInfo
	for _, a := range s.store.accounts() {
		if a.Tool == tool {
			out = append(out, accountInfo{Account: a})
		}
	}
	builtin := func(name, dir string) {
		if dir != "" && !slices.ContainsFunc(out, func(a accountInfo) bool { return samePath(a.Dir, dir) }) {
			out = append([]accountInfo{{Account: Account{Tool: tool, Name: name, Dir: dir}, Builtin: true}}, out...)
		}
	}
	env, own := s.envHome(tool), s.mainHome(tool)
	if !samePath(env, own) {
		builtin(accountName(env), env)
	}
	builtin("main", own)
	off := s.store.accountsOff()
	for i := range out {
		out[i].Enabled = !slices.ContainsFunc(off, out[i].same)
	}
	def := -1
	for _, dir := range []string{s.store.accountDefault(tool), env, own} {
		if def < 0 && dir != "" {
			def = slices.IndexFunc(out, func(a accountInfo) bool { return a.Enabled && samePath(a.Dir, dir) })
		}
	}
	if def < 0 {
		def = slices.IndexFunc(out, func(a accountInfo) bool { return a.Enabled })
	}
	if def >= 0 {
		out[def].Default = true
	}
	return out
}

// enabledAccounts are the accounts switched on, the default first.
func (s *Server) enabledAccounts(tool string) []accountInfo {
	on := slices.DeleteFunc(s.accounts(tool), func(a accountInfo) bool { return !a.Enabled })
	if i := slices.IndexFunc(on, func(a accountInfo) bool { return a.Default }); i > 0 {
		a := on[i]
		on = slices.Insert(slices.Delete(on, i, i+1), 0, a)
	}
	return on
}

func (a Account) same(b Account) bool { return a.Tool == b.Tool && samePath(a.Dir, b.Dir) }

func accountName(dir string) string {
	n := strings.TrimLeft(filepath.Base(dir), ".")
	if r := []rune(n); len(r) > maxAccountName {
		n = string(r[:maxAccountName])
	}
	return n
}

// resolveAccount is the folder a conversation runs with: account when given
// (a listed one), else the one holding the resumed conversation, else the
// default.
func (s *Server) resolveAccount(tool, account, resume, project string) (string, error) {
	as := s.accounts(tool)
	if account != "" {
		for _, a := range as {
			if samePath(a.Dir, account) {
				if !a.Enabled {
					return "", fmt.Errorf("the %s account %q is switched off in Settings", tool, a.Name)
				}
				return a.Dir, nil
			}
		}
		return "", fmt.Errorf("%s is not a listed %s folder; add it in Settings", account, tool)
	}
	on := s.enabledAccounts(tool)
	if resume != "" {
		for _, a := range on {
			if findConversation(tool, a.Dir, resume, project) != "" {
				return a.Dir, nil
			}
		}
	}
	switch {
	case len(as) == 0:
		return "", nil
	case len(on) == 0:
		return "", fmt.Errorf("every %s account is switched off; switch one on in Settings", tool)
	}
	return on[0].Dir, nil
}

// accountEnv is what to set and unset in a child's environment so the tool
// uses dir. The tool's own folder means no variable: claude keeps
// .claude.json elsewhere when it is set, even to ~/.claude.
func (s *Server) accountEnv(tool, dir string) (set, unset []string) {
	k := toolHomes[tool].env
	switch {
	case dir == "" || samePath(s.envHome(tool), dir):
		return nil, nil
	case samePath(s.mainHome(tool), dir):
		return nil, []string{k}
	}
	return []string{k + "=" + dir}, nil
}

// addAccount stores a config folder; "~" is the home directory.
func (s *Server) addAccount(in Account) (Account, error) {
	if _, ok := toolHomes[in.Tool]; !ok {
		return Account{}, fmt.Errorf("unknown tool %q (claude or codex)", in.Tool)
	}
	dir := strings.TrimSpace(in.Dir)
	if home := s.hist.home; home != "" && (dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`)) {
		dir = filepath.Join(home, dir[1:])
	}
	if !filepath.IsAbs(dir) {
		return Account{}, errors.New("folder must be an absolute path (or start with ~)")
	}
	dir = filepath.Clean(dir)
	fi, err := os.Stat(dir)
	if err != nil {
		return Account{}, fmt.Errorf("cannot open %s: %w", dir, err)
	}
	if !fi.IsDir() {
		return Account{}, fmt.Errorf("%s is not a folder", dir)
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = accountName(dir)
	}
	if utf8.RuneCountInString(name) > maxAccountName {
		return Account{}, fmt.Errorf("name: at most %d characters", maxAccountName)
	}
	if samePath(s.mainHome(in.Tool), dir) {
		return Account{}, errAccountExists
	}
	if strings.EqualFold(name, "main") {
		return Account{}, errAccountName
	}
	a := Account{Tool: in.Tool, Name: name, Dir: dir}
	return a, s.store.addAccount(a)
}

func (s *Server) listAccounts(w http.ResponseWriter, _ *http.Request) {
	out := []accountInfo{}
	for _, t := range []string{"claude", "codex"} {
		out = append(out, s.accounts(t)...)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) postAccount(w http.ResponseWriter, r *http.Request) {
	var in Account
	if !readJSON(w, r, &in) {
		return
	}
	a, err := s.addAccount(in)
	switch {
	case errors.Is(err, errAccountExists), errors.Is(err, errAccountName):
		fail(w, http.StatusConflict, err)
	case err != nil:
		fail(w, http.StatusBadRequest, err)
	default:
		writeJSON(w, http.StatusCreated, a)
	}
}

func (s *Server) removeAccount(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Tool string `json:"tool"`
		Dir  string `json:"dir"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := s.store.removeAccount(in.Tool, in.Dir); errors.Is(err, errNotFound) {
		fail(w, http.StatusNotFound, errors.New("no such account"))
		return
	} else if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) enableAccount(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Tool    string `json:"tool"`
		Dir     string `json:"dir"`
		Enabled bool   `json:"enabled"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	a := Account{Tool: in.Tool, Dir: in.Dir}
	if !slices.ContainsFunc(s.accounts(in.Tool), func(x accountInfo) bool { return x.same(a) }) {
		fail(w, http.StatusNotFound, errors.New("no such account"))
		return
	}
	if err := s.store.enableAccount(a, in.Enabled); err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) defaultAccount(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Tool string `json:"tool"`
		Dir  string `json:"dir"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	as := s.accounts(in.Tool)
	i := slices.IndexFunc(as, func(a accountInfo) bool { return samePath(a.Dir, in.Dir) })
	if i < 0 {
		fail(w, http.StatusNotFound, errors.New("no such account"))
		return
	}
	if !as[i].Enabled {
		fail(w, http.StatusConflict, errors.New("switch this account on first"))
		return
	}
	if err := s.store.setAccountDefault(in.Tool, as[i].Dir); err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var (
	errAccountExists = errors.New("this folder is already listed")
	errAccountName   = errors.New("this name is already used for this tool")
)

func (s *store) accounts() []Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.d.Accounts)
}

func (s *store) addAccount(a Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.d.Accounts {
		if x.Tool != a.Tool {
			continue
		}
		if samePath(x.Dir, a.Dir) {
			return errAccountExists
		}
		if strings.EqualFold(x.Name, a.Name) {
			return errAccountName
		}
	}
	return s.setAccountsLocked(append(slices.Clone(s.d.Accounts), a), s.offWithoutLocked(a))
}

func (s *store) removeAccount(tool, dir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.d.Accounts, func(a Account) bool { return a.Tool == tool && samePath(a.Dir, dir) })
	if i < 0 {
		return errNotFound
	}
	return s.setAccountsLocked(slices.Delete(slices.Clone(s.d.Accounts), i, i+1), s.d.AccountsOff)
}

func (s *store) accountsOff() []Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.d.AccountsOff)
}

func (s *store) accountDefault(tool string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.AccountDefault[tool]
}

func (s *store) setAccountDefault(tool, dir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.d.AccountDefault
	m := map[string]string{}
	maps.Copy(m, old)
	m[tool] = dir
	s.d.AccountDefault = m
	if err := s.saveLocked(); err != nil {
		s.d.AccountDefault = old
		return err
	}
	return nil
}

func (s *store) offWithoutLocked(a Account) []Account {
	return slices.DeleteFunc(slices.Clone(s.d.AccountsOff), a.same)
}

func (s *store) enableAccount(a Account, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	off := s.offWithoutLocked(a)
	if !on {
		off = append(off, Account{Tool: a.Tool, Dir: a.Dir})
	}
	return s.setAccountsLocked(s.d.Accounts, off)
}

func (s *store) setAccountsLocked(as, off []Account) error {
	oldAs, oldOff := s.d.Accounts, s.d.AccountsOff
	s.d.Accounts, s.d.AccountsOff = as, off
	if err := s.saveLocked(); err != nil {
		s.d.Accounts, s.d.AccountsOff = oldAs, oldOff
		return err
	}
	return nil
}
