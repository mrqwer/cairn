package confighub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/inventory"
	"github.com/mrqwer/cairn/v3/internal/proc"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// NativeOp is what an op of a native target (spec 8.3) keeps to undo it
// with the tool's own commands: the tool, the item id and scope, and the
// value read back before the change. BeforeValue is canonical JSON of what
// the tool's file held (for a plugin its enabled state, source and
// marketplace), recorded only when index.Redact leaves it unchanged (it
// would go on argv); without it undo of that target is refused.
type NativeOp struct {
	Tool         string          `json:"tool"`
	ID           string          `json:"id"`
	Scope        string          `json:"scope"`
	BeforeValue  json.RawMessage `json:"before_value,omitempty"`
	BeforeExists bool            `json:"before_exists"`
}

// Test seams: the bound of one native command, the bound of all native
// commands of one apply, rm or undo (so the locks are never held for
// minutes), a hook run right after a native remove (an interrupt there),
// and the running-tool scan.
var (
	nativeTimeout     = 30 * time.Second
	nativeBudget      = 2 * time.Minute
	afterNativeRemove func()
	runningTools      = scanRunning
	// Where there is no /proc (macOS) the scan asks ps; tests replace it.
	hasProcFS = runtime.GOOS == "linux"
	psList    = func() ([]proc.Proc, error) { return proc.List(context.Background(), execx.OSRunner{}) }
	psScripts = func() (map[int]string, error) { return proc.Scripts(context.Background(), execx.OSRunner{}) }
)

// SetRunningToolsForTest is a test seam: only _test.go files may call it.
// It replaces the running-tool scan and returns a restore func.
func SetRunningToolsForTest(f func(binaries []string) ([]string, error)) (restore func()) {
	old := runningTools
	runningTools = f
	return func() { runningTools = old }
}

// maxNativeOutput caps what a native command's output is kept of.
const maxNativeOutput = 64 << 10

// errSecretValue is why cairn neither replaces nor removes a native value
// that holds a literal secret: it could only be put back (after a failed
// add, by undo) with the secret on argv, visible in ps.
const errSecretValue = "the present value holds a literal secret; cairn will not replace or remove what it could only put back with the secret on argv; change it with the tool by hand"

// budgetCtx bounds all native commands of one run: each command's own
// timeout ends earlier when the budget does.
func budgetCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), nativeBudget)
}

// pluginValue is the value a plugin target's read-back must hold: the
// plugin enabled, installed from the approved source and marketplace.
func pluginValue(it Item) map[string]any {
	v := map[string]any{"enabled": true, "source": it.PluginSource}
	if it.Marketplace != "" {
		v["marketplace"] = it.Marketplace
	}
	return v
}

// nativeEnv is a native command's environment: PATH (absolute entries
// only, so a project cwd never resolves a program), HOME, LANG and the
// tools' own config directory variables when set. Nothing else of the
// caller's environment (tokens, keys) reaches the tool.
func nativeEnv(e Env, tmp string) []string {
	var env []string
	var path []string
	for _, d := range filepath.SplitList(e.getenv("PATH")) {
		if filepath.IsAbs(d) {
			path = append(path, d)
		}
	}
	if len(path) > 0 {
		env = append(env, "PATH="+strings.Join(path, string(filepath.ListSeparator)))
	}
	home := e.getenv("HOME")
	if home == "" {
		home = tmp
	}
	env = append(env, "HOME="+home)
	for _, k := range []string{"LANG", "CLAUDE_CONFIG_DIR", "CODEX_HOME"} {
		if v := e.getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// nativeLabel names a native command for messages: the binary and its
// first two arguments (never the JSON value).
func nativeLabel(argv []string) string {
	n := min(len(argv), 3)
	parts := slices.Clone(argv[:n])
	if n > 0 {
		parts[0] = filepath.Base(parts[0])
	}
	for i, p := range parts {
		if strings.ContainsAny(p, "{\"") || p == "--" {
			parts = parts[:i]
			break
		}
	}
	return cleanLine(strings.Join(parts, " "))
}

// RunNative runs one native command (spec 8.3): argv from the descriptor
// templates, no shell, its own process group, cwd dir (a fresh temporary
// directory when dir is ""), the environment of nativeEnv, at most
// nativeTimeout (30 s; less when ctx ends earlier) after which the whole
// group is killed. It returns the combined output (at most 64 KiB); an
// error names the command and carries the first output line redacted,
// never the argv's values.
func RunNative(ctx context.Context, e Env, argv []string, dir string) ([]byte, error) {
	if len(argv) == 0 {
		return nil, errors.New("empty native command")
	}
	label := nativeLabel(argv)
	bin, err := lookPath(e, argv[0])
	if err != nil {
		return nil, fmt.Errorf("%s: %s not found", label, cleanLine(filepath.Base(argv[0])))
	}
	tmp, err := os.MkdirTemp("", "cairn-native-")
	if err != nil {
		return nil, fmt.Errorf("%s: %s", label, safeMsg(err))
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if dir == "" {
		dir = tmp
	}
	if err := ctx.Err(); err != nil {
		return nil, nativeCtxErr(label, err)
	}
	cctx, cancel := context.WithTimeout(ctx, nativeTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, argv[1:]...)
	cmd.Dir = dir
	cmd.Env = nativeEnv(e, tmp)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// The group id is the child's pid (Setpgid): its children die too.
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 500 * time.Millisecond
	var out limitBuf
	out.max = maxNativeOutput
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	switch {
	case cctx.Err() != nil && ctx.Err() == nil:
		return []byte(out.String()), fmt.Errorf("%s timed out after %s; its process group was killed", label, nativeTimeout)
	case ctx.Err() != nil:
		return []byte(out.String()), nativeCtxErr(label, ctx.Err())
	case err != nil:
		msg := firstLine(strings.TrimSpace(out.String()))
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if msg != "" {
				return []byte(out.String()), fmt.Errorf("%s failed with exit status %d: %s", label, ee.ExitCode(), cleanLine(msg))
			}
			return []byte(out.String()), fmt.Errorf("%s failed with exit status %d", label, ee.ExitCode())
		}
		return []byte(out.String()), fmt.Errorf("%s could not run: %s", label, safeMsg(err))
	}
	return []byte(out.String()), nil
}

// nativeCtxErr is a native command stopped by its context: the time
// budget of the run, or an interrupt.
func nativeCtxErr(label string, err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s stopped: the native time budget of %s ran out; its process group was killed", label, nativeBudget)
	}
	return fmt.Errorf("%s: %w", label, err)
}

// nativeArgv expands a descriptor argv template in one pass: {id}, {json}
// and {scope}; the binary comes first.
func nativeArgv(bin string, tmpl []string, id, scope string, js []byte) []string {
	r := strings.NewReplacer("{id}", id, "{scope}", scope, "{json}", string(js))
	out := []string{bin}
	for _, a := range tmpl {
		out = append(out, r.Replace(a))
	}
	return out
}

// argvSafe reports whether a value may go on argv (visible in ps): the
// redactor finds nothing secret-looking in it once the path of the cairn
// binary (the exec wrapper's command, which cairn put there itself) is
// taken out, because a package manager's store path (Nix: a hash segment)
// reads as random to the redactor.
func argvSafe(js []byte) bool {
	s := string(js)
	if p, err := cairnPath(); err == nil && p != "" {
		if q, err := json.Marshal(p); err == nil {
			s = strings.ReplaceAll(s, string(q[1:len(q)-1]), "cairn")
		}
		s = strings.ReplaceAll(s, p, "cairn")
	}
	return index.Redact(s) == s
}

// native is one native target being changed or undone: the tool's binary
// and target as the plan (or the undo) resolved them, the item id, scope
// and working directory, and the file the effect is read back from.
type native struct {
	e      Env
	bin    string
	t      Target
	id     string
	scope  string
	dir    string
	rb     Resolved
	target Resolved // the target itself (undo and orphans)
	plugin bool
}

func (n native) run(ctx context.Context, tmpl []string, js []byte) error {
	if len(tmpl) == 0 {
		return nil
	}
	// An id is a positional argument: one that reads as an option never
	// reaches the tool (hub validation refuses it too).
	if n.id == "" || strings.HasPrefix(n.id, "-") {
		return fmt.Errorf("refusing item id %q on argv", ui.SafeLine(n.id))
	}
	argv := nativeArgv(n.bin, tmpl, n.id, n.scope, js)
	// argv[0] is the tool's binary as found on PATH, not a value.
	if !argvSafe([]byte(strings.Join(argv[1:], "\x00"))) {
		return errors.New(nativeLabel(argv) + ": refusing a secret-looking value on argv")
	}
	_, err := RunNative(ctx, n.e, argv, n.dir)
	return err
}

// put makes the tool hold value v. A server: add with v as {json}, then
// enable when the target has one. A plugin: install with its source and
// marketplace as {json}, then enable or disable as v says, so a plugin
// that was installed but disabled is put back disabled.
func (n native) put(ctx context.Context, v any) error {
	if !n.plugin {
		js, err := CanonicalJSON(v)
		if err != nil {
			return err
		}
		if err := n.run(ctx, n.t.Add, js); err != nil {
			return err
		}
		return n.run(ctx, n.t.Enable, js)
	}
	m, ok := v.(map[string]any)
	if !ok {
		return errors.New("plugin value is not an object")
	}
	src := map[string]any{}
	for _, k := range []string{"source", "marketplace"} {
		if x, ok := m[k]; ok {
			src[k] = x
		}
	}
	js, err := CanonicalJSON(src)
	if err != nil {
		return err
	}
	if err := n.run(ctx, n.t.Add, js); err != nil {
		return err
	}
	if m["enabled"] == true {
		return n.run(ctx, n.t.Enable, nil)
	}
	return n.run(ctx, n.t.Remove, nil)
}

func (n native) remove(ctx context.Context) error { return n.run(ctx, n.t.Remove, nil) }

// read reads the read-back file (at most 8 MiB, confined below its base,
// never written) and the value at the target's key.
func (n native) read() (v any, present bool, data []byte, exists bool, state, reason string) {
	data, exists, state, reason = readState(n.rb.Base, n.rb.Rel)
	if state != "" || !exists {
		return nil, false, data, exists, state, reason
	}
	v, present, err := entryValue(docFormat(n.rb.Target, n.rb.Rel), data, n.rb.Key)
	if err != nil {
		return nil, false, data, exists, StateMalformed, "cannot read " + cleanLine(n.rb.Key) + ": " + safeMsg(err)
	}
	return v, present, data, exists, "", ""
}

// gone reports whether a read-back value counts as removed: absent, or a
// plugin that is not enabled.
func (n native) gone(v any, present bool) bool {
	if !present {
		return true
	}
	if !n.plugin {
		return false
	}
	m, _ := v.(map[string]any)
	return m["enabled"] != true
}

func valueHashOf(v any, present bool) string {
	if !present {
		return ""
	}
	return ValueHash(v)
}

// execNative changes one native target under the confighub lock (spec
// 8.3): the read-back value is re-read and compared with the plan's
// (compare-and-swap); an update is remove then add; a failed add, or an
// interrupt between remove and add, puts the value read before back (when
// it can go on argv); finally the file is read back and must hold the
// desired value, else native-mismatch. A removal runs the remove command
// and needs the value gone. work carries the run's time budget: a target
// is not started once it is spent. Every change is recorded in an op with
// the before value, so undo runs the inverse commands.
func execNative(ctx, work context.Context, e Env, g *group, inv *inventory.Inventory, res *Result) outcome {
	s := g.steps[0]
	rb := s.readBack
	n := native{e: e, bin: s.nativeBin, t: s.Desired.Resolved.Target, id: s.Item.Ref.ID, scope: s.Rendering.Scope, rb: rb,
		plugin: s.Item.Ref.Kind == KindPlugin}
	if n.scope == "" {
		n.scope = "user"
	}
	if n.scope == "project" {
		n.dir = s.Desired.Resolved.Base
	}
	label := ui.SafeLine(g.path + "#" + g.key)
	if work.Err() != nil {
		return skipped(StatePending, label+": not started, the native time budget of "+nativeBudget.String()+" is used up; run cairn config apply again")
	}
	cur, present, _, _, st, why := n.read()
	if st != "" {
		return skipped(st, label+": "+why)
	}
	// Compare-and-swap on the value: the tool rewrites the rest of its
	// file all the time, so only the owned value must be as planned.
	var planV any
	planOK := false
	if s.Current.Exists {
		var err error
		if planV, planOK, err = entryValue(docFormat(rb.Target, rb.Rel), s.Current.Data, rb.Key); err != nil {
			return skipped(StateChanged, label+": "+ErrChanged.Error())
		}
	}
	if present != planOK || valueHashOf(cur, present) != valueHashOf(planV, planOK) {
		return skipped(StateChanged, label+": "+ErrChanged.Error())
	}
	prev, owned := inv.GetKey(g.path, g.key)
	if g.orphan != nil {
		prev, owned = *g.orphan, true
	}
	var beforeJS []byte
	if present {
		if js, err := CanonicalJSON(cur); err == nil && argvSafe(js) {
			beforeJS = js
		}
	}
	if present && beforeJS == nil && !n.gone(cur, present) {
		// Only a hand edit holds a secret (cairn renders references only).
		return skipped(StateEdited, label+": "+errSecretValue)
	}
	op := &Op{Item: g.policy(), Tool: g.tools(), Path: g.path, Key: g.key, Ownership: "native",
		BeforeHash: valueHashOf(cur, present), BeforeExists: present, InvBefore: recordOf(prev, owned),
		Native: &NativeOp{Tool: s.Rendering.Tool, ID: n.id, Scope: n.scope, BeforeValue: beforeJS, BeforeExists: present}}
	var o outcome
	// finish reads back and completes the op; it is recorded only when the
	// value changed (or a removal drops the record).
	finish := func() (ok bool, after any, afterOK bool) {
		after, afterOK, _, _, st, _ = n.read()
		if st != "" {
			after, afterOK = cur, present // unreadable now: nothing claimed
		}
		op.AfterHash, op.AfterExists = valueHashOf(after, afterOK), afterOK
		if op.AfterExists != op.BeforeExists || op.AfterHash != op.BeforeHash {
			o.op = op
		}
		return st == "", after, afterOK
	}
	// fail reads back and reports the target; the ownership record stays
	// as it was.
	fail := func(state, reason string) outcome {
		finish()
		o.state, o.reason = state, reason
		if owned {
			o.rec = &prev
		}
		op.InvAfter = op.InvBefore
		return o
	}
	// putBack restores the value read before. It is safety, not progress:
	// bounded per command, not by the spent budget.
	putBack := func() string {
		if !present {
			return ""
		}
		if err := n.put(context.WithoutCancel(ctx), cur); err != nil {
			return "; putting the earlier value back failed too: " + err.Error()
		}
		return "; the earlier value was put back"
	}

	if g.action == ActionRemove {
		if !n.gone(cur, present) {
			if err := n.remove(work); err != nil {
				return fail(StateNativeMismatch, label+": "+err.Error())
			}
		}
		if ok, after, afterOK := finish(); !ok || !n.gone(after, afterOK) {
			return fail(StateNativeMismatch, label+": still present after "+nativeLabel(append([]string{n.bin}, n.t.Remove...)))
		}
		o.op = op // the record is dropped even when the value was gone already
		return o
	}

	if !n.gone(cur, present) {
		if err := n.remove(work); err != nil {
			return fail(StateNativeMismatch, label+": "+err.Error())
		}
		if afterNativeRemove != nil {
			afterNativeRemove()
		}
		if ctx.Err() != nil {
			res.Interrupted = true
			return fail(StatePending, label+": interrupted between remove and add"+putBack())
		}
	}
	if err := n.put(work, s.Desired.Value); err != nil {
		return fail(StateNativeMismatch, label+": "+err.Error()+putBack())
	}
	if ok, after, afterOK := finish(); !ok || !afterOK || ValueHash(after) != ValueHash(s.Desired.Value) {
		return fail(StateNativeMismatch, label+": the tool's file does not hold the value cairn added; run cairn config status")
	}
	rec := &inventory.Entry{Path: g.path, Key: g.key, Class: inventory.HubNative, Policy: g.policy(), SHA256: op.AfterHash}
	rec.Sep = withTrust("", s)
	keepAdopted(rec, prev, owned)
	o.rec = rec
	op.InvAfter = recordOf(*rec, true)
	o.op = op
	return o
}

// warnRunning names the running tools whose files rewritten_by_tool the
// groups write (spec 8.3): apply continues, a read-back that differs is
// reported raced. A failed scan is a warning only.
func warnRunning(ds []Descriptor, gs []*group, res *Result) {
	files := map[string][]string{}
	for _, g := range gs {
		if g.action == ActionRelease || !g.r.Target.RewrittenByTool {
			continue
		}
		name := filepath.Base(g.r.Rel)
		if !slices.Contains(files[g.r.Tool], name) {
			files[g.r.Tool] = append(files[g.r.Tool], name)
		}
	}
	if len(files) == 0 {
		return
	}
	bins := map[string]string{}
	var list []string
	for _, d := range ds {
		if _, ok := files[d.Tool]; ok && d.Binary != "" {
			bins[d.Binary] = d.Tool
			list = append(list, d.Binary)
		}
	}
	sort.Strings(list)
	running, err := runningTools(list)
	if err != nil {
		res.warn("cannot tell which tools are running (" + safeMsg(err) + "); a tool that rewrites its config meanwhile shows as raced")
		return
	}
	for _, b := range running {
		tool := bins[b]
		if tool == "" {
			continue
		}
		fs := files[tool]
		sort.Strings(fs)
		res.warn(cleanLine(tool + " is running and may rewrite " + strings.Join(fs, ", ")))
	}
}

// scanRunning lists which of binaries run now: /proc/<pid>/exe's base name
// or /proc/<pid>/comm equals one. Processes it cannot read are skipped.
func scanRunning(binaries []string) ([]string, error) {
	if !hasProcFS {
		return scanRunningPS(binaries)
	}
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	self := os.Getpid()
	found := map[string]bool{}
	for _, ent := range ents {
		pid, err := strconv.Atoi(ent.Name())
		if err != nil || pid == self {
			continue
		}
		dir := filepath.Join("/proc", ent.Name())
		var names []string
		if exe, err := os.Readlink(filepath.Join(dir, "exe")); err == nil {
			names = append(names, filepath.Base(strings.TrimSuffix(exe, " (deleted)")))
		}
		if comm, err := os.ReadFile(filepath.Join(dir, "comm")); err == nil {
			names = append(names, strings.TrimSpace(string(comm)))
		}
		for _, b := range binaries {
			if slices.Contains(names, b) {
				found[b] = true
			}
		}
	}
	return sortedKeys(found), nil
}

// scanRunningPS is scanRunning from ps: a process's program base name,
// or for an interpreter (node, python…) the script it runs, with or
// without its extension, equals one of binaries.
func scanRunningPS(binaries []string) ([]string, error) {
	ps, err := psList()
	if err != nil {
		return nil, err
	}
	scripts, _ := psScripts() // without it only program names match
	self := os.Getpid()
	found := map[string]bool{}
	for _, p := range ps {
		if p.PID == self {
			continue
		}
		names := []string{p.Comm}
		if sc := scripts[p.PID]; sc != "" {
			names = append(names, sc, strings.TrimSuffix(sc, filepath.Ext(sc)))
		}
		for _, b := range binaries {
			if slices.Contains(names, b) {
				found[b] = true
			}
		}
	}
	return sortedKeys(found), nil
}

// nativeTargetFor finds the currently enabled native target of tool for
// kind whose read-back resolves, for id, to exactly path and key. Undo
// trusts an event's native op only that far.
func nativeTargetFor(e Env, ds []Descriptor, tool, kind, id, path, key string) (native, error) {
	for _, d := range ds {
		if d.Tool != tool {
			continue
		}
		for _, t := range d.Targets {
			if !t.Enabled || t.Ownership != "native" || t.Kind != kind {
				continue
			}
			projects := []string{""}
			if strings.Contains(d.Bases[t.ReadBack.Base], "{repo}") {
				projects = nil
				for _, p := range e.Projects {
					projects = append(projects, p.ID)
				}
			}
			for _, project := range projects {
				it := Item{Ref: Ref{Kind: kind, Tool: tool, ID: id}}
				r, err := Resolve(e, d, t, it, project)
				if err != nil {
					continue
				}
				rt := t
				rt.Base, rt.Path, rt.Key = t.ReadBack.Base, t.ReadBack.Path, t.ReadBack.Key
				rb, err := Resolve(e, d, rt, it, project)
				if err != nil || rb.Abs != filepath.Clean(path) || rb.Key != key {
					continue
				}
				n := native{e: e, bin: d.Binary, t: t, id: id, scope: t.Scope, rb: rb, target: r, plugin: kind == KindPlugin}
				if t.Scope == "project" {
					n.dir = r.Base
				}
				return n, nil
			}
		}
	}
	return native{}, fmt.Errorf("%s: no enabled native target of %s produces this entry", ui.SafeLine(path+"#"+key), ui.SafeLine(tool))
}
