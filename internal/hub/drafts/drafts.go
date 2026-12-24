// Package drafts keeps agent-drafted handoffs and replies on the owner's machine until the
// owner sends them. Nothing reaches the hub without that send. Files: <dir>/drafts/<id>.json,
// 0600 in a 0700 directory, written atomically.
package drafts

import (
	"context"
	"crypto/rand"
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
	HandoffID string             `json:"handoff_id,omitempty"`
	New       *client.NewHandoff `json:"new,omitempty"`
	Msg       *handoff.Message   `json:"msg,omitempty"`
	Created   time.Time          `json:"created"`
	Note      string             `json:"note,omitempty"` // why it is a draft / what the agent wants the owner to check
}

// ErrNotFound is returned for an unknown draft id.
var ErrNotFound = errors.New("no such draft")

// Store is the drafts directory of one program state.
type Store struct {
	dir    string
	sendMu sync.Mutex // one send at a time, so a double click cannot post a draft twice
}

// New returns the store keeping drafts in <dir>/drafts.
func New(dir string) *Store { return &Store{dir: filepath.Join(dir, "drafts")} }

// ForState is the store of a program state dir: <state>/hub/drafts (next to the hub token).
func ForState(state string) *Store { return New(filepath.Join(state, "hub")) }

// validID accepts what Save generates (and nothing that could leave the directory).
func validID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	return strings.Trim(id, "abcdefghijklmnopqrstuvwxyz0123456789-") == ""
}

func (s *Store) path(id string) (string, error) {
	if !validID(id) {
		return "", fmt.Errorf("%w: %q", ErrNotFound, id)
	}
	return filepath.Join(s.dir, id+".json"), nil
}

func check(d Draft) error {
	switch {
	case d.New != nil && d.Msg == nil && d.HandoffID == "":
	case d.New == nil && d.Msg != nil && d.HandoffID != "":
	default:
		return errors.New("a draft is either a new handoff or a message to one handoff")
	}
	return nil
}

// Save stores d, giving it an id (and Created) when it has none; it returns the stored draft.
func (s *Store) Save(d Draft) (Draft, error) {
	if err := check(d); err != nil {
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
	p, err := s.path(d.ID)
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
	return d, writeAtomic(p, b)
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

// Get reads one draft.
func (s *Store) Get(id string) (Draft, error) {
	var d Draft
	p, err := s.path(id)
	if err != nil {
		return d, err
	}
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
	d.ID = id
	return d, nil
}

// List returns all drafts, oldest first. Unreadable files are skipped.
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
		if !ok || e.IsDir() || !validID(id) {
			continue
		}
		if d, err := s.Get(id); err == nil {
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

// Delete removes a draft.
func (s *Store) Delete(id string) error {
	p, err := s.path(id)
	if err != nil {
		return err
	}
	err = os.Remove(p)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return err
}

// Send posts the draft with c (the owner's person token) and deletes it once the hub took it.
// On a hub error the draft stays, so nothing is lost. A draft with an id must still be in the
// store (a second send of the same draft gets ErrNotFound).
func (s *Store) Send(ctx context.Context, c *client.Client, d Draft) (client.View, error) {
	if err := check(d); err != nil {
		return client.View{}, err
	}
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	if d.ID != "" {
		if _, err := s.Get(d.ID); err != nil {
			return client.View{}, err // already sent (or deleted)
		}
	}
	var v client.View
	var err error
	if d.New != nil {
		v, err = c.Create(ctx, *d.New)
	} else {
		m := *d.Msg
		m.By, m.Seq, m.At, m.Rev = handoff.Actor{}, 0, time.Time{}, 0 // the hub sets these
		v, err = c.Post(ctx, d.HandoffID, m)
	}
	if err != nil {
		return v, err
	}
	if d.ID != "" {
		if err := s.Delete(d.ID); err != nil && !errors.Is(err, ErrNotFound) {
			return v, fmt.Errorf("sent, but the draft was not removed: %w", err)
		}
	}
	return v, nil
}
