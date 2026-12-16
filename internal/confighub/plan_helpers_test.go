package confighub_test

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
)

var (
	kindLine  = regexp.MustCompile(`(?m)^kind = "([^"]+)"`)
	scopeLine = regexp.MustCompile(`(?m)^scope = "([^"]+)"`)
)

// enableTargets writes a user descriptor for tool that is the built-in one
// with the named kind/scope targets enabled (spec section 18: tests enable
// unverified targets through an override, never by editing the built-in).
func enableTargets(t *testing.T, e confighub.Env, tool string, kindScopes ...string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("targets", tool+".toml"))
	if err != nil {
		t.Fatal(err)
	}
	blocks := strings.Split(string(data), "[[targets]]")
	for i := 1; i < len(blocks); i++ {
		k := kindLine.FindStringSubmatch(blocks[i])
		s := scopeLine.FindStringSubmatch(blocks[i])
		if k != nil && s != nil && slices.Contains(kindScopes, k[1]+"/"+s[1]) {
			blocks[i] = strings.Replace(blocks[i], "enabled = false", "enabled = true", 1)
		}
	}
	put(t, filepath.Join(userHub(e), "targets"), tool+".toml", strings.Join(blocks, "[[targets]]"))
}

// loadHubT writes hub.toml and the given hub files, then loads the hub and
// fails on any problem.
func loadHubT(t *testing.T, e confighub.Env, hubTOML string, files map[string]string) confighub.Hub {
	t.Helper()
	put(t, userHub(e), "hub.toml", hubTOML)
	for rel, body := range files {
		put(t, userHub(e), rel, body)
	}
	ds := loadDescs(t, e)
	e.KnownTool = confighub.KnownTools(ds)
	h, ps := confighub.Load(e)
	if len(ps) != 0 {
		t.Fatalf("hub problems:\n%s", problems(ps))
	}
	return h
}

// addProject registers project p1 with a root below the fake home.
func addProject(t *testing.T, h *confighub.Hub, fh *fakeHome) string {
	t.Helper()
	repo := filepath.Join(fh.Home, "src", "p1")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	h.Env.Projects = append(h.Env.Projects, confighub.Project{ID: "p1", Root: repo})
	h.Env = h.Env.WithMemo()
	return repo
}

// projectCopies appends a project:p1 copy of every item of the given kinds.
func projectCopies(h *confighub.Hub, kinds ...string) {
	var extra []confighub.Item
	for _, it := range h.Items {
		if slices.Contains(kinds, it.Ref.Kind) {
			c := it
			c.Scope = "project:p1"
			extra = append(extra, c)
		}
	}
	h.Items = append(h.Items, extra...)
}

func buildPlan(t *testing.T, h confighub.Hub, f confighub.Filter) confighub.Plan {
	t.Helper()
	p, err := confighub.BuildPlan(context.Background(), h, f)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// stepsOf returns the steps of item ref for tool.
func stepsOf(p confighub.Plan, ref, tool string) []confighub.Step {
	var out []confighub.Step
	for _, s := range p.Steps {
		if s.Item.Ref.String() == ref && s.Rendering.Tool == tool {
			out = append(out, s)
		}
	}
	return out
}

func oneStep(t *testing.T, p confighub.Plan, ref, tool string) confighub.Step {
	t.Helper()
	ss := stepsOf(p, ref, tool)
	if len(ss) != 1 {
		t.Fatalf("%s@%s: %d steps, want 1\n%s", ref, tool, len(ss), dumpSteps(p))
	}
	return ss[0]
}

func dumpSteps(p confighub.Plan) string {
	var b strings.Builder
	for _, s := range p.Steps {
		r := s.Rendering
		b.WriteString(s.Item.Ref.String() + " " + r.Tool + " " + r.Scope + " " + r.State + " " + r.Path + "#" + r.Key + " fix=" + r.Fix + "\n")
	}
	for _, sk := range p.Skipped {
		b.WriteString("skipped " + sk.Path + ": " + sk.Reason + "\n")
	}
	for _, pr := range p.Problems {
		b.WriteString("problem " + pr.String() + "\n")
	}
	return b.String()
}
