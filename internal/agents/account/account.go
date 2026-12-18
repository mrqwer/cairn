// Package account keeps several logged-in accounts per AI tool (spec
// accounts §4): an account is a directory passed to the tool in its
// config-dir variable, holding the tool's private login entries and a
// symlink to every other top-level entry of the tool's base dir, so history
// and settings are shared. This package never opens a private file: it
// only checks whether one exists. The one exception is the adapter's
// account.copy (package usage reads a login in-process for the plan
// limits).
package account

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
	agentsdoctor "github.com/mrqwer/cairn/v4/internal/agents/doctor"
	"github.com/mrqwer/cairn/v4/internal/execx"
	"github.com/mrqwer/cairn/v4/internal/keychain"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// Main is the account that is the tool's base dir itself.
const Main = "main"

// Auto is not an account: --account auto picks the logged-in account with
// the most headroom (spec v3 §8.6), so no account may take the name.
const Auto = "auto"

var nameRe = regexp.MustCompile(`^[a-z0-9-]+$`)

// ValidName reports whether n is an account name ([a-z0-9-]+; main
// included).
func ValidName(n string) bool { return nameRe.MatchString(n) }

// Root is the directory holding every account.
func Root(dirs xdg.Dirs) string { return filepath.Join(dirs.Data, "accounts") }

// Dir is the directory of account name of tool (not main).
func Dir(dirs xdg.Dirs, tool, name string) string { return filepath.Join(Root(dirs), tool, name) }

// RegistryDir holds only the registry: it is the directory cairn undo may
// write for accounts (never the account directories, which hold links).
func RegistryDir(dirs xdg.Dirs) string { return filepath.Join(dirs.Config, "accounts") }

// RegistryPath is the file listing the accounts; its changes are recorded
// in cairn history, so adding and removing an account is undoable.
func RegistryPath(dirs xdg.Dirs) string { return filepath.Join(RegistryDir(dirs), "accounts.json") }

// Base is the tool's base dir ("~/" expanded with home).
func Base(a adapter.Adapter, home string) string {
	if strings.HasPrefix(a.Account.Base, "~/") {
		return filepath.Join(home, a.Account.Base[2:])
	}
	return a.Account.Base
}

// Path is the directory the tool uses on account name: the base dir for
// main.
func Path(a adapter.Adapter, dirs xdg.Dirs, name string) string {
	if name == "" || name == Main {
		return Base(a, dirs.Home)
	}
	return Dir(dirs, a.Name, name)
}

// Env is the environment a launch on account name adds: nothing for main
// (the tool uses its base dir), else the config-dir variable.
func Env(a adapter.Adapter, dirs xdg.Dirs, name string) []string {
	if name == "" || name == Main {
		return nil
	}
	return []string{a.Account.Env + "=" + Dir(dirs, a.Name, name)}
}

// Registry maps a tool to its account names (sorted; main is implicit).
type Registry map[string][]string

// DecodeRegistry parses the registry file (nil or empty is no accounts).
func DecodeRegistry(b []byte) (Registry, error) {
	r := Registry{}
	if len(strings.TrimSpace(string(b))) == 0 {
		return r, nil
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	// A hand-edited name that is not an account name (a path) is ignored.
	for tool, names := range r {
		var ok []string
		for _, n := range names {
			if ValidName(n) && n != Main {
				ok = append(ok, n)
			}
		}
		r[tool] = ok
	}
	return r, nil
}

// Encode renders the registry file.
func (r Registry) Encode() []byte {
	b, _ := json.MarshalIndent(r, "", "  ") // a map of string lists cannot fail
	return append(b, '\n')
}

// Has reports whether tool has account name (main always).
func (r Registry) Has(tool, name string) bool {
	return name == Main || name == "" || containsName(r[tool], name)
}

func containsName(l []string, n string) bool {
	for _, x := range l {
		if x == n {
			return true
		}
	}
	return false
}

// Add returns r with tool's account name (once).
func (r Registry) Add(tool, name string) Registry {
	if !containsName(r[tool], name) {
		r[tool] = append(r[tool], name)
		sort.Strings(r[tool])
	}
	return r
}

// Remove returns r without tool's account name.
func (r Registry) Remove(tool, name string) Registry {
	var out []string
	for _, x := range r[tool] {
		if x != name {
			out = append(out, x)
		}
	}
	if len(out) == 0 {
		delete(r, tool)
	} else {
		r[tool] = out
	}
	return r
}

// Refresh makes dir (0700) and links every top-level entry of the base
// dir that is not private and has no entry in dir yet. An existing entry
// is never replaced; a missing base dir links nothing.
func Refresh(a adapter.Adapter, home, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	base := Base(a, home)
	for _, d := range a.Account.SharedDirs {
		if _, err := os.Lstat(filepath.Join(base, d)); errors.Is(err, fs.ErrNotExist) {
			if err := os.MkdirAll(filepath.Join(base, d), 0o700); err != nil {
				return err
			}
		}
	}
	names, err := sharedNames(a, base)
	if err != nil {
		return err
	}
	for _, n := range names {
		link := filepath.Join(dir, n)
		if _, err := os.Lstat(link); err == nil || !errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := os.Symlink(filepath.Join(base, n), link); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return nil
}

// sharedNames are the non-private top-level names of base (none when it
// is missing). Only the directory is read, never an entry.
func sharedNames(a adapter.Adapter, base string) ([]string, error) {
	ents, err := os.ReadDir(base)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		if !a.Account.IsPrivate(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// maxCopy bounds the copied file.
const maxCopy = 64 << 20

// Seed writes the adapter's account.copy into dir: the source (a regular
// file, never followed through a link) with only its keep_keys, 0600.
// An existing target is kept; a missing source copies nothing. This is the
// only file cairn reads on behalf of an account.
func Seed(a adapter.Adapter, home, dir string) error {
	cp := a.Account.Copy
	if cp.From == "" {
		return nil
	}
	to := filepath.Join(dir, cp.To)
	if _, err := os.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	from := cp.From
	if strings.HasPrefix(from, "~/") {
		from = filepath.Join(home, from[2:])
	}
	f, err := os.OpenFile(from, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", from)
	}
	var m map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(f, maxCopy)).Decode(&m); err != nil {
		return fmt.Errorf("%s: %w", from, err)
	}
	kept := map[string]json.RawMessage{}
	for _, k := range cp.KeepKeys {
		if v, ok := m[k]; ok {
			kept[k] = v
		}
	}
	m = kept
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := out.Write(append(b, '\n')); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// LoggedIn reports whether the login file exists in dir (never opened).
func LoggedIn(a adapter.Adapter, dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, a.Account.LoggedIn))
	if err != nil && goos == "darwin" && a.Name == "claude" {
		// Claude Code on macOS keeps the login in the Keychain: the plain
		// service for the base dir, else the one of CLAUDE_CONFIG_DIR=dir.
		home, _ := os.UserHomeDir()
		configDir := dir
		if dir == Base(a, home) {
			configDir = ""
		}
		return keychain.Has(context.Background(), execx.OSRunner{}, keychain.ClaudeService(configDir))
	}
	return err == nil
}

// goos is the system LoggedIn assumes (tests replace it).
var goos = runtime.GOOS

// SetGOOSForTest makes LoggedIn assume system g; only _test.go files may
// call it. It returns a restore func.
func SetGOOSForTest(g string) (restore func()) {
	old := goos
	goos = g
	return func() { goos = old }
}

// Remove deletes account dir dir, which must be a real directory below the
// accounts root: links in it are unlinked, never followed, and private
// entries are deleted. Any other real entry (a shared name the tool
// replaced with its own file, or one it made itself) may hold the user's
// history or settings: then nothing is removed and the error lists them.
func Remove(a adapter.Adapter, dirs xdg.Dirs, dir string) error {
	rel, err := filepath.Rel(Root(dirs), dir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || strings.Count(rel, string(filepath.Separator)) != 1 {
		return fmt.Errorf("%s is not an account directory", dir)
	}
	fi, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a directory (a link is never followed)", dir)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if left := ownEntries(a, ents); len(left) > 0 {
		return &KeptError{Dir: dir, Entries: left}
	}
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		if e.Type()&fs.ModeSymlink != 0 {
			err = os.Remove(p) // the link itself
		} else {
			err = os.RemoveAll(p) // a private entry; links below it are not followed
		}
		if err != nil {
			return err
		}
	}
	return os.Remove(dir)
}

// KeptError is a removal refused because the account holds real entries
// that are neither links nor private.
type KeptError struct {
	Dir     string
	Entries []string
}

func (e *KeptError) Error() string {
	return fmt.Sprintf("%s holds entries that are not shared and may be your history or settings: %s; move them out (into the tool's own directory if they belong there) and remove the account again",
		e.Dir, strings.Join(e.Entries, ", "))
}

// ownEntries are the real (not link) entries of an account dir that are
// not private.
func ownEntries(a adapter.Adapter, ents []fs.DirEntry) []string {
	var out []string
	for _, e := range ents {
		if e.Type()&fs.ModeSymlink == 0 && !a.Account.IsPrivate(e.Name()) {
			out = append(out, e.Name())
		}
	}
	return out
}

// Check is the doctor of account name in dir (findings of tool
// "<tool>/<name>"): the directory exists, the
// tool is logged in, every shared base entry is linked, no link points
// outside the base dir, and no private entry is a link.
func Check(a adapter.Adapter, home, name, dir string) []agentsdoctor.Finding {
	f := func(check, level, detail string) agentsdoctor.Finding {
		return agentsdoctor.Finding{Tool: a.Name + "/" + name, Check: check, Level: level, Detail: detail}
	}
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() {
		return []agentsdoctor.Finding{f("account-dir", agentsdoctor.LevelWarn,
			dir+" is missing; it is made on the next launch (then log in: cairn account login "+a.Name+" "+name+")")}
	}
	out := []agentsdoctor.Finding{f("account-dir", agentsdoctor.LevelOK, dir)}
	if LoggedIn(a, dir) {
		out = append(out, f("account-login", agentsdoctor.LevelOK, "logged in"))
	} else {
		out = append(out, f("account-login", agentsdoctor.LevelWarn, "not logged in: cairn account login "+a.Name+" "+name))
	}
	base := Base(a, home)
	names, err := sharedNames(a, base)
	if err != nil {
		return append(out, f("account-links", agentsdoctor.LevelWarn, err.Error()))
	}
	var missing []string
	for _, n := range names {
		if _, err := os.Lstat(filepath.Join(dir, n)); err != nil {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		out = append(out, f("account-links", agentsdoctor.LevelWarn, "not linked: "+strings.Join(missing, ", ")+
			" (cairn account ls links them; so does the next launch)"))
	} else {
		out = append(out, f("account-links", agentsdoctor.LevelOK, fmt.Sprintf("%d entries of %s linked", len(names), base)))
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return append(out, f("account-outside", agentsdoctor.LevelWarn, err.Error()))
	}
	var outside, privLinks []string
	for _, e := range ents {
		if e.Type()&fs.ModeSymlink == 0 {
			continue
		}
		if a.Account.IsPrivate(e.Name()) {
			privLinks = append(privLinks, e.Name())
			continue
		}
		t, err := os.Readlink(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		if !filepath.IsAbs(t) {
			t = filepath.Join(dir, t)
		}
		if r, err := filepath.Rel(base, filepath.Clean(t)); err != nil || r == "." || r == ".." || strings.HasPrefix(r, "../") {
			outside = append(outside, e.Name()+" -> "+t)
		}
	}
	if own := ownEntries(a, ents); len(own) > 0 {
		out = append(out, f("account-shadow", agentsdoctor.LevelWarn, "real entries, not links into "+base+" (not shared; accounts rm refuses while they are there): "+strings.Join(own, ", ")))
	}
	if len(outside) > 0 {
		out = append(out, f("account-outside", agentsdoctor.LevelWarn, "links outside "+base+": "+strings.Join(outside, ", ")))
	}
	if len(privLinks) > 0 {
		out = append(out, f("account-private", agentsdoctor.LevelWarn, "private entries are links (the login may be shared): "+strings.Join(privLinks, ", ")))
	}
	return out
}
