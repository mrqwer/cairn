// Package drafts keeps agent-drafted handoffs and replies on the owner's machine until the
// owner sends them. Nothing reaches the hub without that send. Files: <dir>/drafts/<id>.json,
// 0600 in a 0700 directory, written atomically; <id>.sending while a send is in flight.
//
// A draft holds only what an agent may draft: a new handoff, or a message with op open,
// answer, resolve, revise or note. Save and Send both check that (the file may have been
// edited in between), and Send posts only drafts whose author is the sending member.
package drafts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
)

// Draft is either a new handoff (New set, HandoffID empty) or a message to an existing
// handoff (HandoffID and Msg set).
type Draft struct {
	ID        string             `json:"id"`
	Author    string             `json:"author"` // the member whose agent drafted it
	HandoffID string             `json:"handoff_id,omitempty"`
	New       *client.NewHandoff `json:"new,omitempty"`
	Msg       *handoff.Message   `json:"msg,omitempty"`
	Created   time.Time          `json:"created"`
	Note      string             `json:"note,omitempty"` // why it is a draft / what the agent wants the owner to check

	// Set by Get and List, never stored: Hash identifies the content the person read (send
	// it back to Send), Sending marks a send in flight (or one a crash interrupted).
	Hash    string `json:"hash,omitempty"`
	Sending bool   `json:"sending,omitempty"`
}

// Errors of Get, Send and Delete.
var (
	ErrNotFound = errors.New("no such draft")
	// ErrSending: the draft is being sent (a second click) or was just sent.
	ErrSending = errors.New("this draft is already being sent")
	// ErrChanged: the file changed after the person read it.
	ErrChanged = errors.New("the draft changed since you read it; re-read it before sending")
	// ErrRefused: the draft holds something an agent may not draft, or another member's draft.
	ErrRefused = errors.New("draft refused")
)

// AgentOps are the message ops a draft may hold: what an agent may draft.
var AgentOps = map[string]bool{"open": true, "answer": true, "resolve": true, "revise": true, "note": true}

// Store is the drafts directory of one program state. One Store per directory per process
// (New returns the same one), so its lock covers every path of the app.
type Store struct {
	dir  string
	mu   sync.Mutex
	sent map[string]bool // ids this process sent: a later send of one is ErrSending
}

var (
	storesMu sync.Mutex
	stores   = map[string]*Store{}
)

// New returns the store keeping drafts in <dir>/drafts; the same *Store for the same dir.
func New(dir string) *Store {
	d := filepath.Join(dir, "drafts")
	if abs, err := filepath.Abs(d); err == nil {
		d = abs
	}
	storesMu.Lock()
	defer storesMu.Unlock()
	if s := stores[d]; s != nil {
		return s
	}
	s := &Store{dir: d, sent: map[string]bool{}}
	stores[d] = s
	return s
}

// ForState is the store of a program state dir: <state>/hub/drafts (next to the hub token).
func ForState(state string) *Store { return New(filepath.Join(state, "hub")) }

// validID accepts what Save generates (and nothing that could leave the directory).
func validID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	return strings.Trim(id, "abcdefghijklmnopqrstuvwxyz0123456789-") == ""
}

func (s *Store) path(id, ext string) (string, error) {
	if !validID(id) {
		return "", fmt.Errorf("%w: %q", ErrNotFound, id)
	}
	return filepath.Join(s.dir, id+ext), nil
}

// Check is what a draft may hold (see the package doc).
func Check(d Draft) error {
	switch {
	case d.New != nil && d.Msg == nil && d.HandoffID == "":
	case d.New == nil && d.Msg != nil && d.HandoffID != "":
		if !AgentOps[d.Msg.Op] {
			return fmt.Errorf("%w: op %q is a person's (a draft holds open, answer, resolve, revise or note)", ErrRefused, d.Msg.Op)
		}
		if d.Msg.By.Member != "" && d.Msg.By.Member != d.Author {
			return fmt.Errorf("%w: the message names %q, the draft's author is %q", ErrRefused, d.Msg.By.Member, d.Author)
		}
	default:
		return errors.New("a draft is either a new handoff or a message to one handoff")
	}
	if d.Author == "" {
		return fmt.Errorf("%w: no author", ErrRefused)
	}
	return nil
}

// Save stores d, giving it an id (and Created) when it has none; it returns the stored draft.
func (s *Store) Save(d Draft) (Draft, error) {
	d.Hash, d.Sending = "", false
	if err := Check(d); err != nil {
		return d, err
	}
	if d.ID == "" {
		b := make([]byte, 6)
		_, _ = rand.Read(b)
		d.ID = "d-" + hex.EncodeToString(b)
	}
	if d.Created.IsZero() {
		d.Created = time.Now().UTC()
	}
	p, err := s.path(d.ID, ".json")
	if err != nil {
		return d, err
	}
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return d, err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return d, err
	}
	if err := writeAtomic(p, b); err != nil {
		return d, err
	}
	d.Hash = hash(b)
	return d, nil
}

func hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:12])
}

func writeAtomic(p string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(p), ".draft.tmp*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(b)
	if err == nil {
		err = tmp.Chmod(0o600)
	}
	if err == nil {
		err = tmp.Sync()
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

func read(p, id string) (Draft, error) {
	var d Draft
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return d, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if err != nil {
		return d, err
	}
	if err := json.Unmarshal(b, &d); err != nil {
		return d, fmt.Errorf("draft %s: %w", id, err)
	}
	d.ID, d.Hash, d.Sending = id, hash(b), false
	return d, nil
}

// Get reads one draft (also one being sent: Sending set).
func (s *Store) Get(id string) (Draft, error) {
	p, err := s.path(id, ".json")
	if err != nil {
		return Draft{}, err
	}
	d, err := read(p, id)
	if errors.Is(err, ErrNotFound) {
		if d, err2 := read(strings.TrimSuffix(p, ".json")+".sending", id); err2 == nil {
			d.Sending = true
			return d, nil
		}
	}
	return d, err
}

// List returns all drafts, oldest first, those being sent included. Unreadable files are
// skipped.
func (s *Store) List() ([]Draft, error) {
	ents, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return []Draft{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Draft{}
	for _, e := range ents {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok {
			id, ok = strings.CutSuffix(e.Name(), ".sending")
		}
		if !ok || e.IsDir() || !validID(id) {
			continue
		}
		if d, err := read(filepath.Join(s.dir, e.Name()), id); err == nil {
			d.Sending = strings.HasSuffix(e.Name(), ".sending")
			out = append(out, d)
		}
	}
	slices.SortFunc(out, func(a, b Draft) int {
		if c := a.Created.Compare(b.Created); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

// Delete removes a draft (also one a crash left "sending").
func (s *Store) Delete(id string) error {
	p, err := s.path(id, ".json")
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err = os.Remove(p)
	if errors.Is(err, fs.ErrNotExist) {
		err = os.Remove(strings.TrimSuffix(p, ".json") + ".sending")
	}
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return err
}

// StaleSending is how old a ".sending" file must be before a send may take it over (a send
// cut off by a crash). Longer than any hub request.
var StaleSending = 5 * time.Minute

// SendOptions: who sends (the person's member name; the draft's author must match), the mode
// a new handoff gets when the draft names none, and the Hash of the draft as the person read
// it ("" = no check, e.g. the command line, which reads the file itself).
type SendOptions struct {
	Member string
	Mode   handoff.Mode
	Hash   string
}

// Send posts draft id with c (the owner's person token) and deletes it once the hub took it.
// The draft is read and checked again here, then marked "sending" under the store's lock (a
// file rename, so it holds across processes too): a second send meanwhile, or after it went,
// is ErrSending. On a hub error the draft is restored, so nothing is lost.
func (s *Store) Send(ctx context.Context, c *client.Client, id string, o SendOptions) (client.View, error) {
	d, sending, err := s.claim(id, o)
	if err != nil {
		return client.View{}, err
	}
	var v client.View
	if d.New != nil {
		nh := *d.New
		if nh.Mode == "" {
			nh.Mode = o.Mode
		}
		v, err = c.Create(ctx, nh)
	} else {
		m := *d.Msg
		m.By, m.Seq, m.At, m.Rev = handoff.Actor{}, 0, time.Time{}, 0 // the hub sets these
		v, err = c.Post(ctx, d.HandoffID, m)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		if rerr := os.Rename(sending, strings.TrimSuffix(sending, ".sending")+".json"); rerr != nil {
			return v, fmt.Errorf("%w (and the draft stays marked sending: %v)", err, rerr)
		}
		return v, err
	}
	s.sent[id] = true
	if err := os.Remove(sending); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return v, fmt.Errorf("sent, but the draft was not removed: %w", err)
	}
	return v, nil
}

// claim marks draft id sending and returns its checked content and the .sending path.
func (s *Store) claim(id string, o SendOptions) (Draft, string, error) {
	p, err := s.path(id, ".json")
	if err != nil {
		return Draft{}, "", err
	}
	sending := strings.TrimSuffix(p, ".json") + ".sending"
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Rename(p, sending); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return Draft{}, "", err
		}
		fi, serr := os.Stat(sending)
		switch {
		case serr == nil && time.Since(fi.ModTime()) > StaleSending:
			now := time.Now()
			_ = os.Chtimes(sending, now, now) // take over a send a crash cut off
		case serr == nil, s.sent[id]:
			return Draft{}, "", fmt.Errorf("%w: %s", ErrSending, id)
		default:
			return Draft{}, "", fmt.Errorf("%w: %s", ErrNotFound, id)
		}
	} else {
		// The rename keeps the draft's write time; stamp the claim, so only a send that
		// really stopped (a crash) ever looks stale to a concurrent one.
		now := time.Now()
		if err := os.Chtimes(sending, now, now); err != nil {
			_ = os.Rename(sending, p)
			return Draft{}, "", err
		}
	}
	d, err := read(sending, id)
	if err == nil && o.Hash != "" && o.Hash != d.Hash {
		err = ErrChanged
	}
	if err == nil {
		err = Check(d)
	}
	if err == nil && d.Author != o.Member {
		err = fmt.Errorf("%w: drafted for %q, you are %q", ErrRefused, d.Author, o.Member)
	}
	if err != nil {
		_ = os.Rename(sending, p)
		return Draft{}, "", err
	}
	return d, sending, nil
}
