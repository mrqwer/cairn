package knowledge

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/mrqwer/cairn/internal/agents/index"
	"github.com/mrqwer/cairn/internal/fsx"
)

// Refresh brings the index cache up to date with the notes. It walks the root
// without following symlinks, skipping dot-directories, node_modules and the
// ignore globs, and reads only the notes whose size, mtime, ctime or inode
// changed, or whose entry was redacted under older rules. The write lock is
// taken without waiting: when another writer holds it, the last complete
// manifest is reported with Busy set. Nothing is written inside the root.
func (s Store) Refresh(ctx context.Context) (Report, error) {
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	if s.NoRefresh {
		m := s.loadManifest()
		return Report{Notes: len(m.Notes), Skipped: m.Skipped}, nil
	}
	release, err := s.tryLock()
	if errors.Is(err, ErrBusy) {
		m := s.loadManifest()
		return Report{Notes: len(m.Notes), Busy: true, Skipped: m.Skipped}, nil
	}
	if err != nil {
		return Report{}, err
	}
	defer release()

	old, oldRaw := s.loadManifestRaw()
	w := walker{s: s, ctx: ctx, old: old, next: emptyManifest(s.Root.Resolved)}
	// Summaries depend on the project set (ParseNote infers Project from it).
	w.next.Projects = projectsKey(s.Projects)
	w.sameProjects = old.Projects == w.next.Projects
	if err := s.ensureCacheDir(); err != nil {
		return Report{}, err
	}
	if err := w.dir("."); err != nil {
		var pe *fs.PathError
		if !(w.rootMissing && errors.As(err, &pe)) {
			return Report{}, err
		}
	}
	sort.Slice(w.next.Skipped, func(i, j int) bool { return w.next.Skipped[i].Ref < w.next.Skipped[j].Ref })

	b, err := encodeManifest(w.next)
	if err != nil {
		return Report{}, err
	}
	if string(b) != string(oldRaw) {
		if err := s.saveManifest(w.next); err != nil {
			return Report{}, err
		}
	}
	for ref, e := range old.Notes {
		if _, ok := w.next.Notes[ref]; !ok {
			_ = s.FS.RemoveBeneath(s.CacheDir, textRel(e.Key))
		}
	}
	s.touchAndPrune()
	return Report{Notes: len(w.next.Notes), Read: w.read, Unchanged: w.unchanged, Skipped: w.next.Skipped}, nil
}

type walker struct {
	s           Store
	ctx         context.Context
	old, next   manifest
	read        int
	unchanged   int
	rootMissing bool
	// sameProjects: the project set is the one the old entries were built with.
	sameProjects bool
}

func (w *walker) skip(ref, reason string) {
	w.next.Skipped = append(w.next.Skipped, Skip{ref, reason})
}

func mib(n int64) string {
	if n > 0 && n%(1<<20) == 0 {
		return fmt.Sprintf("%d MiB", n>>20)
	}
	return fmt.Sprintf("%d bytes", n)
}

// reason is the short text of a read or list error.
func reason(err error) string {
	switch {
	case errors.Is(err, fsx.ErrSymlink):
		return "symlink, not followed"
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}

func (w *walker) dir(rel string) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	base := w.s.Root.Resolved
	ents, err := w.s.FS.ReadDirBeneath(base, rel)
	if err != nil {
		if rel == "." {
			if _, serr := os.Lstat(base); errors.Is(serr, fs.ErrNotExist) {
				w.rootMissing = true
			}
			return err
		}
		w.skip(rel, reason(err))
		return nil
	}
	lim := w.s.Limits
	for _, de := range ents {
		name := de.Name()
		child := name
		if rel != "." {
			child = rel + "/" + name
		}
		isDir := de.IsDir()
		isLink := de.Type()&fs.ModeSymlink != 0
		if (isDir || isLink) && (strings.HasPrefix(name, ".") || name == "node_modules") {
			continue
		}
		if Match(w.s.Ignore, child, isDir) {
			continue
		}
		note := !isDir && !isLink && strings.HasSuffix(name, ".md")
		switch {
		case isLink:
			if ext := path.Ext(name); ext == ".md" || ext == "" {
				if strings.Count(child, "/")+1 > lim.MaxDepth {
					w.skip(child, fmt.Sprintf("deeper than %d", lim.MaxDepth))
				} else {
					w.skip(child, "symlink, not followed")
				}
			}
		case isDir:
			if strings.Count(child, "/")+1 > lim.MaxDepth {
				w.skip(child, fmt.Sprintf("deeper than %d", lim.MaxDepth))
				continue
			}
			if err := w.dir(child); err != nil {
				return err
			}
		case note:
			if err := w.note(de, child); err != nil {
				return err
			}
		}
	}
	return nil
}

func (w *walker) note(de fs.DirEntry, ref string) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	lim := w.s.Limits
	if strings.Count(ref, "/")+1 > lim.MaxDepth {
		w.skip(ref, fmt.Sprintf("deeper than %d", lim.MaxDepth))
		return nil
	}
	if !de.Type().IsRegular() {
		w.skip(ref, "not a regular file")
		return nil
	}
	info, err := de.Info()
	if err != nil {
		return nil // vanished
	}
	tooBig := "larger than " + mib(lim.MaxNoteBytes)
	if info.Size() > lim.MaxNoteBytes {
		w.skip(ref, tooBig)
		return nil
	}
	if len(w.next.Notes) >= lim.MaxNotes {
		w.skip(ref, fmt.Sprintf("over %d notes", lim.MaxNotes))
		return nil
	}
	ct, ino := statOf(info)
	rref := ref // file identity: the key and Entry.Ref stay the real relative path
	if e, ok := w.old.Notes[rref]; ok && w.sameProjects && e.Size == info.Size() && e.MtimeNS == info.ModTime().UnixNano() &&
		e.CtimeNS == ct && e.Inode == ino && e.Redactor == index.RedactorVersion && w.s.hasText(e.Key) {
		w.next.Notes[rref] = e
		w.unchanged++
		return nil
	}
	data, finfo, err := w.s.FS.ReadFileBeneath(w.s.Root.Resolved, ref, lim.MaxNoteBytes)
	if err != nil {
		if errors.Is(err, fsx.ErrTooLarge) {
			w.skip(ref, tooBig)
		} else {
			w.skip(ref, reason(err))
		}
		return nil
	}
	ct, ino = statOf(finfo)
	ids := make([]string, len(w.s.Projects))
	for i, p := range w.s.Projects {
		ids[i] = p.ID
	}
	n := ParseNote(ref, data, FileMeta{Size: finfo.Size(), Mtime: finfo.ModTime(), Ctime: time.Unix(0, ct), Inode: ino}, ids)
	text := index.Redact(indexedText(n))
	e := Entry{Ref: rref, Size: finfo.Size(), MtimeNS: finfo.ModTime().UnixNano(), CtimeNS: ct, Inode: ino,
		Redactor: index.RedactorVersion, Key: textKey(ref), Summary: redactSummary(n.Summary)}
	if err := w.s.writeText(e.Key, []byte(text)); err != nil {
		return err
	}
	w.next.Notes[rref] = e
	w.read++
	return nil
}

// indexedText is title, tags, anchor targets and body, one block per line.
func indexedText(n Note) string {
	targets := make([]string, len(n.Anchors))
	for i, a := range n.Anchors {
		targets[i] = a.Target
	}
	return strings.Join([]string{n.Title, strings.Join(n.Tags, " "), strings.Join(targets, " "), n.Body}, "\n")
}

// redactSummary redacts every free-text field: the manifest, like the text
// files, must never hold a secret a note contains.
func redactSummary(s Summary) Summary {
	r := index.Redact
	s.Title, s.Type, s.Project, s.Task, s.StaleWhy = r(s.Title), r(s.Type), r(s.Project), r(s.Task), r(s.StaleWhy)
	s.Tags = redactAll(s.Tags)
	s.Conversations = redactAll(s.Conversations)
	as := make([]AnchorState, len(s.Anchors))
	for i, a := range s.Anchors {
		a.Target, a.Symbol, a.Why = r(a.Target), r(a.Symbol), r(a.Why)
		as[i] = a
	}
	s.Anchors = as
	s.Parsed = nil
	return s
}

func redactAll(in []string) []string {
	out := make([]string, len(in))
	for i, v := range in {
		out[i] = index.Redact(v)
	}
	return out
}
