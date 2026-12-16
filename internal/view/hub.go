package view

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Hub is everything the read side of the config hub works on.
type Hub struct {
	Dirs     xdg.Dirs
	Env      confighub.Env
	Hub      confighub.Hub
	Problems []confighub.Problem
	Descs    []confighub.Descriptor
}

// LoadHub reads the registered projects, the descriptors and the hub of
// cfg. It writes nothing and starts no process.
func LoadHub(e Env, cfg *config.Config) (*Hub, error) {
	ce := confighub.Env{
		XDG: e.Dirs, Getenv: e.Getenv, LookPath: e.HubLookPath,
		Profile: cfg.Profile, Tools: cfg.Confighub.Tools, Now: e.Now,
	}
	ce.FollowRoots = HubFollowRoots(cfg, e.Dirs)
	// A broken project registry does not stop the user-scope commands.
	if ws, err := LoadWorkspace(e); err == nil {
		for _, p := range ws.Projects {
			ce.Projects = append(ce.Projects, confighub.Project{ID: p.ID, Root: p.Root})
		}
	}
	ce = ce.WithMemo()
	ds, dps := confighub.LoadDescriptors(ce)
	ce.KnownTool = confighub.KnownTools(ds)
	h, ps := confighub.Load(ce)
	return &Hub{Dirs: e.Dirs, Env: ce, Hub: h, Problems: append(dps, ps...), Descs: ds}, nil
}

// HubFollowRoots is confighub.follow_roots with "~/" expanded.
func HubFollowRoots(cfg *config.Config, dirs xdg.Dirs) []string {
	var out []string
	for _, r := range cfg.Confighub.FollowRoots {
		if rest, ok := strings.CutPrefix(r, "~/"); ok {
			r = filepath.Join(dirs.Home, rest)
		}
		out = append(out, r)
	}
	return out
}

// RequireProject is nil for "" or a registered project, else the error.
func (h *Hub) RequireProject(id string) error {
	if id == "" {
		return nil
	}
	for _, p := range h.Env.Projects {
		if p.ID == id {
			return nil
		}
	}
	return fmt.Errorf("no registered project %s", ui.SafeLine(id))
}

// Safe is a one-line string fit for the terminal and free of secrets.
func Safe(s string) string { return ui.SafeLine(index.Redact(ui.SafeLine(s))) }

// SafeAll is Safe of each of ss (nil stays nil).
func SafeAll(ss []string) []string {
	var out []string
	for _, s := range ss {
		out = append(out, Safe(s))
	}
	return out
}

// SafeArgv is argv for output: each argument Safe, and the value after
// a secret flag ("--password", "x") masked (index.RedactArgv).
func SafeArgv(argv []string) []string {
	var out []string
	for _, a := range index.RedactArgv(argv) {
		out = append(out, Safe(a))
	}
	return out
}

// HubSame reports a state with nothing to change: in sync, or a file
// released after a whole adoption (left as it is).
func HubSame(state string) bool {
	return state == confighub.StateInSync || state == confighub.StateReleased
}

// ProblemJSON is one hub problem in --json.
type ProblemJSON struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Msg  string `json:"msg"`
	Warn bool   `json:"warn"`
}

// ProblemsJSON is ps for --json, made Safe ([] when none).
func ProblemsJSON(ps []confighub.Problem) []ProblemJSON {
	out := []ProblemJSON{}
	for _, pr := range ps {
		out = append(out, ProblemJSON{File: Safe(pr.File), Line: pr.Line, Msg: Safe(pr.Msg), Warn: pr.Warn})
	}
	return out
}

// MergeProblems is the hub's and a plan's problems, sorted, each once.
func MergeProblems(hub, plan []confighub.Problem) []confighub.Problem {
	probs := append(slices.Clone(hub), plan...)
	sort.SliceStable(probs, func(i, j int) bool { return probs[i].String() < probs[j].String() })
	return slices.Compact(probs)
}

// HubStatusJSON is the output of config status|diff --json.
type HubStatusJSON struct {
	confighub.Report
	Problems []ProblemJSON `json:"problems"`
}

// HubState is config status: its JSON, the report, the problems (merged,
// sorted), the count of renderings per state, whether a problem is an
// error, whether any target differs, and whether managed.json could not
// be read (the plan is then read-only, and still reported).
type HubState struct {
	JSON             HubStatusJSON
	Report           confighub.Report
	Problems         []confighub.Problem
	Counts           map[string]int
	HasErr, Differs  bool
	InventoryCorrupt bool
}

// HubStatusOf builds the plan of h for project ("" = user items only) and
// reports it; withDiff keeps the redacted diffs in the report.
func HubStatusOf(ctx context.Context, h *Hub, project string, withDiff bool) (HubState, error) {
	p, err := confighub.BuildPlan(ctx, h.Hub, confighub.Filter{Project: project})
	corrupt := errors.Is(err, confighub.ErrInventoryCorrupt)
	if err != nil && !corrupt {
		return HubState{}, err
	}
	st := HubState{Report: p.Report(withDiff), Problems: MergeProblems(h.Problems, p.Problems),
		Counts: map[string]int{}, InventoryCorrupt: corrupt}
	for _, pr := range st.Problems {
		st.HasErr = st.HasErr || !pr.Warn
	}
	for _, it := range st.Report.Items {
		for _, r := range it.Renderings {
			st.Counts[r.State]++
			st.Differs = st.Differs || !HubSame(r.State)
		}
	}
	st.JSON = HubStatusJSON{Report: st.Report, Problems: ProblemsJSON(st.Problems)}
	return st, nil
}

// ApplyJSON is the output of config apply|rm|release --json.
type ApplyJSON struct {
	Plan        *HubStatusJSON        `json:"plan,omitempty"`
	Written     []confighub.Rendering `json:"written"`
	Skipped     []confighub.Rendering `json:"skipped"`
	Warnings    []string              `json:"warnings"`
	Event       string                `json:"event"`
	Interrupted bool                  `json:"interrupted"`
	Unchanged   bool                  `json:"unchanged"`
}

// CleanRenderings makes rs fit for output: every field Safe, the diff
// dropped ([] when none).
func CleanRenderings(rs []confighub.Rendering) []confighub.Rendering {
	out := []confighub.Rendering{}
	for _, r := range rs {
		for _, f := range []*string{&r.Tool, &r.Scope, &r.Key, &r.Ownership, &r.State} {
			*f = Safe(*f)
		}
		r.Path, r.Fix = ui.SafeLine(r.Path), ui.SafeLine(r.Fix)
		r.Diff = ""
		out = append(out, r)
	}
	return out
}

// TrustPreviewJSON is cairn config trust <item> --preview --json: what the
// prompt would show per rendering (values redacted; hidden when that
// changed it), and the command that asks for real.
type TrustPreviewJSON struct {
	Item       string           `json:"item"`
	Renderings []TrustShownJSON `json:"renderings"`
	Unrendered []string         `json:"unrendered"`
	Command    string           `json:"command"`
}

// TrustShownJSON is one rendering of a trust preview.
type TrustShownJSON struct {
	Tool    string `json:"tool"`
	Target  string `json:"target"`
	Prompt  string `json:"prompt"`
	Trusted bool   `json:"trusted"`
	Hidden  bool   `json:"hidden"`
}

// TrustHiddenNote is said under a preview whose prompt had a value hidden.
const TrustHiddenNote = "a value is hidden here; the terminal prompt of cairn config trust shows it exactly"

// TrustPreviewJSONOf is the JSON of a trust preview ([] when empty); the
// prompt is kept as text (ui.SafeText), every other string one safe line.
func TrustPreviewJSONOf(p confighub.TrustPreviewResult) TrustPreviewJSON {
	out := TrustPreviewJSON{Item: ui.SafeLine(p.Item), Renderings: []TrustShownJSON{}, Unrendered: []string{}, Command: ui.SafeLine(p.Command)}
	for _, r := range p.Renderings {
		out.Renderings = append(out.Renderings, TrustShownJSON{Tool: ui.SafeLine(r.Tool), Target: ui.SafeLine(r.Target),
			Prompt: ui.SafeText(r.Prompt), Trusted: r.Trusted, Hidden: r.Hidden})
	}
	out.Unrendered = append(out.Unrendered, SafeAll(p.Unrendered)...)
	return out
}
