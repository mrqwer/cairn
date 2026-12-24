package hub

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// BuiltinRoles are always valid recipients; invite accepts custom roles too.
var BuiltinRoles = []string{"backend", "frontend", "qa", "other"}

const (
	inviteTTL  = 24 * time.Hour
	joinTries  = 5 // per IP per minute
	codeLength = 10
)

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func sameHash(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// newToken is a random 256-bit bearer token.
func newToken(kind string) string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails (crypto/rand panics instead)
	return "cairn_" + kind + "_" + base64.RawURLEncoding.EncodeToString(b)
}

// newCode is a one-time join code: 10 base32 characters, shown as XXXXX-XXXXX.
func newCode() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return base32.StdEncoding.EncodeToString(b)[:codeLength]
}

// normCode accepts the code as typed: any case, dashes and spaces ignored.
func normCode(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToUpper(strings.TrimSpace(s)))
}

// rolesInUse are the builtin roles plus every role a member or pending invite has.
func (m members) rolesInUse() []string {
	out := slices.Clone(BuiltinRoles)
	for _, r := range m.Members {
		out = append(out, r.Role)
	}
	for _, r := range m.Invites {
		out = append(out, r.Role)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// CheckData refuses a dir that holds no hub (a typo in --data must not start a new, empty
// hub): one that hub serve has run on has hub.lock.
func CheckData(dir string) error {
	if _, err := os.Stat(filepath.Join(dir, hubLock)); err != nil {
		if _, merr := os.Stat(filepath.Join(dir, membersFile)); merr == nil {
			return nil
		}
		return fmt.Errorf("no hub data in %s (start one with hub serve --data %s)", dir, dir)
	}
	return nil
}

// Invite adds a pending invite for name with role to the hub data at dir and returns the
// one-time join code (valid 24 h). Run on the hub machine. A new invite for the same name
// replaces the earlier one.
func Invite(dir, name, role string, now time.Time) (string, error) {
	if !nameRE.MatchString(name) {
		return "", fmt.Errorf("member name %q: use 1-32 lowercase letters, digits, '.', '_' or '-'", name)
	}
	if role == "" {
		role = "other"
	}
	if !nameRE.MatchString(role) {
		return "", fmt.Errorf("role %q: use 1-32 lowercase letters, digits, '.', '_' or '-'", role)
	}
	code := newCode()
	err := updateMembers(dir, func(m *members) error {
		if slices.Contains(m.rolesInUse(), name) {
			return fmt.Errorf("%q is a role name; a member needs a name of its own (a handoff to %q goes to the role)", name, name)
		}
		if m.find(name) >= 0 {
			return fmt.Errorf("%s is already a member; to give them new tokens run hub remove %s first", name, name)
		}
		for _, r := range m.Members {
			if r.Name == role {
				return fmt.Errorf("role %q is the name of member %s; pick another role name", role, role)
			}
		}
		for _, r := range m.Invites {
			if r.Name == role {
				return fmt.Errorf("role %q is the name of invited member %s; pick another role name", role, role)
			}
		}
		m.Invites = slices.DeleteFunc(m.Invites, func(r inviteRec) bool { return r.Name == name || now.After(r.Expires) })
		m.Invites = append(m.Invites, inviteRec{CodeHash: hash(code), Name: name, Role: role, Expires: now.Add(inviteTTL)})
		return nil
	})
	if err != nil {
		return "", err
	}
	return code[:5] + "-" + code[5:], nil
}

// Remove deletes a member (their tokens stop working at once) or a pending invite.
// Their handoffs stay.
func Remove(dir, name string) error {
	return updateMembers(dir, func(m *members) error {
		n, k := len(m.Members), len(m.Invites)
		m.Members = slices.DeleteFunc(m.Members, func(r memberRec) bool { return r.Name == name })
		m.Invites = slices.DeleteFunc(m.Invites, func(r inviteRec) bool { return r.Name == name })
		if n == len(m.Members) && k == len(m.Invites) {
			return fmt.Errorf("no member or invite %q", name)
		}
		return nil
	})
}

var (
	errBadCode     = errors.New("unknown or already used join code")
	errExpiredCode = errors.New("join code expired (codes are valid 24 h); ask for a new invite")
)

type joined struct {
	Member      string `json:"member"`
	Role        string `json:"role"`
	PersonToken string `json:"person_token"`
	AgentToken  string `json:"agent_token"`
}

// join redeems code: the invite is consumed and the member gets two fresh tokens.
func join(dir, code string, now time.Time) (joined, error) {
	h := hash(normCode(code))
	var out joined
	err := updateMembers(dir, func(m *members) error {
		i := slices.IndexFunc(m.Invites, func(r inviteRec) bool { return sameHash(r.CodeHash, h) })
		if i < 0 {
			return errBadCode
		}
		inv := m.Invites[i]
		m.Invites = slices.Delete(m.Invites, i, i+1)
		if now.After(inv.Expires) {
			return errExpiredCode
		}
		if m.find(inv.Name) >= 0 {
			return errBadCode
		}
		out = joined{Member: inv.Name, Role: inv.Role, PersonToken: newToken("p"), AgentToken: newToken("a")}
		m.Members = append(m.Members, memberRec{Name: inv.Name, Role: inv.Role,
			PersonHash: hash(out.PersonToken), AgentHash: hash(out.AgentToken), Joined: now})
		return nil
	})
	if errors.Is(err, errExpiredCode) {
		// The expired invite must still be dropped: write without it.
		_ = updateMembers(dir, func(m *members) error {
			m.Invites = slices.DeleteFunc(m.Invites, func(r inviteRec) bool { return sameHash(r.CodeHash, h) })
			return nil
		})
	}
	return out, err
}

// who is the authenticated caller.
type who struct {
	Member, Role string
	Agent        bool
}

// authenticate finds the member a bearer token belongs to.
func authenticate(m members, token string) (who, bool) {
	if token == "" {
		return who{}, false
	}
	h := hash(token)
	for _, r := range m.Members {
		if sameHash(r.PersonHash, h) {
			return who{Member: r.Name, Role: r.Role}, true
		}
		if sameHash(r.AgentHash, h) {
			return who{Member: r.Name, Role: r.Role, Agent: true}, true
		}
	}
	return who{}, false
}
