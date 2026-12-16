package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/rev"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view/run"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Conflicts (spec §5): a UI passes the revision of what it showed with
// --expect-rev; when the item changed since, nothing is written and the
// command exits 3 saying what changed. A conversation's revision is
// conv.Rev, a project file's and cairn.toml's rev.Of of the file. Without
// the flag the last writer wins (recorded, undo recovers).

// ChangedError is a --expect-rev that no longer matches: main prints
// "cairn: changed elsewhere: <What>" and exits 3.
type ChangedError struct{ What string }

func (e *ChangedError) Error() string { return "changed elsewhere: " + e.What }

// ExitCode is the process exit code of a ChangedError.
// It is run.ExitChanged, the one constant the UIs read it by. 3 is also
// "differences found" of the check commands (--exit-code); no command
// does both, and the UIs tell them apart by --expect-rev in the argv.
func (e *ChangedError) ExitCode() int { return run.ExitChanged }

// addExpectRev adds the hidden --expect-rev flag: the revisions of the
// items the UI showed, one per item in the order given.
func addExpectRev(cmd *cobra.Command, revs *[]string) {
	cmd.Flags().StringSliceVar(revs, "expect-rev", nil, "act only when the items still have these revisions (one per item, in order); else exit 3")
	_ = cmd.Flags().MarkHidden("expect-rev")
}

// checkRevCount refuses revisions that do not pair up with n items.
func checkRevCount(revs []string, n int) error {
	if revs == nil {
		return nil
	}
	if len(revs) != n {
		return fmt.Errorf("--expect-rev: %d revisions for %d items", len(revs), n)
	}
	for _, r := range revs {
		if !rev.Valid(r) {
			return fmt.Errorf("--expect-rev: %q is not a revision", r)
		}
	}
	return nil
}

// errEditBusy is a conversation edit lock still taken after its wait.
var errEditBusy = errors.New("another cairn command is changing conversations; try again in a moment")

// lockEdit takes the conversation edit lock, which every writer of
// conversation overlays takes before it reads what it changes: a command
// that checked a revision then writes over no change made meanwhile. When
// this command holds it already, it is not taken again (release is then a
// no-op). release may be called more than once.
func (e *agentsEnv) lockEdit() (func(), error) {
	if e.editHeld {
		return func() {}, nil
	}
	rel, err := e.store.LockEdit()
	if errors.Is(err, conv.ErrBusy) {
		return nil, errEditBusy
	}
	if err != nil {
		return nil, err
	}
	e.editHeld = true
	var once sync.Once
	return func() { once.Do(func() { e.editHeld = false; rel() }) }, nil
}

// lockResolve takes the conversation edit lock, then resolves refs to
// distinct conversations, in order, and checks revs (none, or one
// per ref) against them as they are now; release frees the lock. With
// revs a ref must be an id: a name is a usage error, an id that no
// longer exists a change.
func (e *agentsEnv) lockResolve(refs, revs []string) ([]conv.Conversation, func(), error) {
	if err := checkRevCount(revs, len(refs)); err != nil {
		return nil, nil, err
	}
	if revs != nil {
		for _, ref := range refs {
			if !idShaped(ref) {
				return nil, nil, fmt.Errorf("--expect-rev takes conversation ids, not names: %q", ui.SafeLine(ref))
			}
		}
	}
	release, err := e.lockEdit()
	if err != nil {
		return nil, nil, err
	}
	var byID map[string]conv.Conversation
	if revs != nil { // read once: the check runs while the lock is held
		all, err := e.store.List(conv.Filter{Archived: true})
		if err != nil {
			release()
			return nil, nil, err
		}
		byID = make(map[string]conv.Conversation, len(all))
		for _, c := range all {
			byID[c.ID] = c
		}
	}
	var out []conv.Conversation
	seen := map[string]bool{}
	for i, ref := range refs {
		var c conv.Conversation
		if revs == nil {
			c, err = e.resolve(ref)
		} else if got, ok := byID[ref]; !ok {
			err = &ChangedError{What: "conversation " + ref + " no longer exists"}
		} else if c = got; conv.Rev(c) != revs[i] {
			err = &ChangedError{What: "conversation " + convTitle(c) + " was changed"}
		}
		if err != nil {
			release()
			return nil, nil, err
		}
		if !seen[c.ID] {
			seen[c.ID] = true
			out = append(out, c)
		}
	}
	return out, release, nil
}

// idShaped reports a conversation id's form (conv.NewID: 26 characters
// of Crockford base32), which no name a user gives can be mistaken for.
func idShaped(ref string) bool {
	return len(ref) == 26 && strings.Trim(ref, "0123456789ABCDEFGHJKMNPQRSTVWXYZ") == ""
}

// checkFileRev checks the revision of the file at path (what names it)
// against want, its single expected revision (none: no check). A missing
// file has the revision of empty content (cairn.toml before its first
// write); one that is gone since the UI showed it is a change.
func checkFileRev(path, what string, want []string) error {
	if want == nil {
		return nil
	}
	if err := checkRevCount(want, 1); err != nil {
		return err
	}
	data, err := wsRoot.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if want[0] == rev.Of(nil) {
			return nil
		}
		return &ChangedError{What: what + " no longer exists"}
	}
	if err != nil {
		return err
	}
	if rev.Of(data) != want[0] {
		return &ChangedError{What: what + " was changed"}
	}
	return nil
}

// checkProjectRev checks project id's file against revs (see
// checkFileRev). The caller holds the apply lock, which every writer of
// project files takes.
func checkProjectRev(id string, revs []string) error {
	if revs == nil {
		return nil
	}
	if err := checkID(id); err != nil {
		return err
	}
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return err
	}
	return checkFileRev(projectFile(dirs, id), "project "+id, revs)
}

// expectedRevs is the --expect-rev of cmd (nil when not given, or when
// cmd has no such flag).
func expectedRevs(cmd *cobra.Command) []string {
	if f := cmd.Flags().Lookup("expect-rev"); f == nil || !f.Changed {
		return nil
	}
	r, _ := cmd.Flags().GetStringSlice("expect-rev")
	if r == nil {
		r = []string{}
	}
	return r
}

// lockWriters takes the locks the checked commands hold between their
// revision check and their write (the conversation edit lock, then the
// apply lock), so an undo or restore never lands in that window and is
// then written over. The caller releases them before anything that takes
// them again.
func lockWriters(cmd *cobra.Command) (func(), error) {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return nil, err
	}
	relEdit, err := agentStore(dirs).LockEdit()
	if errors.Is(err, conv.ErrBusy) {
		return nil, errEditBusy
	}
	if err != nil {
		return nil, err
	}
	unlock, err := lockApply(cmd)
	if err != nil {
		relEdit()
		return nil, err
	}
	return func() { unlock(); relEdit() }, nil
}
