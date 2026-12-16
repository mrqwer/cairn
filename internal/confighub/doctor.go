package confighub

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	agentsdoctor "github.com/mrqwer/cairn/v3/internal/agents/doctor"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// ProbeTimeout bounds every command a doctor check runs; the process group
// is killed when it ends.
var ProbeTimeout = 5 * time.Second

// maxProbeOutput bounds the output kept of one probe.
const maxProbeOutput = 64 << 10

var versionRe = regexp.MustCompile(`\d+(?:\.\d+)+`)

// states lists the states in the order counts are shown.
var stateOrder = []string{StateInSync, StatePending, StateEdited, StateMissing, StateConflict, StateUntrusted,
	StateProposed, StateUnsupported, StateMalformed, StateReadOnly, StateSymlinked, StateTooLarge,
	StateBaseMissing, StateNativeMismatch, StateRaced, StateChanged, StateOutsideRoots}

// StateOrder is the fixed order in which per-state counts are shown.
func StateOrder() []string { return slices.Clone(stateOrder) }

type check struct {
	id, title string
	run       func(context.Context) doctor.Result
}

func (c check) ID() string    { return c.id }
func (c check) Title() string { return c.title }
func (c check) Run(ctx context.Context) doctor.Result {
	r := c.run(ctx)
	r.ID, r.Title = c.id, c.title
	r.Evidence = cleanLine(r.Evidence)
	r.Fix = cleanLine(r.Fix)
	return r
}

// Checks are the doctor checks of the config hub. They are read-only: the
// only processes they start are version and help queries of the tools, argv
// only, in an empty temporary directory, with PATH HOME LANG as the whole
// environment, in their own process group killed after ProbeTimeout. They
// never run `claude mcp list|get` (which start servers).
func Checks(_ context.Context, e Env, h Hub, probs []Problem, ds []Descriptor) []doctor.Check {
	var out []doctor.Check
	add := func(id, title string, run func(context.Context) doctor.Result) {
		out = append(out, check{id, title, run})
	}
	add("confighub.hub", "Config hub", func(context.Context) doctor.Result { return hubResult(h, probs) })

	_, _, notes := LoadDescriptorsNotes(e)
	if len(notes) > 0 {
		add("confighub.overrides", "Config hub descriptor overrides", func(context.Context) doctor.Result {
			var parts []string
			for _, n := range notes {
				parts = append(parts, fmt.Sprintf("%s (%s): %s", n.Tool, n.File, n.Msg))
			}
			return doctor.Result{Status: doctor.Warn, Evidence: strings.Join(parts, "; "),
				Fix: "review the override files under the hub targets directory"}
		})
	}
	if dis := disabledTargets(ds); len(dis) > 0 {
		add("confighub.targets", "Config hub disabled targets", func(context.Context) doctor.Result {
			return doctor.Result{Status: doctor.Skip, Evidence: strings.Join(dis, "; ") + " - " + DisabledNote}
		})
	}
	for _, d := range ds {
		d := d
		add("confighub."+d.Tool+".version", "Config hub "+d.Tool+" version", func(ctx context.Context) doctor.Result {
			return versionResult(ctx, e, d)
		})
		add("confighub."+d.Tool+".bases", "Config hub "+d.Tool+" bases", func(context.Context) doctor.Result {
			return basesResult(e, d)
		})
		add("confighub."+d.Tool+".probe", "Config hub "+d.Tool+" probes", func(ctx context.Context) doctor.Result {
			return probeResult(ctx, e, d)
		})
		if d.Tool == "codex" {
			add("confighub.codex.mcp-list", "Config hub codex mcp list", func(context.Context) doctor.Result {
				return doctor.Result{Status: doctor.Skip, Evidence: "codex mcp list --json not run: not verified not to start servers"}
			})
		}
		if note := loadNote(d.Tool); note != "" {
			add("confighub."+d.Tool+".loads", "Config hub "+d.Tool+" loads items", func(context.Context) doctor.Result {
				return doctor.Result{Status: doctor.Skip, Evidence: "needs a session: " + note}
			})
		}
	}
	add("confighub.states", "Config hub states", func(ctx context.Context) doctor.Result { return statesResult(ctx, h) })
	add("confighub.agy.extra", "Config hub agy extra files", func(context.Context) doctor.Result { return agyExtra(e) })
	return out
}

func loadNote(tool string) string {
	switch tool {
	case "claude":
		return "check with /mcp and /skills inside Claude"
	case "codex":
		return "check with codex mcp list"
	case "agy":
		return "check inside an agy session"
	}
	return ""
}

func hubResult(h Hub, probs []Problem) doctor.Result {
	var errs, warns []Problem
	for _, p := range probs {
		if p.Warn {
			warns = append(warns, p)
		} else {
			errs = append(errs, p)
		}
	}
	switch {
	case len(errs) > 0:
		return doctor.Result{Status: doctor.Crit, Evidence: fmt.Sprintf("%d errors, first: %s", len(errs), errs[0]),
			Fix: "cairn config validate"}
	case len(warns) > 0:
		return doctor.Result{Status: doctor.Warn, Evidence: fmt.Sprintf("%d warnings, first: %s", len(warns), warns[0]),
			Fix: "cairn config validate"}
	}
	return doctor.Result{Status: doctor.OK, Evidence: fmt.Sprintf("%d items in %d layers", len(h.Items), len(h.Layers))}
}

func disabledTargets(ds []Descriptor) []string {
	var out []string
	for _, d := range ds {
		var ks []string
		for _, t := range d.Targets {
			if !t.Enabled {
				ks = append(ks, t.Kind+"/"+t.Scope)
			}
		}
		if len(ks) > 0 {
			out = append(out, d.Tool+": "+strings.Join(ks, ", "))
		}
	}
	return out
}

// runProbe runs argv in an empty temporary directory, bounded by
// ProbeTimeout, and returns its output.
func runProbe(ctx context.Context, e Env, bin string, args ...string) ([]byte, error) {
	run := e.Runner
	if run == nil {
		tmp, err := os.MkdirTemp("", "cairn-confighub-doctor-")
		if err != nil {
			return nil, err
		}
		defer func() { _ = os.RemoveAll(tmp) }()
		run = agentsdoctor.Runner{Dir: tmp, Env: agentsdoctor.MinimalEnv(e.getenv, tmp), MaxOutput: maxProbeOutput}
	}
	cctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	out, err := run.Run(cctx, bin, args...)
	if cctx.Err() != nil && ctx.Err() == nil {
		return out, fmt.Errorf("timed out after %s", ProbeTimeout)
	}
	return out, err
}

func (e Env) lookBinary(d Descriptor) (string, bool) {
	if d.Binary == "" || e.LookPath == nil {
		return "", false
	}
	p, err := e.LookPath(d.Binary)
	return p, err == nil
}

func versionResult(ctx context.Context, e Env, d Descriptor) doctor.Result {
	bin, ok := e.lookBinary(d)
	if !ok {
		return doctor.Result{Status: doctor.Skip, Evidence: d.Tool + " is not installed"}
	}
	if len(d.VersionCheck) == 0 {
		return doctor.Result{Status: doctor.Skip, Evidence: "no version_check declared"}
	}
	if !versionArgv(d.VersionCheck) {
		return doctor.Result{Status: doctor.Skip, Evidence: fmt.Sprintf("not run: version_check of %s must end in --version, -v, -V or version", d.Tool)}
	}
	out, err := runProbe(ctx, e, bin, d.VersionCheck...)
	if err != nil {
		return doctor.Result{Status: doctor.Warn, Evidence: "cannot read the version: " + errText(err, out)}
	}
	v := versionRe.FindString(string(out))
	if v == "" {
		return doctor.Result{Status: doctor.Warn, Evidence: "version output has no version number"}
	}
	if d.MinVersion != "" && cmpVersion(v, d.MinVersion) < 0 {
		return doctor.Result{Status: doctor.Crit, Evidence: fmt.Sprintf("version %s is below the minimum %s", v, d.MinVersion),
			Fix: "upgrade " + d.Tool}
	}
	if len(d.TestedVersions) > 0 && !slices.Contains(d.TestedVersions, v) {
		return doctor.Result{Status: doctor.Warn, Evidence: "untested version " + v + " (tested: " + strings.Join(d.TestedVersions, ", ") + ")",
			Fix: "run cairn config status; targets are as verified for the tested versions"}
	}
	return doctor.Result{Status: doctor.OK, Evidence: v}
}

func errText(err error, out []byte) string {
	s := err.Error()
	if t := strings.TrimSpace(string(out)); t != "" {
		if len(t) > 200 {
			t = t[:200]
		}
		s += ": " + t
	}
	return s
}

// cmpVersion compares dotted numeric versions.
func cmpVersion(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(as), len(bs)); i++ {
		var x, y int
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		if i < len(bs) {
			y, _ = strconv.Atoi(bs[i])
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

func basesResult(e Env, d Descriptor) doctor.Result {
	_, installed := e.lookBinary(d)
	var bad, missing []string
	names := make([]string, 0, len(d.Bases))
	for n := range d.Bases {
		names = append(names, n)
	}
	sort.Strings(names)
	checked := 0
	for _, n := range names {
		tmpl := d.Bases[n]
		if strings.Contains(tmpl, "{repo}") {
			continue
		}
		exp, err := expand(tmpl, func(v string) (string, bool) {
			switch v {
			case "home":
				return e.XDG.Home, e.XDG.Home != ""
			case "cairn_config":
				return e.XDG.Config, e.XDG.Config != ""
			}
			return "", false
		}, e.getenv)
		if err != nil {
			bad = append(bad, n+": "+err.Error())
			continue
		}
		checked++
		exp = filepath.Clean(exp)
		if err := CheckBase(e, exp); err != nil {
			bad = append(bad, n+": "+err.Error())
			continue
		}
		res, err := e.resolveBase(exp)
		if err != nil {
			missing = append(missing, n+" "+exp)
			continue
		}
		if err := CheckBase(e, res); err != nil {
			bad = append(bad, n+": "+err.Error())
		}
	}
	switch {
	case len(bad) > 0:
		return doctor.Result{Status: doctor.Crit, Evidence: strings.Join(bad, "; "),
			Fix: "move the directory below $HOME or add its root to confighub.follow_roots"}
	case len(missing) > 0 && installed:
		return doctor.Result{Status: doctor.Warn, Evidence: "missing: " + strings.Join(missing, "; "),
			Fix: "start " + d.Tool + " once so it creates its directory"}
	case len(missing) > 0:
		return doctor.Result{Status: doctor.Skip, Evidence: d.Tool + " is not installed; missing: " + strings.Join(missing, "; ")}
	}
	return doctor.Result{Status: doctor.OK, Evidence: fmt.Sprintf("%d bases exist and are inside the allowed roots", checked)}
}

// probeArgvs are the help queries run for d: its declared probes plus the
// plugin help of the tools that take plugins.
func probeArgvs(d Descriptor) [][]string {
	out := slices.Clone(d.Probes)
	switch d.Tool {
	case "claude", "codex", "agy":
		p := []string{"plugin", "--help"}
		if !slices.ContainsFunc(out, func(a []string) bool { return slices.Equal(a, p) }) {
			out = append(out, p)
		}
	}
	return out
}

// versionArgv reports whether argv ends in a version query flag.
func versionArgv(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	switch argv[len(argv)-1] {
	case "--version", "-v", "-V", "version":
		return true
	}
	return false
}

// safeProbe reports whether argv is a help query that cannot start servers.
func safeProbe(argv []string) bool {
	if len(argv) == 0 || argv[len(argv)-1] != "--help" {
		return false
	}
	return true
}

// requiredFlags are flags a probe's help must list.
func requiredFlags(tool string, argv []string) []string {
	if tool == "claude" && slices.Equal(argv, []string{"mcp", "add-json", "--help"}) {
		return []string{"--scope"}
	}
	return nil
}

func probeResult(ctx context.Context, e Env, d Descriptor) doctor.Result {
	bin, ok := e.lookBinary(d)
	if !ok {
		return doctor.Result{Status: doctor.Skip, Evidence: d.Tool + " is not installed"}
	}
	var warns []string
	n := 0
	for _, argv := range probeArgvs(d) {
		label := d.Tool + " " + strings.Join(argv[:len(argv)-1], " ")
		if !safeProbe(argv) {
			warns = append(warns, "not run: "+label+" is not a help query")
			continue
		}
		n++
		out, err := runProbe(ctx, e, bin, argv...)
		if err != nil {
			warns = append(warns, "cannot read help of "+label+": "+errText(err, out))
			if strings.HasPrefix(err.Error(), "timed out") {
				break
			}
			continue
		}
		text := string(out)
		for _, f := range requiredFlags(d.Tool, argv) {
			if !strings.Contains(text, f) {
				warns = append(warns, "flag "+f+" not in help of "+label)
			}
		}
	}
	if len(warns) > 0 {
		return doctor.Result{Status: doctor.Warn, Evidence: strings.Join(warns, "; "),
			Fix: "the tool changed: check the descriptor under the hub targets directory"}
	}
	if n == 0 {
		return doctor.Result{Status: doctor.Skip, Evidence: "no probes declared"}
	}
	return doctor.Result{Status: doctor.OK, Evidence: fmt.Sprintf("%d help queries answered", n)}
}

func statesResult(ctx context.Context, h Hub) doctor.Result {
	p, err := BuildPlan(ctx, h, Filter{})
	if errors.Is(err, ErrInventoryCorrupt) {
		return doctor.Result{Status: doctor.Crit, Evidence: err.Error(), Fix: "repair or remove the ownership inventory, then cairn config status"}
	}
	if err != nil {
		return doctor.Result{Status: doctor.Unknown, Evidence: err.Error()}
	}
	counts := map[string]int{}
	for _, s := range p.Steps {
		counts[s.Rendering.State]++
	}
	return doctor.Result{Status: statesStatus(counts), Evidence: CountsLine(counts), Fix: "cairn config status"}
}

func statesStatus(counts map[string]int) doctor.Status {
	for s, n := range counts {
		if s != StateInSync && n > 0 {
			return doctor.Warn
		}
	}
	return doctor.OK
}

// CountsLine is "in-sync 3 · pending 1": in-sync, then the other non-zero states in StateOrder.
func CountsLine(counts map[string]int) string {
	var parts []string
	for _, s := range stateOrder {
		if counts[s] > 0 || s == StateInSync {
			parts = append(parts, fmt.Sprintf("%s %d", s, counts[s]))
		}
	}
	return strings.Join(parts, " · ")
}

func agyExtra(e Env) doctor.Result {
	var found []string
	for _, rel := range []string{".gemini/antigravity/mcp_config.json", ".gemini/antigravity-cli/mcp"} {
		p := filepath.Join(e.XDG.Home, rel)
		if _, err := os.Lstat(p); err == nil {
			name := "~/" + rel
			if strings.HasSuffix(rel, "/mcp") {
				name += "/"
			}
			found = append(found, name)
		}
	}
	if len(found) == 0 {
		return doctor.Result{Status: doctor.OK, Evidence: "no other agy MCP files"}
	}
	return doctor.Result{Status: doctor.OK, Evidence: strings.Join(found, ", ") + " present, not managed"}
}

// Explain says which layer declared hub item key ("hub.mcp.github",
// "hub.hook.claude.notify") and where: "<layer>  (<file>:<line>)".
func Explain(h Hub, key string) (string, error) {
	rest, ok := strings.CutPrefix(key, "hub.")
	if !ok {
		return "", fmt.Errorf("not a hub key: %q", ui.SafeLine(key))
	}
	ref, err := ParseRef(rest)
	if err != nil {
		return "", errors.New(ui.SafeLine(err.Error()))
	}
	for _, it := range h.Items {
		if it.Ref == ref {
			return fmt.Sprintf("%s  (%s)", ui.SafeLine(it.Layer), ui.SafeLine(it.Source())), nil
		}
	}
	return "", fmt.Errorf("no hub item %s", ui.SafeLine(ref.String()))
}
