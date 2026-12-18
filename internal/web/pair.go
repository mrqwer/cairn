package web

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mrqwer/cairn/v4/internal/fsx"
	"github.com/mrqwer/cairn/v4/internal/xdg"
)

// The pairing code: six digits made by `cairn web pair`, good for five
// minutes and five wrong tries, spent by the first right one.
const (
	PairDigits = 6
	PairTTL    = 5 * time.Minute
	PairTries  = 5

	// maxPairBody bounds POST /pair: the only unauthenticated write.
	maxPairBody = 1 << 10
)

// pairFile is the content of <state>/web/pair.json.
type pairFile struct {
	SHA256  string    `json:"sha256"`
	Expires time.Time `json:"expires"`
	Tries   int       `json:"tries"`
}

// PairFile is <State>/web/pair.json, beside the kept token: not in the
// runtime dir, which on macOS follows $TMPDIR and differs between a
// terminal and a launchd job, so the CLI and the service would not meet.
func PairFile(d xdg.Dirs) string { return filepath.Join(d.State, "web", "pair.json") }

func pairHash(code string) string {
	h := sha256.Sum256([]byte(code))
	return hex.EncodeToString(h[:])
}

// NewPairCode is a uniform code of PairDigits digits.
func NewPairCode() (string, error) {
	n, err := rand.Int(rand.Reader, new(big.Int).Exp(big.NewInt(10), big.NewInt(PairDigits), nil))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%0*d", PairDigits, n), nil
}

// WritePair stores the hash of code (never the code) with its expiry,
// atomically, mode 0600, replacing any earlier code.
func WritePair(d xdg.Dirs, code string, now time.Time) error {
	dir := filepath.Dir(PairFile(d))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if fi, err := os.Lstat(dir); err != nil {
		return err
	} else if st, ok := fi.Sys().(*syscall.Stat_t); !fi.IsDir() || !ok || int(st.Uid) != os.Getuid() {
		return fmt.Errorf("cairn web will not keep a pairing code in %s: it must be a directory of yours, not a link", dir)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(pairFile{SHA256: pairHash(code), Expires: now.Add(PairTTL).UTC()})
	if err != nil {
		return err
	}
	return fsx.Root{Dir: "/"}.WriteAtomic(PairFile(d), append(b, '\n'), 0o600)
}

// spendPair checks code against the pair file under the server's pair
// lock: a miss counts a try (the file goes at PairTries), a hit or an
// expiry removes it. It reports whether code was right.
func (s *Server) spendPair(code string) bool {
	s.pairMu.Lock()
	defer s.pairMu.Unlock()
	path := PairFile(s.d.Dirs)
	root := fsx.Root{Dir: "/"}
	b, ok, err := ReadPrivate(path, 4<<10)
	if err != nil || !ok {
		return false
	}
	var f pairFile
	if json.Unmarshal(b, &f) != nil || f.SHA256 == "" || f.SHA256 == s.pairVoid || !s.d.Now().Before(f.Expires) || f.Tries >= PairTries {
		_ = root.Remove(path)
		return false
	}
	if tokenEqual(pairHash(code), f.SHA256) {
		_ = root.Remove(path)
		return true
	}
	if f.Tries++; f.Tries < PairTries {
		nb, err := json.Marshal(f)
		if err == nil && root.WriteAtomic(path, append(nb, '\n'), 0o600) == nil {
			return false
		}
	}
	// The limit is reached, or the count cannot be kept (disk full,
	// read-only): fail closed, the code is void. If even the removal
	// fails, this server refuses that code from memory.
	if root.Remove(path) != nil {
		s.pairVoid = f.SHA256
	}
	return false
}

// pair is POST /pair: a right code answers like ?t= (cookie, 303 to /).
// It needs the same Origin and Sec-Fetch-Site as any write but no CSRF
// field (no session yet), and works on a --read-only server (the session
// stays read-only). Not a word of the code is logged.
func (s *Server) pair(w http.ResponseWriter, r *http.Request) {
	if !s.originOK(r) {
		forbidden(w)
		return
	}
	if sf := r.Header.Values("Sec-Fetch-Site"); len(sf) > 1 || len(sf) == 1 && sf[0] != "same-origin" {
		forbidden(w)
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/x-www-form-urlencoded" {
		forbidden(w)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxPairBody)
	if err := r.ParseForm(); err != nil {
		forbidden(w)
		return
	}
	v := r.PostForm["code"]
	if len(v) != 1 {
		unauthorized(w)
		return
	}
	code := strings.Map(func(c rune) rune {
		if c == ' ' || c == '-' {
			return -1
		}
		return c
	}, v[0])
	if !s.spendPair(code) {
		unauthorized(w)
		return
	}
	s.setCookie(w, r)
	w.Header().Set("Location", "/")
	w.WriteHeader(http.StatusSeeOther)
}
