package index

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"golang.org/x/sys/unix"

	"github.com/mrqwer/cairn/internal/agents"
	"github.com/mrqwer/cairn/internal/agents/adapter"
	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/fsx"
)

// importHead is about how much of a transcript import reads: the session
// id, cwd and start time are on the first lines. A parser with ParseHead
// finishes the line it is in (a long first line is still read, bounded per
// line), others are cut at this size.
const importHead = 1 << 20

// headParser is a Parser that can stop once it has read limit bytes and
// knows the conversation's identity.
type headParser interface {
	ParseHead(r io.Reader, limit int64) (Transcript, error)
}

// ImportOptions tune Import. Home expands "~/" in locators; Tool limits the
// import to one tool; DryRun records nothing; ProjectOf maps a transcript's
// working directory to a project id ("" for none).
type ImportOptions struct {
	Home      string
	Tool      string
	DryRun    bool
	ProjectOf func(cwd string) string
	// Progress, when set, makes the import record in batches of
	// ImportBatch, newest transcripts first, and is called after each
	// batch is written (so a view shows the first rows at once).
	Progress func(ImportProgress)
}

// ImportBatch is how many records an import with Progress writes at once.
const ImportBatch = 32

// ImportProgress is how far an import is: Done of Total new transcripts
// read, Total split by tool.
type ImportProgress struct {
	Done, Total int
	ByTool      map[string]int
}

// ImportReport lists the records created (or, on a dry run, that would be),
// how many transcripts were already recorded, and what was skipped.
type ImportReport struct {
	Created  []conv.Conversation `json:"created"`
	Existing int                 `json:"existing"`
	Skipped  []Skip              `json:"skipped"`
	// Named and Reassigned are the names and project moves the import
	// made, by conversation id (the cli fills them).
	Named      map[string]string      `json:"named,omitempty"`
	Reassigned map[string]ProjectMove `json:"reassigned,omitempty"`
}

// ProjectMove is a conversation's project before and after an import
// re-derived it ("" is none).
type ProjectMove struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Import adopts the existing conversations of every adapter with a
// history.locator and a known parser: the locator is globbed and a record
// is created for each native id not yet recorded for that tool (removed
// conversations included), unnamed, in state stopped (so opening it
// resumes rather than starts), under the project whose root holds its
// working directory. It writes conversation records only, never desired
// state (R2), and is idempotent; concurrent imports cannot duplicate a
// record. Unusable file names, symlinks, unreadable or foreign files and
// unknown parsers are reported in Skipped, never fatal.
func Import(ctx context.Context, root fsx.Root, adapters []adapter.Adapter, store conv.Store, opt ImportOptions) (ImportReport, error) {
	rep := ImportReport{Created: []conv.Conversation{}, Skipped: []Skip{}}
	parsers := Parsers()
	type todo struct {
		a     adapter.Adapter
		p     Parser
		path  string
		id    string
		mtime time.Time
	}
	var todos []todo
	byTool := map[string]int{}
	for _, a := range adapters {
		if opt.Tool != "" && a.Name != opt.Tool {
			continue
		}
		if a.History.Locator == "" {
			continue // the tool keeps no transcripts cairn can find
		}
		p, err := ParserFor(parsers, a.History.Parser)
		if err != nil {
			rep.Skipped = append(rep.Skipped, Skip{Path: "tool " + a.Name, Reason: err.Error()})
			continue
		}
		if !strings.Contains(a.History.Locator, "{native_id}") {
			rep.Skipped = append(rep.Skipped, Skip{Path: "tool " + a.Name, Reason: "history.locator must name {native_id}"})
			continue
		}
		pat, err := agents.LocatorGlob(a, opt.Home)
		if err != nil {
			rep.Skipped = append(rep.Skipped, Skip{Path: "tool " + a.Name, Reason: err.Error()})
			continue
		}
		matches, err := filepath.Glob(root.Path(pat))
		if err != nil {
			rep.Skipped = append(rep.Skipped, Skip{Path: "tool " + a.Name, Reason: err.Error()})
			continue
		}
		sort.Strings(matches)
		known, err := store.NativeIDs(a.Name)
		if err != nil {
			return rep, err
		}
		for _, path := range matches {
			id := agents.NativeIDFromPath(a, path)
			if !agents.ValidNativeID(id) {
				rep.Skipped = append(rep.Skipped, Skip{Path: path, Reason: "file name holds no usable native id"})
				continue
			}
			if known[id] {
				rep.Existing++
				continue
			}
			known[id] = true
			t := todo{a: a, p: p, path: path, id: id}
			if opt.Progress != nil {
				if fi, err := os.Lstat(path); err == nil {
					t.mtime = fi.ModTime()
				}
			}
			todos = append(todos, t)
			byTool[a.Name]++
		}
	}
	batch := len(todos)
	if opt.Progress != nil {
		// Newest first: the conversations a user looks for come in the
		// first batch.
		sort.SliceStable(todos, func(i, j int) bool { return todos[i].mtime.After(todos[j].mtime) })
		batch = ImportBatch
	}
	for start := 0; start < len(todos); start += batch {
		var cands []conv.Conversation
		end := min(start+batch, len(todos))
		for _, t := range todos[start:end] {
			if err := ctx.Err(); err != nil {
				return rep, err
			}
			c, err := importOne(t.a, t.p, t.path, t.id, opt)
			if err != nil {
				rep.Skipped = append(rep.Skipped, Skip{Path: t.path, Reason: err.Error()})
				continue
			}
			cands = append(cands, c)
		}
		if opt.DryRun {
			rep.Created = append(rep.Created, cands...)
		} else {
			added, err := store.InsertNew(cands)
			if err != nil {
				return rep, err
			}
			rep.Created = append(rep.Created, added...)
			// Recorded by a concurrent import in the meantime.
			rep.Existing += len(cands) - len(added)
		}
		if opt.Progress != nil {
			opt.Progress(ImportProgress{Done: end, Total: len(todos), ByTool: byTool})
		}
	}
	return rep, nil
}

// readHead parses the head of the transcript at path (a regular file, not
// a symlink) with p.
func readHead(p Parser, path string) (Transcript, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if errors.Is(err, unix.ELOOP) {
		return Transcript{}, nil, errors.New("not a regular file (symlink)")
	}
	if err != nil {
		return Transcript{}, nil, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return Transcript{}, nil, err
	}
	if !fi.Mode().IsRegular() {
		return Transcript{}, nil, errors.New("not a regular file")
	}
	var tr Transcript
	if fp, ok := p.(FileParser); ok {
		tr, err = fp.ParseFile(f, path, importHead)
	} else if hp, ok := p.(headParser); ok {
		tr, err = hp.ParseHead(f, importHead)
	} else {
		tr, err = p.Parse(io.LimitReader(f, importHead))
	}
	if err != nil {
		return Transcript{}, nil, fmt.Errorf("%s: %w", p.Name(), err)
	}
	return tr, fi, nil
}

// importOne builds the record of one transcript from its head.
func importOne(a adapter.Adapter, p Parser, path, nativeID string, opt ImportOptions) (conv.Conversation, error) {
	tr, fi, err := readHead(p, path)
	if err != nil {
		return conv.Conversation{}, err
	}
	started, last := tr.StartedAt, tr.EndedAt
	if started.IsZero() {
		started = fi.ModTime()
	}
	if fi.Size() > importHead || last.IsZero() {
		last = fi.ModTime() // the end of a long transcript was not read
	}
	cwd := cleanCwd(tr.Cwd)
	project := ""
	if cwd != "" && opt.ProjectOf != nil {
		project = opt.ProjectOf(cwd)
	}
	return conv.Conversation{
		ID:               conv.NewID(started, nil),
		Tool:             a.Name,
		NativeID:         nativeID,
		Project:          project,
		Cwd:              cwd,
		State:            conv.StateStopped,
		StateSource:      conv.SourceNative,
		TranscriptRef:    path,
		TranscriptParser: p.Name(),
		CreatedAt:        started.UTC(),
		LastActivityAt:   last.UTC(),
	}, nil
}

// cleanCwd keeps a transcript's working directory only when it is a clean
// absolute path without control characters: it is untrusted file content
// and later becomes a pane's directory.
func cleanCwd(s string) string {
	if s == "" || !filepath.IsAbs(s) || len(s) > 4096 || filepath.Clean(s) != s {
		return ""
	}
	if strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return ""
	}
	return s
}
