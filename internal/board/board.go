// Package board is the project board: per project a task list (todo,
// doing, done) and one Markdown notes file, kept under cairn's state
// directory as <state>/board/<key>.json and <state>/board/<key>.md (mode
// 0600, directory 0700). Every write is atomic, made under the board's
// flock, and handed to Store.Record (the CLI records it in the config
// history, so cairn undo reverts it).
//
// A board's key is the project id cairn groups conversations by: a
// declared project's id, else "~" and a hash of the repository root of an
// implicit project (KeyOf).
package board

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Task statuses.
const (
	Todo  = "todo"
	Doing = "doing"
	Done  = "done"
)

// Statuses are the task statuses in board order.
var Statuses = []string{Todo, Doing, Done}

// Limits.
const (
	MaxTitle = 200       // runes in a task title
	MaxNotes = 256 << 10 // bytes in a notes file
	MaxTasks = 5000      // tasks on one board
	// maxFile bounds the tasks file read.
	maxFile = 4 << 20
)

// Task is one item of a board. ID is short and unique per project (a
// number that is never reused); DoneAt is set while the task is done;
// Conv is an optional conversation id it belongs to.
type Task struct {
	ID      string     `json:"id"`
	Title   string     `json:"title"`
	Status  string     `json:"status"`
	Created time.Time  `json:"created"`
	Updated time.Time  `json:"updated"`
	DoneAt  *time.Time `json:"done_at,omitempty"`
	Conv    string     `json:"conv,omitempty"`
}

// File is a board's tasks file. Project is the declared id or, for an
// implicit project, its root (Root set too); Next is the number the next
// task gets.
type File struct {
	Version int    `json:"version"`
	Project string `json:"project"`
	Root    string `json:"root,omitempty"`
	Tasks   []Task `json:"tasks"`
	// Next is written after the tasks: an added task then changes only
	// the end of the file (its history record stays small, compact.go).
	Next int `json:"next"`
}

var keyRE = regexp.MustCompile(`^([a-z0-9][a-z0-9_-]{0,62}|~[0-9a-f]{16})$`)

// ValidKey reports whether key names a board file.
func ValidKey(key string) bool { return keyRE.MatchString(key) }

// KeyOf is the board key of a project: its id when declared (root ""),
// else "~" and the first 16 hex digits of the SHA-256 of its root, with
// symlinks resolved (when it exists), so the CLI (which resolves its
// directory) and the views (which take a conversation's recorded cwd)
// agree on the key.
func KeyOf(id, implicitRoot string) string {
	if implicitRoot == "" {
		return id
	}
	if real, err := filepath.EvalSymlinks(implicitRoot); err == nil {
		implicitRoot = real
	}
	sum := sha256.Sum256([]byte(implicitRoot))
	return "~" + hex.EncodeToString(sum[:8])
}

// CheckTitle refuses a title that is empty, holds a line break or a
// control character, or is longer than MaxTitle runes.
func CheckTitle(t string) error {
	if strings.TrimSpace(t) == "" {
		return errors.New("empty title")
	}
	if !utf8.ValidString(t) {
		return errors.New("title is not valid UTF-8")
	}
	for _, r := range t {
		if r == '\n' || r == '\r' {
			return errors.New("title must be one line")
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return errors.New("title holds a control character")
		}
	}
	if n := utf8.RuneCountInString(t); n > MaxTitle {
		return fmt.Errorf("title is %d characters; at most %d", n, MaxTitle)
	}
	return nil
}

// CheckNotes refuses notes over MaxNotes bytes, not valid UTF-8, or
// holding a NUL.
func CheckNotes(b []byte) error {
	if len(b) > MaxNotes {
		return fmt.Errorf("notes are %d bytes; at most %d (256 KiB)", len(b), MaxNotes)
	}
	if !utf8.Valid(b) {
		return errors.New("notes are not valid UTF-8")
	}
	if slices.Contains(b, 0) {
		return errors.New("notes hold a NUL byte")
	}
	return nil
}

// Rev is the revision of a notes text: the first 16 hex digits of its
// SHA-256. cairn note --stdin --base <rev> refuses to save over notes
// whose revision is no longer rev.
func Rev(notes []byte) string {
	sum := sha256.Sum256(notes)
	return hex.EncodeToString(sum[:8])
}

var revRE = regexp.MustCompile(`^[0-9a-f]{16}$`)

// ValidRev reports whether s has the form of a Rev.
func ValidRev(s string) bool { return revRE.MatchString(s) }

// NormID is a task id as typed ("#3", " 3") as stored ("3").
func NormID(id string) string { return strings.TrimPrefix(strings.TrimSpace(id), "#") }

// Find is the task with id, or an error naming it. An id that is on the
// board more than once (a hand-edited file) is refused: which one was
// meant cannot be told.
func (f *File) Find(id string) (*Task, error) {
	id = NormID(id)
	var hit *Task
	n := 0
	for i := range f.Tasks {
		if f.Tasks[i].ID == id {
			hit, n = &f.Tasks[i], n+1
		}
	}
	switch n {
	case 0:
		return nil, fmt.Errorf("no task %s on board %s", id, f.Project)
	case 1:
		return hit, nil
	}
	return nil, fmt.Errorf("task id %s is on board %s more than once (the file was edited by hand); give each task its own id in the board file first", id, f.Project)
}

// Has reports whether the board has a task with id (once or more).
func (f *File) Has(id string) bool {
	id = NormID(id)
	return slices.ContainsFunc(f.Tasks, func(t Task) bool { return t.ID == id })
}

// Add appends a todo with title (trimmed) and the optional conversation.
func (f *File) Add(title, conv string, now time.Time) (Task, error) {
	title = strings.TrimSpace(title)
	if err := CheckTitle(title); err != nil {
		return Task{}, err
	}
	if len(f.Tasks) >= MaxTasks {
		return Task{}, fmt.Errorf("board %s has %d tasks; remove some first", f.Project, MaxTasks)
	}
	if f.Next < 1 {
		f.Next = 1
	}
	for _, t := range f.Tasks { // a hand-edited file: never reuse an id
		if n, err := strconv.Atoi(t.ID); err == nil && n >= f.Next {
			f.Next = n + 1
		}
	}
	t := Task{ID: strconv.Itoa(f.Next), Title: title, Status: Todo, Created: now, Updated: now, Conv: conv}
	f.Next++
	f.Tasks = append(f.Tasks, t)
	return t, nil
}

// SetStatus moves task id to status; done records when.
func (f *File) SetStatus(id, status string, now time.Time) (Task, error) {
	if !slices.Contains(Statuses, status) {
		return Task{}, fmt.Errorf("unknown status %q", status)
	}
	t, err := f.Find(id)
	if err != nil {
		return Task{}, err
	}
	if t.Status == status {
		return *t, fmt.Errorf("task %s is %s already", t.ID, status)
	}
	t.Status, t.Updated = status, now
	t.DoneAt = nil
	if status == Done {
		at := now
		t.DoneAt = &at
	}
	return *t, nil
}

// Edit sets task id's title.
func (f *File) Edit(id, title string, now time.Time) (Task, error) {
	title = strings.TrimSpace(title)
	if err := CheckTitle(title); err != nil {
		return Task{}, err
	}
	t, err := f.Find(id)
	if err != nil {
		return Task{}, err
	}
	t.Title, t.Updated = title, now
	return *t, nil
}

// Remove deletes task id (cairn undo brings it back).
func (f *File) Remove(id string) (Task, error) {
	t, err := f.Find(id)
	if err != nil {
		return Task{}, err
	}
	old := *t
	f.Tasks = slices.DeleteFunc(f.Tasks, func(x Task) bool { return x.ID == old.ID })
	return old, nil
}

// Open counts the tasks not done.
func (f File) Open() int {
	n := 0
	for _, t := range f.Tasks {
		if t.Status != Done {
			n++
		}
	}
	return n
}

// Summary is a board at a glance: what is in progress, what comes next
// (todos, oldest first, at most next), the last done (newest first, at
// most last) and the counts.
type Summary struct {
	Doing, Next, Done []Task
	Open, Todo, All   int
}

// Summarize is f at a glance.
func Summarize(f File, next, last int) Summary {
	s := Summary{All: len(f.Tasks)}
	var done []Task
	for _, t := range f.Tasks {
		switch t.Status {
		case Doing:
			s.Doing = append(s.Doing, t)
		case Done:
			done = append(done, t)
		default:
			s.Todo++
			if len(s.Next) < next {
				s.Next = append(s.Next, t)
			}
		}
	}
	s.Open = s.Todo + len(s.Doing)
	slices.SortStableFunc(done, func(a, b Task) int { return doneAt(b).Compare(doneAt(a)) })
	s.Done = done[:min(len(done), last)]
	return s
}

func doneAt(t Task) time.Time {
	if t.DoneAt != nil {
		return *t.DoneAt
	}
	return t.Updated
}

// decode reads a tasks file; a missing file is an empty board.
func decode(b []byte, key string) (File, error) {
	var f File
	if len(b) == 0 {
		return File{Version: 1, Project: key, Next: 1}, nil
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return File{}, fmt.Errorf("board %s: %w", key, err)
	}
	if f.Tasks == nil {
		f.Tasks = []Task{}
	}
	return f, nil
}

func encode(f File) ([]byte, error) {
	if f.Tasks == nil {
		f.Tasks = []Task{}
	}
	f.Version = 1
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// Retitle is tasks file data with its project set to project (a renamed
// declared project's board).
func Retitle(data []byte, key, project string) ([]byte, error) {
	f, err := decode(data, key)
	if err != nil {
		return nil, err
	}
	f.Project = project
	return encode(f)
}
