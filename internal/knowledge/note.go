package knowledge

import (
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/fsx"
)

// Note types. Unknown values in foreign notes are kept as written.
const (
	TypeDecision = "decision"
	TypeRunbook  = "runbook"
	TypeHowTo    = "how-to"
	TypeRecord   = "record"
	TypeIncident = "incident"
	TypeNote     = "note"
)

// AnchorState is an anchor as shown to surfaces. State is empty until the
// staleness pass evaluates it; the reader itself only reports "unknown" for
// anchors that cannot be evaluated (no baseline, unreadable).
type AnchorState struct {
	Target string `json:"target"`
	Lines  []int  `json:"lines,omitempty"`
	Symbol string `json:"symbol,omitempty"`
	Commit string `json:"commit"`
	Object string `json:"object"`
	State  string `json:"state"`
	Why    string `json:"why,omitempty"`
	// unreadable marks an anchor line that did not parse (no Parsed entry).
	unreadable bool
}

// Summary is a note without its body.
type Summary struct {
	ID            *string       `json:"id"`
	Ref           string        `json:"ref"`
	Managed       bool          `json:"managed"`
	Title         string        `json:"title"`
	Type          string        `json:"type"`
	Project       string        `json:"project"`
	Tags          []string      `json:"tags"`
	Task          string        `json:"task"`
	Conversations []string      `json:"conversations"`
	Anchors       []AnchorState `json:"anchors"`
	Stale         bool          `json:"stale"`
	StaleWhy      string        `json:"stale_why"`
	ArchivedAt    *time.Time    `json:"archived_at"`
	Created       time.Time     `json:"created"`
	Updated       time.Time     `json:"updated"`
	Parsed        []Anchor      `json:"-"`
}

// Note is a summary plus the decoded body.
type Note struct {
	Summary
	Body string `json:"body"`
}

// Hit is a search result.
type Hit struct {
	Summary
	Snippet string `json:"snippet"`
}

// FileMeta is what the caller knows about the file besides its bytes.
type FileMeta struct {
	Size         int64
	Mtime, Ctime time.Time
	Inode        uint64
}

// NormRef cleans a note reference relative to the root and adds ".md".
func NormRef(ref string) (string, error) {
	if err := fsx.CleanRel(ref); err != nil {
		return "", err
	}
	if !strings.HasSuffix(ref, ".md") {
		ref += ".md"
	}
	return ref, nil
}

// ValidNoteID reports whether s can be a note id.
func ValidNoteID(s string) bool { return conv.ValidID(s) }

func isULID(s string) bool {
	if len(s) != 26 || s[0] > '7' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'A' || c > 'Z' || c == 'I' || c == 'L' || c == 'O' || c == 'U') {
			return false
		}
	}
	return true
}

func decodeBody(b []byte) string {
	if !utf8.Valid(b) {
		var sb strings.Builder
		for len(b) > 0 {
			r, n := utf8.DecodeRune(b)
			if r == utf8.RuneError && n == 1 {
				sb.WriteRune(utf8.RuneError)
			} else {
				sb.Write(b[:n])
			}
			b = b[n:]
		}
		return strings.ReplaceAll(sb.String(), "\r\n", "\n")
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

func firstHeading(body string) string {
	fence := false
	for _, l := range strings.Split(body, "\n") {
		if strings.HasPrefix(l, "```") || strings.HasPrefix(l, "~~~") {
			fence = !fence
			continue
		}
		if !fence && strings.HasPrefix(l, "# ") {
			if t := strings.TrimSpace(l[2:]); t != "" {
				return t
			}
		}
	}
	return ""
}

func scalar(f Frontmatter, name string) string {
	v, ok := f.Get(name)
	if !ok || v.IsList {
		return ""
	}
	return v.Scalar
}

func list(f Frontmatter, name string) []string {
	v, ok := f.Get(name)
	if !ok {
		return nil
	}
	if v.IsList {
		return v.List
	}
	if v.Scalar == "" {
		return nil
	}
	return []string{v.Scalar}
}

func parseTime(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil
}

func tagsOf(f Frontmatter) []string {
	v, ok := f.Get("tags")
	out := []string{}
	if !ok {
		return out
	}
	items := v.List
	if !v.IsList {
		items = strings.FieldsFunc(v.Scalar, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
	}
	for _, t := range items {
		t = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(t), "#"))
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

// ParseNote builds the note for ref from its bytes. It never fails; anything
// unreadable degrades to defaults or to an "unknown" anchor.
func ParseNote(ref string, data []byte, m FileMeta, projects []string) Note {
	fm := ParseFrontmatter(data)
	n := Note{Body: decodeBody(data[fm.BodyOffset:])}
	s := &n.Summary
	s.Ref = ref
	s.Tags = []string{}
	s.Conversations = []string{}
	s.Anchors = []AnchorState{}

	legacy := false
	if v, ok := fm.Get("cairn"); ok && !v.IsList && v.Scalar == "1" {
		s.Managed = true
	} else if _, hasCairn := fm.Get("cairn"); !hasCairn {
		_, hasAnchors := fm.Get("anchors")
		if hasAnchors && isULID(scalar(fm, "task")) {
			legacy = true
			s.Managed = true
		}
	}

	if s.Managed && !legacy {
		if id := scalar(fm, "id"); ValidNoteID(id) {
			s.ID = &id
		}
	}

	s.Title = scalar(fm, "title")
	if s.Title == "" {
		s.Title = firstHeading(n.Body)
	}
	if s.Title == "" {
		s.Title = strings.TrimSuffix(path.Base(ref), ".md")
	}

	s.Type = scalar(fm, "type")
	if legacy {
		s.Type = TypeRecord
	} else if s.Type == "" {
		s.Type = TypeNote
	}

	s.Project = scalar(fm, "project")
	if s.Project == "" {
		if i := strings.IndexByte(ref, '/'); i > 0 {
			for _, p := range projects {
				if p == ref[:i] {
					s.Project = p
					break
				}
			}
		}
	}

	s.Tags = tagsOf(fm)
	s.Created, s.Updated = m.Mtime, m.Mtime
	if t, ok := parseTime(scalar(fm, "created")); ok {
		s.Created = t
	}
	if t, ok := parseTime(scalar(fm, "updated")); ok {
		s.Updated = t
	}

	if s.Managed {
		s.Task = scalar(fm, "task")
		if c := list(fm, "conversations"); c != nil {
			s.Conversations = c
		}
		if v := scalar(fm, "archived"); v != "" && v != "false" {
			t, ok := parseTime(v)
			if !ok {
				t = m.Mtime
			}
			s.ArchivedAt = &t
		}
		for _, line := range list(fm, "anchors") {
			a, err := ParseAnchor(line)
			if err != nil {
				s.Anchors = append(s.Anchors, AnchorState{Target: line, State: "unknown", Why: "unreadable anchor", unreadable: true})
				continue
			}
			s.Parsed = append(s.Parsed, a)
			st := AnchorState{Target: a.Target(), Symbol: a.Symbol, Commit: a.Commit, Object: a.Object}
			if a.Start > 0 {
				end := a.End
				if end == 0 {
					end = a.Start
				}
				st.Lines = []int{a.Start, end}
			}
			if a.Commit == "" && a.Object == "" && a.SHA256 == "" {
				st.State, st.Why = "unknown", "no baseline"
			}
			s.Anchors = append(s.Anchors, st)
		}
	}
	return n
}
