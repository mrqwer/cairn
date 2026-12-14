package index

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/internal/agents"
	"golang.org/x/sys/unix"
)

const agyHistory1 = "agy-history@1"

// FileParser is a Parser whose conversation also has files next to the
// one the locator names. ParseFile reads f (at path) and those files, at
// most limit bytes of each.
type FileParser interface {
	ParseFile(f *os.File, path string, limit int64) (Transcript, error)
}

// agyParser reads agy (Antigravity CLI) conversations. Each one has a
// directory brain/<id>/.system_generated/logs/ holding transcript.jsonl
// and transcript_full.jsonl: one JSON object per line, a step
// {"step_index", "source", "type", "status", "created_at", "content",
// "thinking", "tool_calls", "truncated_fields"}. The two files hold
// windows of the steps that overlap but neither always contains the
// other, so ParseFile reads both and keeps each step once (its untruncated
// copy when one file cut its content). Only USER_INPUT text (the
// <USER_REQUEST> element, without the metadata and settings agy adds) and
// PLANNER_RESPONSE content are kept: thinking, tool calls and their
// output, ephemeral and system messages, the subagent messages agy injects
// as a response and unknown steps never reach the index. The transcript
// names no working directory: ParseFile takes it from the prompt history
// beside brain/ (history.jsonl, "workspace" of the conversation's rows),
// else from cache/last_conversations.json (directory -> id).
type agyParser struct{}

func (agyParser) Name() string { return agyHistory1 }

func (agyParser) Parse(r io.Reader) (Transcript, error) {
	steps, skipped, err := agySteps(r)
	if err != nil {
		return Transcript{}, err
	}
	tr := agyTranscript(steps)
	tr.Skipped = skipped
	return tr, nil
}

// TailParser is a Parser that reads the end of a transcript together with
// the files read with it. ParseTail parses the last w bytes of each (a
// window starting inside a file drops its partial first line); whole
// reports whether every file was read from its start.
type TailParser interface {
	ParseTail(path string, w int64) (tr Transcript, whole bool, err error)
}

// SiblingParser is a Parser that also reads files beside the transcript;
// a change to any of them changes the conversation.
type SiblingParser interface {
	Siblings(path string) []string
}

func (agyParser) Siblings(path string) []string {
	return []string{filepath.Join(filepath.Dir(path), "transcript_full.jsonl")}
}

// agyTailSteps reads the last w bytes of the file at path.
func agyTailSteps(path string, w int64) (steps []agyStep, whole bool, err error) {
	f, err := openRegular(path)
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, true, err
	}
	off := max(fi.Size()-w, 0)
	buf := make([]byte, fi.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && !errors.Is(err, io.EOF) {
		return nil, false, err
	}
	if off > 0 {
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			return nil, false, nil
		}
		buf = buf[i+1:]
	}
	steps, _, err = agySteps(bytes.NewReader(buf))
	if errors.Is(err, ErrNoTranscript) {
		err = nil
	}
	return steps, off == 0, err
}

func (p agyParser) ParseTail(path string, w int64) (Transcript, bool, error) {
	steps, whole, err := agyTailSteps(path, w)
	if err != nil {
		return Transcript{}, whole, err
	}
	for _, sib := range p.Siblings(path) {
		more, wh, err := agyTailSteps(sib, w)
		if err != nil {
			continue // missing or unreadable: the main file alone
		}
		whole = whole && wh
		steps = mergeAgySteps(more, steps)
	}
	return agyTranscript(steps), whole, nil
}

func (agyParser) ParseFile(f *os.File, path string, limit int64) (Transcript, error) {
	steps, skipped, err := agySteps(io.LimitReader(f, limit))
	if err != nil {
		return Transcript{}, err
	}
	logs := filepath.Dir(path)
	if fr, err := openRegular(filepath.Join(logs, "transcript_full.jsonl")); err == nil {
		full, _, ferr := agySteps(io.LimitReader(fr, limit))
		_ = fr.Close()
		if ferr == nil {
			steps = mergeAgySteps(full, steps)
		}
	}
	tr := agyTranscript(steps)
	tr.Skipped = skipped
	brain := filepath.Dir(filepath.Dir(filepath.Dir(logs)))
	if filepath.Base(brain) == "brain" {
		id := filepath.Base(filepath.Dir(filepath.Dir(logs)))
		home := filepath.Dir(brain)
		tr.Cwd = agyWorkspace(filepath.Join(home, "history.jsonl"), id)
		if tr.Cwd == "" {
			tr.Cwd = agyLastConversation(filepath.Join(home, "cache", "last_conversations.json"), id)
		}
		tr.NativeID = id
	}
	return tr, nil
}

type agyStep struct {
	Index     *int64   `json:"step_index"`
	Type      string   `json:"type"`
	CreatedAt string   `json:"created_at"`
	Content   string   `json:"content"`
	Truncated []string `json:"truncated_fields"`
}

func (s agyStep) key() string {
	return s.Type + "\x00" + s.CreatedAt + "\x00" + strconv.FormatInt(*s.Index, 10)
}

func (s agyStep) cut() bool {
	for _, f := range s.Truncated {
		if f == "content" {
			return true
		}
	}
	return false
}

// agyHeadTime is the time of a line too long to decode.
var agyHeadTime = regexp.MustCompile(`"created_at":"([^"\\]*)"`)

// agySteps reads the steps of one file; skipped counts unreadable lines.
// A file without one step is ErrNoTranscript.
func agySteps(r io.Reader) (steps []agyStep, skipped int, err error) {
	valid := 0
	err = eachLine(newDataURLDropper(r), MaxLine, func(b []byte, tooLong bool, edge []byte) bool {
		if tooLong {
			skipped++
			head, _, _ := bytes.Cut(edge, []byte("\n"))
			if m := agyHeadTime.FindSubmatch(head); m != nil && bytes.Contains(head, []byte(`"step_index"`)) {
				valid++
				steps = append(steps, agyStep{Index: new(int64), CreatedAt: string(m[1])})
			}
			return true
		}
		b = bytes.TrimSpace(b)
		if len(b) == 0 {
			return true
		}
		var s agyStep
		if json.Unmarshal(b, &s) != nil || s.Index == nil || s.Type == "" {
			skipped++
			return true
		}
		valid++
		steps = append(steps, s)
		return true
	})
	if err != nil {
		return nil, skipped, err
	}
	if valid == 0 {
		return nil, skipped, ErrNoTranscript
	}
	return steps, skipped, nil
}

// mergeAgySteps is the union of two step lists in time then step order, each step
// once, its uncut copy preferred.
func mergeAgySteps(a, b []agyStep) []agyStep {
	pos := map[string]int{}
	var out []agyStep
	for _, list := range [][]agyStep{a, b} {
		for _, s := range list {
			if s.Type == "" {
				out = append(out, s) // a time only
				continue
			}
			k := s.key()
			if i, ok := pos[k]; ok {
				if out[i].cut() && !s.cut() {
					out[i] = s
				}
				continue
			}
			pos[k] = len(out)
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return *out[i].Index < *out[j].Index // created_at has whole seconds
	})
	return out
}

// agyInjectedResponse starts a message agy passes to the model as its own
// response (a subagent's report).
const agyInjectedResponse = "The following is a <SYSTEM_MESSAGE> not actually sent by the user."

var (
	agyRequest  = regexp.MustCompile(`(?s)<USER_REQUEST>(.*?)</USER_REQUEST>`)
	agyMetadata = regexp.MustCompile(`(?s)<(ADDITIONAL_METADATA|USER_SETTINGS_CHANGE)>.*?</(ADDITIONAL_METADATA|USER_SETTINGS_CHANGE)>`)
)

// agyUserText is the user's text of a USER_INPUT step: its
// <USER_REQUEST> elements, or without them the content less the elements
// agy adds.
func agyUserText(c string) string {
	if ms := agyRequest.FindAllStringSubmatch(c, -1); ms != nil {
		var out []string
		for _, m := range ms {
			if t := strings.TrimSpace(m[1]); t != "" {
				out = append(out, t)
			}
		}
		return strings.Join(out, "\n")
	}
	return strings.TrimSpace(agyMetadata.ReplaceAllString(c, ""))
}

func agyTranscript(steps []agyStep) Transcript {
	var tr Transcript
	text := 0
	for _, s := range steps {
		at, _ := time.Parse(time.RFC3339Nano, s.CreatedAt)
		tr.noteTime(at)
		var role, t string
		switch s.Type {
		case "USER_INPUT":
			role, t = "user", agyUserText(s.Content)
		case "PLANNER_RESPONSE":
			role, t = "assistant", strings.TrimSpace(s.Content)
			if strings.HasPrefix(t, agyInjectedResponse) {
				t = ""
			}
		}
		if t == "" {
			continue
		}
		if tr.FirstPrompt == "" && role == "user" {
			tr.FirstPrompt = agents.RealPrompt(t)
		}
		if text+len(t) > MaxText {
			tr.Truncated = true
			continue
		}
		text += len(t)
		tr.Messages = append(tr.Messages, Message{Role: role, Text: t, At: at})
	}
	return tr
}

// agyMaxSide bounds what is read of the prompt history and the cache.
const agyMaxSide = 64 << 20

// openRegular opens path read-only if it is a regular file (not a link).
func openRegular(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, errors.New("not a regular file")
	}
	return f, nil
}

// agyWorkspace is the last "workspace" of id's rows in history.jsonl.
func agyWorkspace(path, id string) string {
	f, err := openRegular(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	cwd := ""
	_ = eachLine(io.LimitReader(f, agyMaxSide), MaxLine, func(b []byte, tooLong bool, _ []byte) bool {
		if tooLong || !bytes.Contains(b, []byte(id)) {
			return true
		}
		var row struct {
			ConversationID string `json:"conversationId"`
			Workspace      string `json:"workspace"`
		}
		if json.Unmarshal(b, &row) == nil && row.ConversationID == id && row.Workspace != "" {
			cwd = row.Workspace
		}
		return true
	})
	return cwd
}

// agyLastConversation is the directory whose last conversation is id.
func agyLastConversation(path, id string) string {
	f, err := openRegular(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	var m map[string]string
	if json.NewDecoder(io.LimitReader(f, agyMaxSide)).Decode(&m) != nil {
		return ""
	}
	var dirs []string
	for d, v := range m {
		if v == id {
			dirs = append(dirs, d)
		}
	}
	if len(dirs) != 1 {
		return "" // unknown or ambiguous
	}
	return dirs[0]
}
