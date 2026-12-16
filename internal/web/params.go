package web

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/knowledge"
	"github.com/mrqwer/cairn/v3/internal/rev"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/workspace"
)

// ParamKind is the type of an action parameter: what it is checked as.
type ParamKind int

// Parameter kinds (spec §8.4).
const (
	// ParamProject is an existing project id (view.CheckID).
	ParamProject ParamKind = iota
	// ParamTask is an existing task's slug (view.CheckID).
	ParamTask
	// ParamConv is an existing conversation's exact id: no name or prefix,
	// so the preview and the run cannot resolve it differently.
	ParamConv
	// ParamNote is an existing note ref (knowledge.NormRef).
	ParamNote
	// ParamItem is a config hub item (confighub.ParseRef).
	ParamItem
	// ParamEvent is a history event id: six digits.
	ParamEvent
	// ParamTitle is free text of 1–200 runes on one line; it is passed
	// after "--", so it may start with "-" and hold "/".
	ParamTitle
	// ParamChoice is one of the spec's Choices.
	ParamChoice
	// ParamConvs is 1–maxConvs exact conversation ids, separated by
	// commas, each once.
	ParamConvs
	// ParamSlug is a tool or account name (view.CheckID); the command
	// checks that it exists.
	ParamSlug
	// ParamRev is 1–maxConvs revisions (rev.Valid: lowercase hex),
	// separated by commas: those the page showed (view.WebAction).
	ParamRev
)

// maxConvs bounds the conversations one bulk action names.
const maxConvs = 500

// ParamSpec is one parameter an action takes.
type ParamSpec struct {
	Name     string
	Kind     ParamKind
	Optional bool
	Choices  []string
	// None lets a project parameter be "none" (no project).
	None bool
}

// MissingError is ValidateParams' answer when every parameter given is
// valid but required ones are absent: a page asks for them (a form).
type MissingError struct{ Names []string }

func (e *MissingError) Error() string {
	return "missing " + strings.Join(e.Names, ", ")
}

var eventRE = regexp.MustCompile(`^[0-9]{6}$`)

// ValidateParams checks q, the whole query or form of an action (nothing
// else in it), against spec and returns the parameters as the action is
// built from them (a note ref normalised, a title as one safe line).
// Refused (400): a key spec does not take, a repeated key, an empty value,
// a value with a control, escape or bidi character or invalid UTF-8, a
// value starting with "-" or holding "/" (titles excepted, and note refs,
// which are paths below the notes root that NormRef confines), and a
// value its kind rejects: a project or task that is not a valid id or
// does not exist, a conversation that is not an exact existing id, a note
// that does not exist, an item that does not parse, an event that is not
// six digits, a title not 1–200 runes, a choice not in the list. When the
// only fault is a required parameter absent, the error is *MissingError.
func ValidateParams(ctx context.Context, spec ActionSpec, q url.Values, src view.Source) (map[string]string, error) {
	byName := map[string]ParamSpec{}
	for _, ps := range spec.Params {
		byName[ps.Name] = ps
	}
	names := make([]string, 0, len(q))
	for k := range q {
		names = append(names, k)
	}
	slices.Sort(names)
	out := map[string]string{}
	for _, k := range names {
		ps, ok := byName[k]
		if !ok {
			return nil, errors.New(view.WebBadParam(ui.SafeLine(k), "this action does not take it"))
		}
		vs := q[k]
		if len(vs) != 1 {
			return nil, errors.New(view.WebBadParam(k, "given more than once"))
		}
		v, err := checkParam(ctx, ps, vs[0], src)
		if err != nil {
			return nil, errors.New(view.WebBadParam(k, err.Error()))
		}
		out[k] = v
	}
	var missing []string
	for _, ps := range spec.Params {
		if _, ok := out[ps.Name]; !ok && !ps.Optional {
			missing = append(missing, ps.Name)
		}
	}
	if len(missing) > 0 {
		return out, &MissingError{Names: missing}
	}
	return out, nil
}

// checkParam is value v of ps as the action takes it, or why it is
// refused.
func checkParam(ctx context.Context, ps ParamSpec, v string, src view.Source) (string, error) {
	if v == "" {
		return "", errors.New("empty")
	}
	if !utf8.ValidString(v) || ui.SafeText(v) != v || strings.ContainsAny(v, "\n\t") {
		return "", errors.New("holds a control character")
	}
	if ps.Kind == ParamTitle {
		t := ui.SafeLine(v)
		if n := utf8.RuneCountInString(t); n < 1 || n > view.MaxTitle {
			return "", fmt.Errorf("want 1 to %d characters", view.MaxTitle)
		}
		return t, nil
	}
	if strings.HasPrefix(v, "-") {
		return "", errors.New("starts with -")
	}
	if ps.Kind != ParamNote && strings.Contains(v, "/") {
		return "", errors.New("holds /")
	}
	switch ps.Kind {
	case ParamProject:
		if ps.None && v == "none" {
			return v, nil
		}
		if err := view.CheckID(v); err != nil {
			return "", err
		}
		d, err := src.Workspace(ctx)
		if err != nil {
			return "", err
		}
		if d.WS == nil || !slices.ContainsFunc(d.WS.Projects, func(p workspace.Project) bool { return p.ID == v }) {
			return "", errors.New("no such project")
		}
	case ParamTask:
		if err := view.CheckID(v); err != nil {
			return "", errors.New("invalid task slug")
		}
		d, err := src.Tasks(ctx)
		if err != nil {
			return "", err
		}
		if !slices.ContainsFunc(d.Tasks, func(t task.Task) bool { return t.Slug == v }) {
			return "", errors.New("no such task")
		}
	case ParamConv:
		d, err := src.Tasks(ctx)
		if err != nil {
			return "", err
		}
		if !slices.ContainsFunc(d.Convs, func(c conv.Conversation) bool { return c.ID == v }) {
			return "", errors.New("no conversation has exactly this id")
		}
	case ParamConvs:
		ids := strings.Split(v, ",")
		if len(ids) > maxConvs {
			return "", fmt.Errorf("at most %d conversations", maxConvs)
		}
		d, err := src.Tasks(ctx)
		if err != nil {
			return "", err
		}
		seen := map[string]bool{}
		for _, id := range ids {
			if id == "" || seen[id] || strings.HasPrefix(id, "-") ||
				!slices.ContainsFunc(d.Convs, func(c conv.Conversation) bool { return c.ID == id }) {
				return "", errors.New("want exact conversation ids, each once, separated by commas")
			}
			seen[id] = true
		}
	case ParamNote:
		ref, err := knowledge.NormRef(v)
		if err != nil {
			return "", err
		}
		if _, err := src.Note(ctx, ref); err != nil {
			return "", errors.New("no such note")
		}
		return ref, nil
	case ParamItem:
		if _, err := confighub.ParseRef(v); err != nil {
			return "", err
		}
	case ParamEvent:
		if !eventRE.MatchString(v) {
			return "", errors.New("want six digits")
		}
	case ParamSlug:
		if err := view.CheckID(v); err != nil {
			return "", err
		}
	case ParamRev:
		rs := strings.Split(v, ",")
		if len(rs) > maxConvs || slices.ContainsFunc(rs, func(r string) bool { return !rev.Valid(r) }) {
			return "", errors.New("want revisions (lowercase hex) separated by commas")
		}
	case ParamChoice:
		if !slices.Contains(ps.Choices, v) {
			return "", errors.New("one of: " + strings.Join(ps.Choices, ", "))
		}
	default:
		return "", errors.New("unknown kind")
	}
	return v, nil
}
