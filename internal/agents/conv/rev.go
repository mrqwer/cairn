package conv

import (
	"encoding/json"
	"time"

	"github.com/mrqwer/cairn/v3/internal/rev"
)

// editLock serialises the commands that change what a user sets on a
// conversation (spec §5, conflicts): each checks the revision it was
// given and writes while holding it.
const editLock = ".edit.lock"

// editLockWait is how long a command waits for another one editing.
var editLockWait = 10 * time.Second

// Rev is the revision of c a UI passes back with --expect-rev: a hash of
// what the user sets on it (name, purpose, marks and tags, archive,
// project, task, account, profile, model), as the store shows it. Live state
// written by hooks (state, activity, pane) is left out, so a working
// agent does not make every action on it a conflict.
func Rev(c Conversation) string {
	if len(c.Tags) == 0 {
		c.Tags = nil // no tags, however stored
	}
	b, _ := json.Marshal(struct { // strings, a slice and a time cannot fail
		ID, Name, Purpose string
		Tags              []string
		ArchivedAt        *time.Time
		Archived          bool
		Project, Task     string
		Account, Profile  string
		Model             string `json:",omitempty"` // revisions from before it existed stay valid
	}{c.ID, c.Name, c.Purpose, c.Tags, c.ArchivedAt, c.isArchived(), c.Project, c.Task, c.Account, c.Profile, c.Model})
	return rev.Of(b)
}

// LockEdit takes the edit lock (waiting up to 10 s, then ErrBusy). The
// caller reads, checks revisions and writes before calling release (which
// may be called more than once). It
// must be taken before the store lock or the workspace apply lock, never
// while holding one.
func (s Store) LockEdit() (release func(), err error) {
	return s.flock(editLock, editLockWait)
}
