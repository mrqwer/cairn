package confighub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mrqwer/cairn/internal/agents/index"
	"github.com/mrqwer/cairn/internal/history"
	"github.com/mrqwer/cairn/internal/inventory"
	"github.com/mrqwer/cairn/internal/ui"
)

// NativeOp is what an op of a native target (spec 8.3) keeps to undo it
// with the tool's own commands: the tool, the item id and scope, and the
// value read back before the change. BeforeValue is canonical JSON of what
// the tool's file held, recorded only when index.Redact leaves it
// unchanged (it would go on argv); without it undo of that target is
// refused with the fix cairn config apply.
type NativeOp struct {
	Tool         string          `json:"tool"`
	ID           string          `json:"id"`
	Scope        string          `json:"scope"`
	BeforeValue  json.RawMessage `json:"before_value,omitempty"`
	BeforeExists bool            `json:"before_exists"`
}

// Test seams: the bound of one native command, a hook run right after a
// native remove (an interrupt there), and the running-tool scan.
var (
	nativeTimeout     = 30 * time.Second
	afterNativeRemove func()
	runningTools      = scanRunning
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

// pluginEnabled is the value a plugin target's read-back must hold: the
// plugin installed and enabled in the tool's plugin state file.
var pluginEnabled = map[string]any{"enabled": true}

// nativeEnv is a native command's environment: PATH, HOME, LANG and the
// tools' own config directory variables when set. Nothing else of the
// caller's environment (tokens, keys) reaches the tool.
func nativeEnv(e Env, tmp string) []string {
	var env []string
	if v := e.getenv("PATH"); v != "" {
		env = append(env, "PATH="+v)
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
		if strings.ContainsAny(p, "{\"") {
			parts = parts[:i]
			break
		}
	}
	return cleanLine(strings.Join(parts, " "))
}

// RunNative runs one native command (spec 8.3): argv from the descriptor
// templates, no shell, its own process group, cwd dir (a fresh temporary
// directory when dir is ""), the environment of nativeEnv, at most
// nativeTimeout (30 s) after which the whole group is killed. It returns
// the combined output (at most 64 KiB); an error names the command and
// carries the first output line redacted, never the argv's values.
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
		return []byte(out.String()), ctx.Err()
	case err != nil:
		msg := firstLine(strings.TrimSpace(string([]byte(out.String()))))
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
// redactor finds nothing secret-looking in it.
func argvSafe(js []byte) bool { return index.Redact(string(js)) == string(js) }

// native is one native target being changed or undone: the tool, its
// target, the item id, scope and working directory, and the file the
// effect is read back from.
type native struct {
	e      Env
	d      Descriptor
	t      Target
	id     string
	scope  string
	dir    string
	rb     Resolved
	plugin bool
}

func (n native) run(ctx context.Context, tmpl []string, js []byte) error {
	if len(tmpl) == 0 {
		return nil
	}
	_, err := RunNative(ctx, n.e, nativeArgv(n.d.Binary, tmpl, n.id, n.scope, js), n.dir)
	return err
}

// add runs the add command with value js, then enable when the target has
// one (plugins: install, then enable).
func (n native) add(ctx context.Context, js []byte) error {
	if err := n.run(ctx, n.t.Add, js); err != nil {
		return err
	}
	return n.run(ctx, n.t.Enable, js)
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
// plugin that is no longer enabled.
func (n native) gone(v any, present bool) bool {
	return !present || n.plugin && ValueHash(v) != ValueHash(pluginEnabled)
}

func valueHashOf(v any, present bool) string {
	if !present {
		return ""
	}
	return ValueHash(v)
}

// nativeJSON is the value a step's add command takes: the rendered server
// for an MCP target; for a plugin its source and marketplace (the
// read-back value is only the enabled state).
func nativeJSON(s Step) ([]byte, error) {
	if s.Item.Ref.Kind == KindPlugin {
		v := map[string]any{"source": s.Item.PluginSource}
		if s.Item.Marketplace != "" {
			v["marketplace"] = s.Item.Marketplace
		}
		return CanonicalJSON(v)
	}
	return CanonicalJSON(s.Desired.Value)
}

// execNative changes one native target under the confighub lock (spec
// 8.3): the read-back value is re-read and compared with the plan's
// (compare-and-swap); an update is remove then add; a failed add, or an
// interrupt between remove and add, re-adds the value read before (when
// it can go on argv); finally the file is read back and must hold the
// desired value, else native-mismatch. A removal runs the remove command
// and needs the value gone. Every change is recorded in an op with the
// before value, so undo runs the inverse commands.
func execNative(ctx context.Context, e Env, d Descriptor, g *group, inv *inventory.Inventory, res *Result) outcome {
	s := g.steps[0]
	work := context.WithoutCancel(ctx)
	rb := s.readBack
	n := native{e: e, d: d, t: s.Desired.Resolved.Target, id: s.Item.Ref.ID, scope: s.Rendering.Scope, rb: rb,
		plugin: s.Item.Ref.Kind == KindPlugin}
	if n.scope == "" {
		n.scope = "user"
	}
	if n.scope == "project" {
		n.dir = s.Desired.Resolved.Base
	}
	label := ui.SafeLine(g.path + "#" + g.key)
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
	beforeHash := valueHashOf(cur, present)
	var beforeJS []byte
	if present {
		js, err := CanonicalJSON(cur)
		if err == nil && argvSafe(js) {
			beforeJS = js
		}
	}
	op := &Op{Item: g.policy(), Tool: g.tools(), Path: g.path, Key: g.key, Ownership: "native",
		BeforeHash: beforeHash, BeforeExists: present, InvBefore: recordOf(prev, owned),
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
	putBack := func() string {
		if !present {
			return ""
		}
		if beforeJS == nil {
			return "; the earlier value could not be put back without a secret on argv, put it back by hand"
		}
		if err := n.add(work, beforeJS); err != nil {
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
			return fail(StateNativeMismatch, label+": still present after "+nativeLabel(append([]string{d.Binary}, n.t.Remove...)))
		}
		o.op = op // the record is dropped even when the value was gone already
		return o
	}

	js, err := nativeJSON(s)
	if err != nil || !argvSafe(js) {
		return skipped(StateMalformed, label+": the value cannot be put on argv")
	}
	if present && beforeJS == nil {
		// Only a hand edit holds a secret: removing it could not be undone
		// without the secret on argv (visible in ps).
		return skipped(StateEdited, label+": the present value holds a literal secret; cairn will not remove what it could only put back with the secret on argv; change it with the tool by hand")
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
	if err := n.add(work, js); err != nil {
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
				n := native{e: e, d: d, t: t, id: id, scope: t.Scope, rb: rb, plugin: kind == KindPlugin}
				if t.Scope == "project" {
					n.dir = r.Base
				}
				return n, nil
			}
		}
	}
	return native{}, fmt.Errorf("%s: no enabled native target of %s produces this entry", ui.SafeLine(path+"#"+key), ui.SafeLine(tool))
}

// nativeUndo is one native op to invert in the undo hook's Native step.
type nativeUndo struct {
	n  native
	op Op
}

// undoNative decides one native op of an undo (it runs nothing): the value
// at the op's after state is to be put back (returned), at the before
// state it is done, anything else is a conflict. refused is set when the
// earlier value was not recorded (it held a secret).
func (u *undoer) undoNative(op Op) (todo *nativeUndo, state, refused string, err error) {
	if op.Native == nil {
		return nil, "", "", fmt.Errorf("%s: native op without its native record", ui.SafeLine(op.Path))
	}
	_, ref, _ := parsePolicy(op.Item)
	r, perr := ParseRef(ref)
	if perr != nil || r.ID != op.Native.ID {
		return nil, "", "", fmt.Errorf("%s: native op of an unknown item", ui.SafeLine(op.Path))
	}
	n, err := nativeTargetFor(u.e, u.ds, op.Native.Tool, r.Kind, op.Native.ID, op.Path, op.Key)
	if err != nil {
		return nil, "", "", err
	}
	if _, serr := os.Stat(n.rb.Base); serr != nil {
		return nil, "", "", fmt.Errorf("%w: base directory %s does not exist; is the volume mounted?", history.ErrRootMissing, ui.SafeLine(n.rb.Base))
	}
	v, present, _, _, st, _ := n.read()
	if st != "" {
		return nil, undoConflict, "", nil
	}
	h := valueHashOf(v, present)
	at := func(exists bool, hash string) bool {
		if !exists {
			return n.gone(v, present)
		}
		return present && h != "" && h == hash
	}
	if !at(op.AfterExists, op.AfterHash) {
		if at(op.BeforeExists, op.BeforeHash) {
			return nil, undoDone, "", nil
		}
		return nil, undoConflict, "", nil
	}
	if op.BeforeExists == op.AfterExists && op.BeforeHash == op.AfterHash {
		return nil, undoDone, "", nil
	}
	if op.BeforeExists && (len(op.Native.BeforeValue) == 0 || !argvSafe(op.Native.BeforeValue)) {
		return nil, "", ui.SafeLine(op.Path+" "+op.Key) + ": its earlier value was not recorded (it held a secret); run cairn config apply", nil
	}
	return &nativeUndo{n: n, op: op}, undoWrite, "", nil
}

// run inverts one native op with the tool's commands (bounded by
// nativeTimeout each) and reads the result back.
func (nu nativeUndo) run() error {
	ctx := context.Background()
	n, op := nu.n, nu.op
	label := ui.SafeLine(op.Path + "#" + op.Key)
	if op.AfterExists {
		if err := n.remove(ctx); err != nil {
			return fmt.Errorf("%s: %s", label, err.Error())
		}
	}
	if op.BeforeExists {
		if err := n.add(ctx, op.Native.BeforeValue); err != nil {
			return fmt.Errorf("%s: %s", label, err.Error())
		}
	}
	v, present, _, _, st, why := n.read()
	switch {
	case st != "":
		return fmt.Errorf("%s: %s", label, why)
	case op.BeforeExists && (!present || ValueHash(v) != op.BeforeHash):
		return fmt.Errorf("%s: %s", label, StateNativeMismatch+": the tool's file does not hold the earlier value")
	case !op.BeforeExists && !n.gone(v, present):
		return fmt.Errorf("%s: %s", label, StateNativeMismatch+": still present after the remove")
	}
	return nil
}
