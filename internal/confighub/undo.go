package confighub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/confighub/jsonedit"
	"github.com/mrqwer/cairn/v3/internal/confighub/mdblock"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// placeholderID stands for {id} while a target's path pattern is computed.
const placeholderID = "cairnidplaceholder0"

// idPattern matches what {id} expands to in a path (an item id or setting
// key: no dot, no slash).
const idPattern = `[A-Za-z0-9_-]+`

// targetMatch is the currently enabled target that produces a path: the
// target resolved for the path's id, and Sub, the path below it when the
// target is a directory.
type targetMatch struct {
	Resolved
	Sub string
}

// HubDirs is every existing hub layer directory (user, active profile):
// the hub.toml that config rm edits lies there.
func HubDirs(e Env) []string {
	dirs := []string{filepath.Join(e.XDG.Config, hubDirName)}
	if p := e.Profile; p != "" && p == filepath.Base(p) && p != "." && p != ".." {
		dirs = append(dirs, filepath.Join(e.XDG.Config, "profiles", p, hubDirName))
	}
	var out []string
	for _, d := range dirs {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			out = append(out, d)
		}
	}
	return out
}

// hubSourceDirs are the directories of a hub layer that hold item sources
// (adopt and capture back write them).
var hubSourceDirs = []string{"context", "rules", "skills", "commands", "agents", "snippets"}

// isHubSource reports whether p is a hub layer's hub.toml or a file below
// one of its source directories (never a descriptor override, never below
// a .git directory): what config rm, adopt and capture back write.
func isHubSource(e Env, p string) bool {
	p = filepath.Clean(p)
	for _, d := range HubDirs(e) {
		rel, ok := strings.CutPrefix(p, d+"/")
		if !ok || fsx.CleanRel(rel) != nil {
			continue
		}
		if rel == hubFileName {
			return true
		}
		// A project override: projects/<id>.toml and its sources below
		// projects/<id>/ (adopt --project writes them).
		if pr, ok := strings.CutPrefix(rel, "projects/"); ok && d == filepath.Join(e.XDG.Config, hubDirName) {
			if id, ok := strings.CutSuffix(pr, ".toml"); ok && ValidID(id) {
				return true
			}
			id, inner, _ := strings.Cut(pr, "/")
			if !ValidID(id) || inner == "" {
				continue
			}
			rel = inner
		}
		first, rest, _ := strings.Cut(rel, "/")
		if rest != "" && slices.Contains(hubSourceDirs, first) && !slices.Contains(strings.Split(rel, "/"), ".git") {
			return true
		}
	}
	return false
}

// targetFor finds the currently enabled descriptor target that produces
// path: for every enabled target (once per registered project for a
// {repo} base), the resolved base and the path template with {id} as a
// pattern must match; below a directory target any confined sub-path
// matches. A path with a .git component is never matched. When no target
// matches and a target's base is missing where the path would be, the
// error wraps history.ErrRootMissing.
func targetFor(e Env, ds []Descriptor, p string) (targetMatch, error) {
	ms, err := targetsFor(e, ds, p, false)
	if err != nil {
		return targetMatch{}, err
	}
	return ms[0], nil
}

// targetsFor is targetFor returning the first match, or every match when
// all is set.
func targetsFor(e Env, ds []Descriptor, p string, all bool) ([]targetMatch, error) {
	var found []targetMatch
	p = filepath.Clean(p)
	if !filepath.IsAbs(p) || slices.Contains(strings.Split(p, "/"), ".git") {
		return nil, fmt.Errorf("%s: no enabled target produces this path", cleanLine(p))
	}
	var missing string
	for _, d := range ds {
		for _, t := range d.Targets {
			if !t.Enabled {
				continue
			}
			projects := []string{""}
			if strings.Contains(d.Bases[t.Base], "{repo}") {
				projects = nil
				for _, pr := range e.Projects {
					projects = append(projects, pr.ID)
				}
			}
			for _, project := range projects {
				r, err := Resolve(e, d, t, Item{Ref: Ref{Kind: t.Kind, ID: placeholderID}}, project)
				if err != nil {
					if errors.Is(err, ErrBaseMissing) && missing == "" {
						if exp := expandedBase(e, d, t, project); exp != "" && within(p, exp) {
							missing = exp
						}
					}
					continue
				}
				rest, ok := strings.CutPrefix(p, r.Base+"/")
				if !ok {
					continue
				}
				parts := strings.Split(regexp.QuoteMeta(r.Rel), placeholderID)
				pat := strings.Join(parts, "("+idPattern+")")
				if t.Format == "dir" {
					pat += "(?:/(.+))?"
				}
				m := regexp.MustCompile("^" + pat + "$").FindStringSubmatch(rest)
				if m == nil {
					continue
				}
				out := targetMatch{Resolved: r}
				id := placeholderID
				if len(parts) > 1 {
					id = m[1]
				}
				out.Rel = strings.ReplaceAll(r.Rel, placeholderID, id)
				out.Abs = filepath.Join(r.Base, out.Rel)
				out.Key = strings.ReplaceAll(r.Key, placeholderID, id)
				if t.Format == "dir" {
					out.Sub = m[len(m)-1]
					if out.Sub != "" && fsx.CleanRel(out.Sub) != nil {
						continue
					}
				}
				found = append(found, out)
				if !all {
					return found, nil
				}
			}
		}
	}
	if len(found) > 0 {
		return found, nil
	}
	if missing != "" {
		return nil, fmt.Errorf("%w: base directory %s does not exist; is the volume mounted?", history.ErrRootMissing, cleanLine(missing))
	}
	return nil, fmt.Errorf("%s: no enabled target produces this path", cleanLine(p))
}

// structured reports whether some enabled target writing p is an entry or
// native target or renders an executable kind: such a file is only ever
// undone per entry, never whole-file.
func structured(e Env, ds []Descriptor, p string) bool {
	ms, err := targetsFor(e, ds, p, true)
	if err != nil {
		return true
	}
	for _, m := range ms {
		switch {
		case m.Target.Ownership == "entry", m.Target.Ownership == "native",
			m.Target.Kind == KindHook, m.Target.Kind == KindSnippet, m.Target.Kind == KindPlugin, m.Target.Kind == KindMCP:
			return true
		}
	}
	return false
}

// expandedBase is a target's base template expanded, before symlinks are
// resolved ("" when it cannot be).
func expandedBase(e Env, d Descriptor, t Target, project string) string {
	var repo string
	for _, p := range e.Projects {
		if p.ID == project && project != "" {
			repo = p.Root
		}
	}
	x, err := expand(d.Bases[t.Base], e.baseVars(repo), e.getenv)
	if err != nil || !filepath.IsAbs(x) {
		return ""
	}
	return filepath.Clean(x)
}

// CheckUndoPath refuses a path of a config.* event that no currently
// resolved, currently enabled descriptor target produces (a hub layer's
// hub.toml, which config rm edits, is allowed too). Undo and restore of
// config.* events trust the history only that far (spec 8.3).
func CheckUndoPath(e Env, ds []Descriptor, p string) error {
	if isHubSource(e, p) || isTrustFile(e, p) {
		return nil
	}
	_, err := targetFor(e, ds, p)
	return err
}

// RestoreCheck refuses to write an event recorded without ops whole-file
// on a structured or executable target: without ops there is no
// per-entry record, and a stale or edited event must not write a hook.
// Plain files and blocks may be put back whole. Undo uses it for
// ops-less events; history restore runs it on every config.* event.
//
// It also refuses an event whose writes would put executable content (a
// hook element, an MCP server with a command, a setting under an exec
// key, a snippet) into a tool file without a current approval of exactly
// that content (ExecWriteCheck), and any event that changed trust.json.
func RestoreCheck(e Env, ds []Descriptor) func(history.Event) error {
	return func(ev history.Event) error {
		for _, f := range ev.Files {
			if isTrustFile(e, f.Path) {
				return fmt.Errorf("event %s changed the trust store; approvals are never restored from history, give them again with cairn config trust", ev.ID)
			}
		}
		if err := opslessCheck(e, ds, ev); err != nil {
			return err
		}
		return ExecWriteCheck(e, ds, ev.Files)
	}
}

// opslessCheck refuses an event recorded without ops on a structured or
// executable target.
func opslessCheck(e Env, ds []Descriptor, ev history.Event) error {
	if len(ev.Ops) > 0 {
		return nil
	}
	for _, f := range ev.Files {
		if !isHubSource(e, f.Path) && structured(e, ds, f.Path) {
			if ev.Kind == history.KindRestore {
				return fmt.Errorf("event %s: %s (%s)", ev.ID, errRestoreFinal, ui.SafeLine(f.Path))
			}
			return fmt.Errorf("event %s was recorded without ops; %s is a structured or executable target that is undone and restored per entry only; put it back by hand",
				ev.ID, cleanLine(f.Path))
		}
	}
	return nil
}

// UndoHook undoes config.* events per target: for each op the present
// value (the block, the whole file or the directory) is compared with the
// op's after hash; equal, the event's Before snapshot is spliced back with
// the same editor; at the before hash it is already undone; anything else
// is a conflict for that target only. Every path, of the event and of its
// ops, must be one a currently enabled target produces, else the whole
// undo is refused. The ownership records of the undone targets are put
// back as they were before the event (in the plan's Native step, which
// history runs under the confighub lock). An event without ops is undone
// whole-file per path.
func UndoHook(e Env, ds []Descriptor) history.UndoHook {
	return func(ev history.Event, cur func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
		for _, f := range ev.Files {
			if err := CheckUndoPath(e, ds, f.Path); err != nil {
				return history.UndoPlan{}, err
			}
		}
		if len(ev.Ops) == 0 {
			if err := opslessCheck(e, ds, ev); err != nil {
				return history.UndoPlan{}, err
			}
			return undoWholeFiles(ev, cur)
		}
		var ops []Op
		if err := json.Unmarshal(ev.Ops, &ops); err != nil {
			return history.UndoPlan{}, fmt.Errorf("event %s: unreadable ops: %w", ev.ID, err)
		}
		snaps := map[string]history.FileChange{}
		for _, f := range ev.Files {
			snaps[filepath.Clean(f.Path)] = f
		}
		u := undoer{e: e, ds: ds, ev: ev, cur: cur, snaps: snaps, work: map[string]*entryWork{}, noWhole: map[string]bool{}}
		var plan history.UndoPlan
		var undone, entryOps, trustOps []Op
		var natives []nativeUndo
		conflict := func(op Op) {
			label := op.Path
			if op.Key != "" {
				label += " " + op.Key
			}
			plan.Conflicts = append(plan.Conflicts, label)
		}
		for _, op := range ops {
			if op.Ownership == OwnTrust {
				if !isTrustFile(e, op.Path) {
					return history.UndoPlan{}, fmt.Errorf("%s: not the trust store", cleanLine(op.Path))
				}
				trustOps = append(trustOps, op)
			}
		}
		// Trust records are put back by the Native step (trust.json keeps
		// its 0600 mode), never as a file change. They are decided first:
		// an approval this undo gives back allows the content it approved.
		writeTrust := func() error { return nil }
		var trustUndone []Op
		regranted := map[string]bool{}
		if len(trustOps) > 0 {
			tu, tc, w, err := undoTrust(e, trustOps)
			if err != nil {
				return history.UndoPlan{}, err
			}
			for _, op := range tc {
				conflict(op)
			}
			for _, op := range tu {
				if op.BeforeExists && op.BeforeHash != "" {
					regranted[op.Key] = true
				}
			}
			undone, writeTrust, trustUndone = append(undone, tu...), w, tu
		}
		// Executable content an op would put back (spec 12) must be approved
		// now, or handed back by this undo's own trust ops; otherwise that
		// op is a conflict and nothing of it is written.
		blocked := map[int]bool{}
		for i, op := range ops {
			// A native value that held a secret was never recorded:
			// approving cannot bring it back, so say that first.
			if msg := secretRefusal(op); msg != "" {
				if _, state, _, err := u.undoNative(op); err == nil && state == undoDone {
					continue
				}
				blocked[i] = true
				plan.Refused = append(plan.Refused, msg)
				continue
			}
			if op.Ownership != OwnTrust && u.restoresExec(op) && !u.approved(op, regranted) {
				blocked[i] = true
				u.noWhole[filepath.Clean(op.Path)] = true
			}
		}
		for i, op := range ops {
			if op.Ownership == OwnTrust {
				continue
			}
			if blocked[i] && secretRefusal(op) != "" {
				continue
			}
			if blocked[i] {
				label := op.Path
				if op.Key != "" {
					label += " " + op.Key
				}
				_, ref, _ := parsePolicy(op.Item)
				plan.Refused = append(plan.Refused, ui.SafeLine(label)+": executable content not approved now; approve it with cairn config trust "+cleanLine(ref)+" and apply")
				continue
			}
			if op.Ownership == "native" {
				// Decided here, run in the Native step (under the locks,
				// each command bounded by the native timeout).
				nu, state, refused, err := u.undoNative(op)
				switch {
				case err != nil:
					return history.UndoPlan{}, err
				case refused != "":
					plan.Refused = append(plan.Refused, refused)
				case state == undoConflict:
					conflict(op)
				default:
					if nu != nil {
						natives = append(natives, *nu)
					}
					undone = append(undone, op)
				}
				continue
			}
			if op.Ownership == "entry" {
				if _, err := anyEntryTargetFor(e, ds, op.Path, op.Key); err != nil {
					return history.UndoPlan{}, err
				}
				entryOps = append(entryOps, op)
				continue
			}
			if op.Ownership == OwnAdopt {
				// An ownership record adopt or capture back changed; no
				// file is written for it.
				state, err := u.adoptRecord(op)
				if err != nil {
					return history.UndoPlan{}, err
				}
				if state == undoConflict {
					conflict(op)
				} else {
					undone = append(undone, op)
				}
				continue
			}
			if op.Ownership != OwnHub {
				if err := CheckUndoPath(e, ds, op.Path); err != nil {
					return history.UndoPlan{}, err
				}
			} else if !isHubSource(e, op.Path) {
				return history.UndoPlan{}, fmt.Errorf("%s: not a hub file", cleanLine(op.Path))
			}
			files, state, err := u.undo(op)
			if err != nil {
				return history.UndoPlan{}, err
			}
			switch state {
			case undoConflict:
				conflict(op)
			default:
				plan.Files = append(plan.Files, files...)
				undone = append(undone, op)
			}
		}
		// Entries in reverse: a later insert into what an earlier one
		// created comes out first, so the earlier one's prune finds it empty.
		for _, op := range slices.Backward(entryOps) {
			state, err := u.entry(op)
			if err != nil {
				return history.UndoPlan{}, err
			}
			if state == undoConflict {
				conflict(op)
				continue
			}
			undone = append(undone, op)
		}
		plan.Files = append(plan.Files, u.entryFiles()...)
		if len(undone) == 0 {
			return plan, nil
		}
		invert := func(ops []Op) (json.RawMessage, error) {
			inverse := make([]Op, len(ops))
			for i, op := range ops {
				inverse[i] = op
				inverse[i].BeforeHash, inverse[i].AfterHash = op.AfterHash, op.BeforeHash
				inverse[i].BeforeExists, inverse[i].AfterExists = op.AfterExists, op.BeforeExists
				inverse[i].InvBefore, inverse[i].InvAfter = op.InvAfter, op.InvBefore
			}
			return json.Marshal(inverse)
		}
		raw, err := invert(undone)
		if err != nil {
			return history.UndoPlan{}, err
		}
		plan.Ops = raw
		// A native op whose inverse failed is not recorded as undone, nor is
		// the approval of its item (the tool still holds what was approved).
		failed, failedItem := map[string]bool{}, map[string]bool{}
		notUndone := func(op Op) bool {
			return failed[op.Path+"\x00"+op.Key] || op.Ownership == OwnTrust && failedItem[op.Item]
		}
		plan.FinalOps = func() json.RawMessage {
			keep := slices.DeleteFunc(slices.Clone(undone), notUndone)
			if len(keep) == 0 {
				return nil
			}
			raw, err := invert(keep)
			if err != nil {
				return plan.Ops
			}
			return raw
		}
		cleanups := u.cleanups
		plan.Native = func() error {
			for _, c := range cleanups {
				c()
			}
			// The tool's own commands; a target whose inverse failed keeps
			// its ownership record as it is.
			var errs []error
			bctx, cancel := budgetCtx(context.Background())
			defer cancel()
			for _, nu := range natives {
				if err := nu.run(bctx); err != nil {
					errs = append(errs, err)
					failed[nu.op.Path+"\x00"+nu.op.Key] = true
					failedItem[nu.op.Item] = true
				}
			}
			if len(failedItem) > 0 && len(trustUndone) > 0 {
				keepTrust := slices.DeleteFunc(slices.Clone(trustUndone), notUndone)
				writeTrust = func() error { return nil }
				if len(keepTrust) > 0 {
					_, _, w, err := undoTrust(e, keepTrust)
					if err != nil {
						return errors.Join(append(errs, err)...)
					}
					writeTrust = w
				}
			}
			if err := writeTrust(); err != nil {
				return errors.Join(append(errs, err)...)
			}
			keep := slices.DeleteFunc(slices.Clone(undone), notUndone)
			if err := restoreRecords(e, keep); err != nil {
				errs = append(errs, err)
			}
			return errors.Join(errs...)
		}
		return plan, nil
	}
}

// restoreRecords puts back the ownership records of undone ops as they
// were before the event. It runs under the confighub lock.
func restoreRecords(e Env, ops []Op) error {
	inv, err := loadOwned(e)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrInventoryCorrupt, safeMsg(err))
	}
	changed := false
	for _, op := range ops {
		if op.Ownership == OwnHub || op.Ownership == OwnTrust {
			continue
		}
		changed = true
		if op.InvBefore != nil {
			inv.Upsert(entryOf(op.Path, op.Key, op.InvBefore))
		} else {
			inv.DeleteKey(op.Path, op.Key)
		}
	}
	if !changed {
		return nil
	}
	return inv.SavePerm(fsx.Root{}, managedFile(e), 0o600)
}

const (
	undoWrite    = "undo"
	undoDone     = "done"
	undoConflict = "conflict"
)

type undoer struct {
	e        Env
	ds       []Descriptor
	ev       history.Event
	cur      func(string) ([]byte, bool, error)
	snaps    map[string]history.FileChange
	cleanups []func()
	// work is the file of each entry op as the undo edits it (all entries
	// of one file go into one write); order keeps the first-seen order.
	work  map[string]*entryWork
	order []string
	// noWhole: files with an op held back (unapproved executable content):
	// never put back whole from the snapshot.
	noWhole map[string]bool
	// trusted: path NUL value hash of what currently trusted steps render
	// (computed once, on demand).
	trusted map[string]bool
	// approvals: trust.json as read once (on demand).
	approvals map[string]string
}

// restoresExec reports whether undoing op puts executable content back: a
// hook element, an MCP server with a command, a setting under an exec key
// or a snippet file that existed before the event.
func (u *undoer) restoresExec(op Op) bool {
	if !op.BeforeExists {
		return false
	}
	switch op.Ownership {
	case "entry":
		if _, _, hook := parseHookKey(op.Key); hook {
			return true
		}
		m, err := entryTargetFor(u.e, u.ds, op.Path, op.Key)
		if err != nil {
			return true
		}
		switch m.Target.Kind {
		case KindSetting:
			top, _, _ := strings.Cut(op.Key, ".")
			for _, d := range u.ds {
				if d.Tool == m.Tool && slices.ContainsFunc(d.ExecKeys, func(k string) bool { return k == top || strings.HasPrefix(k, top+".") }) {
					return true
				}
			}
		case KindMCP:
			snap, ok := u.snaps[filepath.Clean(op.Path)]
			if !ok {
				return true
			}
			v, ok, err := entryValue(docFormat(m.Target, m.Rel), snap.Before, op.Key)
			srv, _ := v.(map[string]any)
			_, cmd := srv["command"]
			return err != nil || !ok || cmd
		case KindHook, KindPlugin, KindSnippet:
			return true
		}
	case "native":
		return nativeRestoresExec(op)
	case "file":
		m, err := targetFor(u.e, u.ds, op.Path)
		return err != nil || m.Target.Kind == KindSnippet
	}
	return false
}

// approved reports whether the content op puts back is approved now: its
// item's approval is given back by this undo, trust.json still approves
// the item at the hash the content was written under (kept with its
// ownership record), or a currently trusted step renders exactly that
// value at that path.
func (u *undoer) approved(op Op, regranted map[string]bool) bool {
	// An approval (given back, or still in trust.json) covers only the
	// value its ownership record describes: a hand edit that the event
	// replaced was never approved.
	covered := op.InvBefore != nil && op.InvBefore.SHA256 != "" && op.InvBefore.SHA256 == op.BeforeHash
	for _, k := range strings.Fields(op.Item) {
		if covered && regranted[k] {
			return true
		}
	}
	if covered {
		if t := parseEntryRec(op.InvBefore.Sep).Trust; t != "" {
			if u.approvals == nil {
				u.approvals, _ = NewTrustStore(u.e).All()
				if u.approvals == nil {
					u.approvals = map[string]string{}
				}
			}
			for _, k := range strings.Fields(op.Item) {
				if u.approvals[k] == t {
					return true
				}
			}
		}
	}
	if u.trusted == nil {
		u.trusted = trustedValues(u.e)
	}
	if op.Ownership == "native" {
		// A native value (a plugin's enabled state) says little by itself:
		// only a trusted step of that very key approves it.
		return u.trusted[filepath.Clean(op.Path)+"\x00"+op.Key+"\x00"+op.BeforeHash]
	}
	return u.trusted[filepath.Clean(op.Path)+"\x00"+op.BeforeHash]
}

// entryWork is one JSON or TOML file being undone entry by entry. whole:
// the file is exactly as the event left it, so its Before snapshot comes
// back whole (every entry op of the file is undone by that).
type entryWork struct {
	format        string
	orig, doc     []byte
	origOK, exist bool
	whole         bool
}

func (u *undoer) entryWork(op Op) (*entryWork, error) {
	p := filepath.Clean(op.Path)
	if w, ok := u.work[p]; ok {
		return w, nil
	}
	m, err := anyEntryTargetFor(u.e, u.ds, op.Path, op.Key)
	if err != nil {
		return nil, err
	}
	now, ok, err := u.cur(op.Path)
	if err != nil {
		return nil, err
	}
	w := &entryWork{format: docFormat(m.Target, m.Rel), orig: now, doc: now, origOK: ok, exist: ok}
	if snap, has := u.snaps[p]; has && !u.noWhole[p] && ok == snap.AfterExists && (!ok || bytes.Equal(now, snap.After)) {
		w.whole, w.doc, w.exist = true, snap.Before, snap.BeforeExists
	}
	u.work[p] = w
	u.order = append(u.order, p)
	return w, nil
}

// entry undoes one entry op: the entry at the op's after hash gets its
// before value back (removed when it did not exist, with what its insert
// recorded; else the value of the event's Before snapshot written with the
// same editor); at the before hash it is already undone; anything else is
// a conflict for that entry only.
func (u *undoer) entry(op Op) (string, error) {
	w, err := u.entryWork(op)
	if err != nil {
		return "", err
	}
	if w.whole {
		return undoWrite, nil
	}
	var doc []byte
	if w.exist {
		doc = w.doc
	}
	if _, _, hook := parseHookKey(op.Key); hook {
		return u.hookEntry(op, w, doc)
	}
	h, present, err := entryHash(w.format, doc, op.Key)
	if err != nil {
		return undoConflict, nil
	}
	at := func(exists bool, hash string) bool {
		if !exists {
			return !present
		}
		return present && hash != "" && h == hash
	}
	if !at(op.AfterExists, op.AfterHash) {
		if at(op.BeforeExists, op.BeforeHash) {
			return undoDone, nil
		}
		return undoConflict, nil
	}
	if op.BeforeExists == op.AfterExists && op.BeforeHash == op.AfterHash {
		return undoDone, nil
	}
	if !op.BeforeExists {
		var rec entryRec
		if op.InvAfter != nil {
			rec = parseEntryRec(op.InvAfter.Sep)
		}
		out, _, err := entryDelete(w.format, doc, op.Key, rec)
		if err != nil {
			return undoConflict, nil
		}
		w.doc = out
		if op.InvAfter != nil && op.InvAfter.Created && emptyDoc(w.format, out) {
			w.exist = false
		}
		return undoWrite, nil
	}
	snap, has := u.snaps[filepath.Clean(op.Path)]
	if !has {
		return undoConflict, nil
	}
	v, ok, err := entryValue(w.format, snap.Before, op.Key)
	if err != nil || !ok {
		return undoConflict, nil
	}
	out, _, _, err := entryPut(w.format, doc, op.Key, v)
	if err != nil {
		return undoConflict, nil
	}
	w.doc, w.exist = out, true
	return undoWrite, nil
}

// entryFiles is one file change per entry file the undo edits.
func (u *undoer) entryFiles() []history.FileChange {
	var out []history.FileChange
	for _, p := range u.order {
		w := u.work[p]
		if w.origOK == w.exist && (!w.exist || bytes.Equal(w.orig, w.doc)) {
			continue
		}
		after := w.doc
		if !w.exist {
			after = nil
		}
		out = append(out, history.FileChange{Path: p, Before: w.orig, After: after, BeforeExists: w.origOK, AfterExists: w.exist})
	}
	return out
}

// entryTargetFor is the currently enabled entry target that produces key
// in the file at p (a hook's element keys are not entries of this kind).
func entryTargetFor(e Env, ds []Descriptor, p, key string) (targetMatch, error) {
	ms, err := targetsFor(e, ds, p, true)
	if err != nil {
		return targetMatch{}, err
	}
	for _, m := range ms {
		if m.Target.Ownership != "entry" || m.Target.Shape == "claude-hook" {
			continue
		}
		parts := strings.Split(regexp.QuoteMeta(m.Key), placeholderID)
		if regexp.MustCompile("^" + strings.Join(parts, idPattern) + "$").MatchString(key) {
			m.Key = key
			return m, nil
		}
	}
	return targetMatch{}, fmt.Errorf("%s: no enabled target produces this entry", cleanLine(p+"#"+key))
}

func (u *undoer) undo(op Op) ([]history.FileChange, string, error) {
	switch op.Ownership {
	case "file", OwnHub:
		return u.file(op)
	case "block":
		return u.block(op)
	case OwnDir:
		return u.dir(op)
	case OwnRelease:
		return u.release(op)
	}
	return nil, undoConflict, nil
}

func (u *undoer) file(op Op) ([]history.FileChange, string, error) {
	now, ok, err := u.cur(op.Path)
	if err != nil {
		return nil, "", err
	}
	h := fileHash(now, ok)
	switch {
	case ok == op.AfterExists && h == op.AfterHash:
		if op.BeforeExists == op.AfterExists && op.BeforeHash == op.AfterHash {
			return nil, undoDone, nil
		}
		snap, has := u.snaps[filepath.Clean(op.Path)]
		if !has {
			return nil, undoConflict, nil
		}
		return []history.FileChange{{Path: op.Path, Before: now, After: snap.Before, BeforeExists: ok, AfterExists: snap.BeforeExists}}, undoWrite, nil
	case ok == op.BeforeExists && h == op.BeforeHash:
		return nil, undoDone, nil
	}
	return nil, undoConflict, nil
}

// block undoes a block op: the file exactly as the event left it gets its
// Before snapshot back; otherwise only the block is spliced (the before
// block's bytes in place of the present one, or the block removed with
// the recorded separator, or the before block appended).
func (u *undoer) block(op Op) ([]history.FileChange, string, error) {
	now, ok, err := u.cur(op.Path)
	if err != nil {
		return nil, "", err
	}
	h, found, ferr := blockHash(now)
	if ferr != nil {
		return nil, undoConflict, nil
	}
	at := func(wantExists bool, want string) bool {
		if !wantExists {
			return !ok || !found
		}
		return ok && found && h == want
	}
	if !at(op.AfterExists, op.AfterHash) {
		if at(op.BeforeExists, op.BeforeHash) {
			return nil, undoDone, nil
		}
		return nil, undoConflict, nil
	}
	if op.BeforeExists == op.AfterExists && op.BeforeHash == op.AfterHash {
		return nil, undoDone, nil
	}
	snap, has := u.snaps[filepath.Clean(op.Path)]
	if !has {
		return nil, undoConflict, nil
	}
	change := func(after []byte, afterExists bool) ([]history.FileChange, string, error) {
		return []history.FileChange{{Path: op.Path, Before: now, After: after, BeforeExists: ok, AfterExists: afterExists}}, undoWrite, nil
	}
	if ok == snap.AfterExists && (!ok || bytes.Equal(now, snap.After)) {
		return change(snap.Before, snap.BeforeExists)
	}
	if !op.BeforeExists {
		sep := mdblock.Sep{}
		if op.InvAfter != nil {
			if s, err := mdblock.ParseSep(op.InvAfter.Sep); err == nil {
				sep = s
			}
		}
		out, err := mdblock.Remove(now, sep)
		if err != nil {
			return nil, undoConflict, nil
		}
		created := op.InvAfter != nil && op.InvAfter.Created
		return change(out, len(out) > 0 || !created)
	}
	bb, err := mdblock.Find(snap.Before)
	if err != nil || !bb.Found {
		return nil, undoConflict, nil
	}
	before := snap.Before[bb.Start:bb.End]
	if !ok {
		return change(snap.Before, snap.BeforeExists)
	}
	if !found {
		// The separator recorded when the block was first appended, so a
		// later removal gives the file back exactly.
		lead := string(mdblock.Separator(now))
		if op.InvBefore != nil {
			if sep, err := mdblock.ParseSep(op.InvBefore.Sep); err == nil && (sep.Lead != "" || len(bytes.TrimPrefix(now, []byte("\xef\xbb\xbf"))) == 0) {
				lead = sep.Lead
			}
		}
		out := append(append(append([]byte(nil), now...), lead...), before...)
		if b, err := mdblock.Find(out); err != nil || !b.Found {
			return nil, undoConflict, nil
		}
		return change(out, true)
	}
	nb, _ := mdblock.Find(now)
	out := append(append(append([]byte(nil), now[:nb.Start]...), before...), now[nb.End:]...)
	return change(out, true)
}

// dir undoes a skill directory op: the present tree at the after hash
// gets the before tree back (present files with the event's Before
// snapshots applied), and directories left empty are removed.
func (u *undoer) dir(op Op) ([]history.FileChange, string, error) {
	m, err := targetFor(u.e, u.ds, op.Path)
	if err != nil {
		return nil, "", err
	}
	if st, err := os.Stat(m.Base); err != nil || !st.IsDir() {
		return nil, "", fmt.Errorf("%w: base directory %s does not exist; is the volume mounted?", history.ErrRootMissing, cleanLine(m.Base))
	}
	tree, state, _ := readDirState(m.Base, m.Rel)
	if state != "" {
		return nil, undoConflict, nil
	}
	h := treeHash(tree)
	has := len(tree) > 0
	if has != op.AfterExists || h != op.AfterHash {
		if has == op.BeforeExists && h == op.BeforeHash {
			return nil, undoDone, nil
		}
		return nil, undoConflict, nil
	}
	want := map[string][]byte{}
	for n, b := range tree {
		want[n] = b
	}
	prefix := filepath.Clean(op.Path) + "/"
	for p, s := range u.snaps {
		n, ok := strings.CutPrefix(p, prefix)
		if !ok {
			continue
		}
		if s.BeforeExists {
			want[n] = s.Before
		} else {
			delete(want, n)
		}
	}
	var files []history.FileChange
	var gone []string
	for _, n := range sortedKeys(tree) {
		if _, ok := want[n]; !ok {
			gone = append(gone, n)
		}
	}
	names := sortedKeys(tree)
	for _, n := range sortedKeys(want) {
		if _, ok := tree[n]; !ok {
			names = append(names, n)
		}
	}
	for _, n := range names {
		have, hok := tree[n]
		w, wok := want[n]
		if hok && wok && bytes.Equal(have, w) {
			continue
		}
		files = append(files, history.FileChange{Path: prefix + n, Before: have, After: w, BeforeExists: hok, AfterExists: wok})
	}
	base, rel, all := m.Base, m.Rel, len(want) == 0
	u.cleanups = append(u.cleanups, func() { removeEmptyDirs(base, rel, gone, all) })
	return files, undoWrite, nil
}

// adoptRecord undoes a record-only op (adopt, capture back): the record
// still as the event left it gets its before state back; at the before
// state it is already undone; anything else (released, re-adopted, written
// by apply meanwhile) is a conflict for that target.
func (u *undoer) adoptRecord(op Op) (string, error) {
	inv, err := loadOwned(u.e)
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrInventoryCorrupt, safeMsg(err))
	}
	cur, ok := inv.GetKey(op.Path, op.Key)
	at := func(r *OpRecord) bool {
		if r == nil {
			return !ok
		}
		return ok && *recordOf(cur, true) == *r
	}
	switch {
	case at(op.InvAfter) && at(op.InvBefore):
		return undoDone, nil
	case at(op.InvAfter):
		return undoWrite, nil
	case at(op.InvBefore):
		return undoDone, nil
	}
	return undoConflict, nil
}

// release undoes a dropped record: nothing to write; the record is put
// back unless the target is owned again meanwhile.
func (u *undoer) release(op Op) ([]history.FileChange, string, error) {
	inv, err := loadOwned(u.e)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %s", ErrInventoryCorrupt, safeMsg(err))
	}
	if _, owned := inv.GetKey(op.Path, op.Key); owned || op.InvBefore == nil {
		return nil, undoConflict, nil
	}
	return nil, undoWrite, nil
}

// undoWholeFiles is the inverse of an event recorded without ops.
func undoWholeFiles(ev history.Event, cur func(string) ([]byte, bool, error)) (history.UndoPlan, error) {
	var plan history.UndoPlan
	for _, f := range ev.Files {
		now, ok, err := cur(f.Path)
		if err != nil {
			return history.UndoPlan{}, err
		}
		switch {
		case ok == f.AfterExists && (!ok || bytes.Equal(now, f.After)):
			plan.Files = append(plan.Files, history.FileChange{Path: f.Path, Before: now, After: f.Before, BeforeExists: ok, AfterExists: f.BeforeExists})
		case ok == f.BeforeExists && (!ok || bytes.Equal(now, f.Before)):
		default:
			plan.Conflicts = append(plan.Conflicts, f.Path)
		}
	}
	return plan, nil
}

// hookEntry undoes one Claude hook element op: the element at the op's
// after hash (found by value, preferring the bytes cairn wrote) gets the
// event's before element back in place, or is removed (with what its
// insert created) when there was none; a removed element is appended
// again. At the before state it is already undone; anything else is a
// conflict for that hook only.
func (u *undoer) hookEntry(op Op, w *entryWork, doc []byte) (string, error) {
	event, _, _ := parseHookKey(op.Key)
	ptr := hookPointer(event)
	var ra, rb entryRec
	if op.InvAfter != nil {
		ra = parseEntryRec(op.InvAfter.Sep)
	}
	if op.InvBefore != nil {
		rb = parseEntryRec(op.InvBefore.Sep)
	}
	if len(doc) > 0 {
		if _, err := parseDoc("json", doc); err != nil {
			return undoConflict, nil
		}
	}
	atAfter := !elemAt(doc, ptr, op.BeforeHash, rb.Wrote)
	if op.AfterExists {
		atAfter = elemAt(doc, ptr, op.AfterHash, ra.Wrote)
	}
	atBefore := !elemAt(doc, ptr, op.AfterHash, ra.Wrote)
	if op.BeforeExists {
		atBefore = elemAt(doc, ptr, op.BeforeHash, rb.Wrote)
	}
	if !atAfter {
		if atBefore {
			return undoDone, nil
		}
		return undoConflict, nil
	}
	if op.BeforeExists == op.AfterExists && op.BeforeHash == op.AfterHash {
		return undoDone, nil
	}
	if !op.BeforeExists {
		e, err := jsonedit.DeleteElemWrittenEdit(doc, ptr, op.AfterHash, wrote2(ra.Wrote))
		if err != nil {
			return undoConflict, nil
		}
		out := e.Out
		if ra.Created != "" {
			p, err := jsonedit.PruneEmptyEdit(out, ra.Created, ptr)
			switch {
			case err == nil:
				out = p.Out
			case !errors.Is(err, jsonedit.ErrUnchanged):
				return undoConflict, nil
			}
		}
		w.doc = out
		if op.InvAfter != nil && op.InvAfter.Created && emptyDoc(w.format, out) {
			w.exist = false
		}
		return undoWrite, nil
	}
	snap, has := u.snaps[filepath.Clean(op.Path)]
	if !has || !snap.BeforeExists {
		return undoConflict, nil
	}
	i, ok, err := jsonedit.FindElemWritten(snap.Before, ptr, op.BeforeHash, wrote2(rb.Wrote))
	if err != nil || !ok {
		return undoConflict, nil
	}
	raw, ok, err := jsonedit.Get(snap.Before, ptr+"/"+strconv.Itoa(i))
	if err != nil || !ok {
		return undoConflict, nil
	}
	var e jsonedit.Edit
	if op.AfterExists {
		e, err = jsonedit.ReplaceElemEdit(doc, ptr, op.AfterHash, wrote2(ra.Wrote), raw)
	} else {
		e, err = jsonedit.AppendElemEdit(doc, ptr, raw)
	}
	if err != nil {
		return undoConflict, nil
	}
	w.doc, w.exist = e.Out, true
	return undoWrite, nil
}

// RestoreIsFinal reports whether a history restore of ev writes a
// structured tool file whole: the restore event has no ops, so it cannot
// be undone (re-apply the hub or restore the earlier event instead).
func RestoreIsFinal(e Env, ds []Descriptor, ev history.Event) bool {
	for _, f := range ev.Files {
		p := filepath.Clean(f.Path)
		if !isHubSource(e, p) && !isTrustFile(e, p) && structured(e, ds, p) {
			return true
		}
	}
	return false
}

// errRestoreFinal is why the undo of a restore event on a structured
// target is refused.
const errRestoreFinal = "restore events on structured targets cannot be undone; re-apply the hub or restore the earlier event"

// RegrantedByUndo lists the approvals (trust keys) that undoing ev gives
// back: its trust ops whose before state held an approval. An undo of
// `config untrust` (or of a rm that revoked one) approves again, so the
// CLI asks first.
func RegrantedByUndo(ev history.Event) []string {
	if len(ev.Ops) == 0 {
		return nil
	}
	var ops []Op
	if err := json.Unmarshal(ev.Ops, &ops); err != nil {
		return nil
	}
	var keys []string
	for _, op := range ops {
		if op.Ownership == OwnTrust && op.BeforeExists && op.BeforeHash != "" && !slices.Contains(keys, op.Key) {
			keys = append(keys, op.Key)
		}
	}
	return keys
}
