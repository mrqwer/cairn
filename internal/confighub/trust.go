package confighub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/agents/task"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// KindTrust is the history kind of cairn config trust and untrust.
const KindTrust = "config.trust"

// OwnTrust is the ownership of an op that changed one trust record: Key is
// the trust key, the hashes are the approved hashes before and after.
const OwnTrust = "trust"

// trustVersion is the format version of trust.json.
const trustVersion = 1

// maxTrustFile bounds the read of trust.json.
const maxTrustFile = 8 << 20

// ErrTrustCorrupt: trust.json cannot be read or parsed. Nothing counts as
// trusted then (fail closed), and nothing is written over it.
var ErrTrustCorrupt = errors.New("trust store unreadable")

// TrustStore is trust.json: per item key (<layer>:<kind>.<id>@<tool>) the
// sha256 of the canonical rendered value a human approved (spec 12). It is
// written atomically with mode 0600; callers that change it hold the
// confighub lock.
type TrustStore struct {
	Root fsx.Root
	Path string
}

type trustDoc struct {
	Version int               `json:"version"`
	Items   map[string]string `json:"items"`
}

// TrustFile is trust.json below the state directory.
func TrustFile(e Env) string { return filepath.Join(e.XDG.State, "confighub", "trust.json") }

// TrustDir is the directory of trust.json (a history base for config.trust
// events).
func TrustDir(e Env) string { return filepath.Dir(TrustFile(e)) }

// UndoBases is every base the history may touch for config.* events: the
// tool bases (HistoryBases), the hub layer directories, and the directory
// of trust.json when it exists (undo rewrites trust.json in the hook's
// Native step, keeping it 0600; restore refuses it).
func UndoBases(e Env, ds []Descriptor) []string {
	bases := append(HistoryBases(e, ds), HubDirs(e)...)
	if st, err := os.Stat(TrustDir(e)); err == nil && st.IsDir() {
		bases = append(bases, TrustDir(e))
	}
	return bases
}

// NewTrustStore is the trust store of e.
func NewTrustStore(e Env) TrustStore { return TrustStore{Path: TrustFile(e)} }

// TrustKey is the trust record key of item it for tool:
// <layer>:<ref>@<tool>, the layer of a project item naming its project
// (project/<id>, repo/<id>).
func TrustKey(it Item, tool string) string { return it.LayerKey() + ":" + it.Ref.String() + "@" + tool }

// TrustHash is the hex sha256 of a canonical trust value.
func TrustHash(v []byte) string {
	sum := sha256.Sum256(v)
	return hex.EncodeToString(sum[:])
}

// raw reads trust.json: its bytes and whether it exists.
func (t TrustStore) raw() ([]byte, bool, error) {
	b, err := t.Root.ReadFile(t.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, false, nil
	case err != nil:
		return nil, false, fmt.Errorf("%w: %s", ErrTrustCorrupt, safeMsg(err))
	case len(b) > maxTrustFile:
		return nil, false, fmt.Errorf("%w: larger than 8 MiB", ErrTrustCorrupt)
	}
	return b, true, nil
}

// parseTrust decodes trust.json bytes (none: empty).
func parseTrust(b []byte, exists bool) (map[string]string, error) {
	if !exists {
		return map[string]string{}, nil
	}
	var d trustDoc
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("%w: does not parse", ErrTrustCorrupt)
	}
	if d.Version != trustVersion {
		return nil, fmt.Errorf("%w: unknown version %d", ErrTrustCorrupt, d.Version)
	}
	if d.Items == nil {
		d.Items = map[string]string{}
	}
	return d.Items, nil
}

// encodeTrust is trust.json's bytes for items.
func encodeTrust(items map[string]string) []byte {
	if items == nil {
		items = map[string]string{}
	}
	b, _ := json.MarshalIndent(trustDoc{Version: trustVersion, Items: items}, "", "  ")
	return append(b, '\n')
}

// All is every trust record (a missing file: none).
func (t TrustStore) All() (map[string]string, error) {
	b, ok, err := t.raw()
	if err != nil {
		return nil, err
	}
	return parseTrust(b, ok)
}

// Trusted reports whether key is approved at exactly hash. An empty hash is
// never trusted.
func (t TrustStore) Trusted(key, hash string) (bool, error) {
	items, err := t.All()
	if err != nil {
		return false, err
	}
	return hash != "" && items[key] == hash, nil
}

// Set approves key at hash, replacing an earlier approval. The caller holds
// the confighub lock.
func (t TrustStore) Set(key, hash string) error {
	_, err := t.change(map[string]string{key: hash})
	return err
}

// Delete revokes key. The caller holds the confighub lock.
func (t TrustStore) Delete(key string) error {
	_, err := t.change(map[string]string{key: ""})
	return err
}

// trustChange is what change wrote: trust.json before and after.
type trustChange struct {
	before, after     []byte
	beforeOK, changed bool
	prev              map[string]string
}

// change sets each key to its hash ("" deletes it) and writes trust.json
// (0600, atomically) when anything differs.
func (t TrustStore) change(set map[string]string) (trustChange, error) {
	b, ok, err := t.raw()
	if err != nil {
		return trustChange{}, err
	}
	items, err := parseTrust(b, ok)
	if err != nil {
		return trustChange{}, err
	}
	tc := trustChange{before: b, beforeOK: ok, prev: map[string]string{}}
	for k, h := range set {
		tc.prev[k] = items[k]
		if items[k] == h {
			continue
		}
		tc.changed = true
		if h == "" {
			delete(items, k)
		} else {
			items[k] = h
		}
	}
	if !tc.changed {
		tc.after = b
		return tc, nil
	}
	tc.after = encodeTrust(items)
	if err := t.Root.WriteAtomic(t.Path, tc.after, 0o600); err != nil {
		return trustChange{}, fmt.Errorf("write %s: %s", cleanLine(t.Path), safeMsg(err))
	}
	return tc, nil
}

// trustOps are the ops of a trust change: one per key that changed.
func trustOps(path string, set map[string]string, tc trustChange) []Op {
	var keys []string
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var ops []Op
	for _, k := range keys {
		if tc.prev[k] == set[k] {
			continue
		}
		_, _, tool := parsePolicy(k)
		ops = append(ops, Op{Item: k, Tool: tool, Path: path, Key: k, Ownership: OwnTrust,
			BeforeHash: tc.prev[k], BeforeExists: tc.prev[k] != "", AfterHash: set[k], AfterExists: set[k] != ""})
	}
	return ops
}

// recordTrust writes the approvals (and revocations: hash "") and returns
// the snapshot and ops to record with the event. It runs under the
// confighub lock.
func recordTrust(e Env, set map[string]string) (*history.FileChange, []Op, error) {
	if len(set) == 0 {
		return nil, nil, nil
	}
	ts := NewTrustStore(e)
	tc, err := ts.change(set)
	if err != nil || !tc.changed {
		return nil, nil, err
	}
	fc := &history.FileChange{Path: ts.Path, Before: tc.before, After: tc.after, BeforeExists: tc.beforeOK, AfterExists: true}
	return fc, trustOps(ts.Path, set, tc), nil
}

// isTrustFile reports whether p is trust.json.
func isTrustFile(e Env, p string) bool { return filepath.Clean(p) == TrustFile(e) }

// undoTrust plans the undo of trust ops: a record still at the op's after
// hash gets its before hash back; at the before hash it is already undone;
// anything else (approved again meanwhile) is a conflict for that key.
// Nothing is written here: trust.json is rewritten (0600) by the returned
// func, under the confighub lock history holds.
func undoTrust(e Env, ops []Op) (undone, conflicts []Op, write func() error, err error) {
	items, err := NewTrustStore(e).All()
	if err != nil {
		return nil, nil, nil, err
	}
	set := map[string]string{}
	for _, op := range ops {
		now := items[op.Key]
		switch {
		case now == op.AfterHash && (op.AfterExists == (now != "")):
			set[op.Key] = op.BeforeHash
			undone = append(undone, op)
		case now == op.BeforeHash:
			undone = append(undone, op)
		default:
			conflicts = append(conflicts, op)
		}
	}
	write = func() error {
		if len(set) == 0 {
			return nil
		}
		_, err := NewTrustStore(e).change(set)
		return err
	}
	return undone, conflicts, write, nil
}

// TrustRecord is one row of cairn config trust ls.
type TrustRecord struct {
	Key   string `json:"key"`
	Hash  string `json:"hash"`
	State string `json:"state"` // current, stale or gone
}

// Trust states of a record in TrustList.
const (
	TrustCurrent = "current"
	TrustStale   = "stale"
	TrustGone    = "gone"
)

// TrustList lists the trust records with whether each still approves what
// the hub renders now (current), approves an older rendering (stale), or
// names an item the hub no longer has for that tool (gone). It reads only.
func TrustList(p Plan) ([]TrustRecord, error) {
	items, err := NewTrustStore(p.Hub.Env).All()
	if err != nil {
		return nil, err
	}
	now := map[string]string{}
	for _, s := range p.Steps {
		if s.trustKey != "" {
			now[s.trustKey] = s.trustHash
		}
	}
	var out []TrustRecord
	for k, h := range items {
		st := TrustGone
		if cur, ok := now[k]; ok {
			st = TrustStale
			if cur == h {
				st = TrustCurrent
			}
		}
		out = append(out, TrustRecord{Key: cleanLine(k), Hash: cleanLine(h), State: st})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// TrustPrompt is what a human approves for step s, shown exactly (spec
// 12): the item and tool, the target path and key, the command line one
// argument per line, env and header names with their literal values or
// what each reference names (a variable name, the secret command's argv
// one argument per line; never a resolved value: the files hold only
// references), url, event, matcher, plugin source, setting value or
// rendered content. Nothing is redacted, shortened or collapsed: every
// value is Go-quoted, so white space, newlines and control characters are
// visible as escapes and none reaches the terminal raw.
func TrustPrompt(s Step) string { return trustPrompt(s, false) }

// redactor is index.Redact when redact is set, else the identity.
func redactor(redact bool) func(string) string {
	if redact {
		return index.Redact
	}
	return func(v string) string { return v }
}

// redactArgv is argv as index.RedactArgv shows it when redact is set.
func redactArgv(argv []string, redact bool) []string {
	if !redact {
		return argv
	}
	return index.RedactArgv(argv)
}

// trustPrompt is TrustPrompt; with redact, index.Redact is applied to
// every value shown (an argument, a literal, a url, a block of content
// before it is split into lines) and a literal env or header value whose
// name says secret is masked. Names, references, the target and the
// item's own line are kept: redacting the prompt as a whole would mask
// the variable a reference names (env "X_TOKEN" = the variable ...).
func trustPrompt(s Step, redact bool) string {
	red := redactor(redact)
	it := s.Item
	var b strings.Builder
	line := func(indent, text string) { b.WriteString(indent + text + "\n") }
	q := strconv.Quote
	line("", fmt.Sprintf("%s for %s (%s layer, %s)", esc(it.Ref.String()), esc(s.Rendering.Tool), esc(it.Layer), esc(it.Source())))
	line("  ", "target: "+esc(targetLabel(s.Rendering.Path, s.Rendering.Key)))
	if it.Event != "" {
		line("  ", "event: "+q(red(it.Event)))
	}
	if it.Ref.Kind == KindHook || it.Matcher != "" {
		line("  ", "matcher: "+q(red(it.Matcher)))
	}
	if argv := argvOf(it); len(argv) > 0 {
		line("  ", "command line (one argument per line):")
		strs := make([]string, len(argv))
		for i, a := range argv {
			strs[i] = fmt.Sprint(a)
		}
		for _, a := range redactArgv(strs, redact) {
			line("    ", q(a))
		}
	}
	for _, kv := range []struct {
		name string
		m    map[string]Value
	}{{"env", it.Env}, {"headers", it.Headers}} {
		for _, k := range sortedKeys(kv.m) {
			v := kv.m[k]
			pre := ""
			if v.Prefix != "" {
				pre = ", prefix " + q(red(v.Prefix))
			}
			switch {
			case v.Env != "":
				line("  ", fmt.Sprintf("%s %s = the variable %s%s", kv.name, q(k), q(v.Env), pre))
			case len(v.SecretCmd) > 0:
				line("  ", fmt.Sprintf("%s %s = the output of this command%s (one argument per line):", kv.name, q(k), pre))
				for _, a := range redactArgv(v.SecretCmd, redact) {
					line("    ", q(a))
				}
			default:
				lit := q(red(v.Literal))
				if redact && v.Literal != "" && literalIsSecret(k, v.Literal) {
					lit = index.Mask
				}
				line("  ", fmt.Sprintf("%s %s = %s", kv.name, q(k), lit))
			}
		}
	}
	if it.URL != "" {
		line("  ", "url: "+q(red(it.URL)))
	}
	if it.PluginSource != "" {
		line("  ", "plugin source: "+q(red(it.PluginSource)))
	}
	if it.Marketplace != "" {
		line("  ", "marketplace: "+q(red(it.Marketplace)))
	}
	if it.Ref.Kind == KindSetting {
		line("  ", "value:")
		for _, l := range strings.Split(red(strings.TrimRight(string(pretty(it.Setting)), "\n")), "\n") {
			line("    ", esc(l))
		}
	}
	if d := s.Desired; d.Bytes != nil && it.Ref.Kind == KindSnippet {
		line("  ", "content (one line per line, quoted):")
		for _, l := range strings.Split(red(strings.TrimSuffix(string(d.Bytes), "\n")), "\n") {
			line("    ", q(l))
		}
	}
	return b.String()
}

// esc is s with every rune that is not printable (control characters,
// bidi overrides, invalid UTF-8) written as its Go escape.
func esc(s string) string {
	var b strings.Builder
	for i, r := range s {
		if r == utf8.RuneError {
			if _, n := utf8.DecodeRuneInString(s[i:]); n == 1 {
				fmt.Fprintf(&b, "\\x%02x", s[i])
				continue
			}
		}
		if strconv.IsPrint(r) {
			b.WriteRune(r)
			continue
		}
		e := strconv.QuoteRune(r)
		b.WriteString(e[1 : len(e)-1])
	}
	return b.String()
}

func targetLabel(path, key string) string {
	if key != "" {
		return path + "#" + key
	}
	return path
}

// TrustResult is what TrustItem or UntrustItem did: the event recorded
// (zero when none), the trust keys approved or revoked, and those already
// approved at their current hash.
type TrustResult struct {
	Event   history.Event
	Changed []string
	Already []string
	// Unrendered names the tools whose rendering cannot be computed now
	// (disabled or unsupported target, tool not set up): nothing to approve.
	Unrendered []string
}

// TrustItem is cairn config trust: the item's executable renderings (one
// per tool, narrowed by tools) are each shown to approve with TrustPrompt,
// without any lock; the approvals are then recorded in trust.json under
// the confighub lock with one config.trust event. An item from a repo
// proposal is left out (it needs TrustFromRepo, spec 12). With nothing new
// approved it returns ErrUnchanged.
func TrustItem(ctx context.Context, h Hub, ref Ref, tools []string, hs history.Store,
	approve func(s Step, shown string) (bool, error)) (TrustResult, error) {
	var res TrustResult
	sel, err := trustSteps(ctx, h, ref, tools, false, "")
	if err != nil {
		return res, err
	}
	res.Unrendered = sel.unrendered
	set := map[string]string{}
	for _, s := range sel.steps {
		switch {
		case s.Rendering.Trusted:
			res.Already = append(res.Already, cleanLine(s.trustKey))
			continue
		case set[s.trustKey] == s.trustHash:
			continue
		}
		ok, err := approve(s, TrustPrompt(s))
		if err != nil {
			return res, err
		}
		if ok {
			set[s.trustKey] = s.trustHash
		}
	}
	if len(set) == 0 {
		return res, ErrUnchanged
	}
	return commitTrust(ctx, h.Env, hs, "trust "+ref.String(), func() (map[string]string, error) { return set, nil }, res)
}

// trustSelection is what approving ref would ask about: the steps to show
// (in plan order; already approved ones included), the tools whose
// rendering cannot be computed now, and for a repo proposal of a
// non-executable item (repoFile) the project whose repo file is approved.
type trustSelection struct {
	steps      []Step
	unrendered []string
	repoFile   bool
	project    string
}

// trustSteps selects the steps of cairn config trust ref (fromRepo: with
// --from-repo, of project). It is shared by the approval and its preview,
// so both show the same renderings. It changes nothing.
func trustSteps(ctx context.Context, h Hub, ref Ref, tools []string, fromRepo bool, project string) (trustSelection, error) {
	var sel trustSelection
	p, err := BuildPlan(ctx, h, Filter{Items: []Ref{ref}, Tools: tools, Project: project, NoOrphans: true})
	if err != nil && !errors.Is(err, ErrInventoryCorrupt) {
		return sel, err
	}
	if fromRepo {
		return repoTrustSteps(p, ref, project)
	}
	executable, proposed := false, false
	for _, s := range p.Steps {
		if s.Item.Layer == LayerRepo {
			proposed = true
			continue
		}
		if !s.Rendering.Executable || s.trustKey == "" {
			continue
		}
		executable = true
		if s.trustHash == "" {
			sel.unrendered = append(sel.unrendered, cleanLine(s.Rendering.Tool+" ("+s.Rendering.State+")"))
			continue
		}
		sel.steps = append(sel.steps, s)
	}
	if !executable && proposed {
		return sel, fmt.Errorf("%s is proposed by a repository; approving it needs cairn config trust %s --from-repo", cleanLine(ref.String()), cleanLine(ref.String()))
	}
	if !executable {
		return sel, fmt.Errorf("%s runs no code for any of its tools; there is nothing to trust", cleanLine(ref.String()))
	}
	return sel, nil
}

// repoTrustSteps is trustSteps of a repo proposal.
func repoTrustSteps(p Plan, ref Ref, project string) (trustSelection, error) {
	var sel trustSelection
	var steps []Step
	var projects []string
	for _, s := range p.Steps {
		if s.Item.Layer != LayerRepo || s.Item.Ref.String() != ref.String() {
			continue
		}
		pid := strings.TrimPrefix(s.Item.Scope, "project:")
		if project != "" && pid != project {
			continue
		}
		steps = append(steps, s)
		if !slices.Contains(projects, pid) {
			projects = append(projects, pid)
		}
	}
	switch {
	case len(steps) == 0:
		return sel, fmt.Errorf("no repository proposes %s; approve the hub's own item with cairn config trust %s", cleanLine(ref.String()), cleanLine(ref.String()))
	case len(projects) > 1:
		sort.Strings(projects)
		return sel, fmt.Errorf("%s is proposed by the repositories of several projects (%s); choose one with --project", cleanLine(ref.String()), cleanLine(strings.Join(projects, ", ")))
	}
	sel.project = projects[0]
	if !steps[0].Rendering.Executable {
		sel.repoFile = true
		sel.steps = steps[:1]
		return sel, nil
	}
	for _, s := range steps {
		if s.trustHash == "" {
			sel.unrendered = append(sel.unrendered, cleanLine(s.Rendering.Tool+" ("+s.Rendering.State+")"))
			continue
		}
		sel.steps = append(sel.steps, s)
	}
	return sel, nil
}

// UntrustItem is cairn config untrust: every approval of ref (any layer,
// any tool) is revoked under the confighub lock with one config.trust
// event. With none it returns ErrUnchanged.
func UntrustItem(ctx context.Context, e Env, ref Ref, hs history.Store) (TrustResult, error) {
	return commitTrust(ctx, e, hs, "untrust "+ref.String(), func() (map[string]string, error) {
		items, err := NewTrustStore(e).All()
		if err != nil {
			return nil, err
		}
		set := map[string]string{}
		for k := range items {
			if _, r, _ := parsePolicy(k); r == ref.String() {
				set[k] = ""
			}
		}
		return set, nil
	}, TrustResult{})
}

// commitTrust takes the confighub lock, writes the trust changes that
// changes computes (under the lock) and records them as one config.trust
// event; when the event cannot be recorded, trust.json is put back.
func commitTrust(ctx context.Context, e Env, hs history.Store, sum string, changes func() (map[string]string, error), res TrustResult) (TrustResult, error) {
	release, err := WriterLockCtx(ctx, e.XDG, applyLockWait)()
	if err != nil {
		return res, err
	}
	defer release()
	set, err := changes()
	if err != nil {
		return res, err
	}
	fc, ops, err := recordTrust(e, set)
	if err != nil {
		return res, err
	}
	if fc == nil {
		return res, ErrUnchanged
	}
	for _, op := range ops {
		res.Changed = append(res.Changed, cleanLine(op.Key))
	}
	raw, err := json.Marshal(ops)
	if err == nil {
		res.Event, err = hs.AppendOps(KindTrust, sum, []history.FileChange{*fc}, raw)
	}
	if err != nil {
		res.Event, res.Changed = history.Event{}, nil
		if theirs, ours := rollback([]written{{base: TrustDir(e), rel: filepath.Base(fc.Path), fc: *fc}}); len(theirs)+len(ours) > 0 {
			return res, fmt.Errorf("record history: %w; trust.json could not be put back, check it with cairn config trust ls", err)
		}
		return res, fmt.Errorf("record history: %w; nothing was changed", err)
	}
	return res, nil
}

// TrustedFor reports whether item it's rendering for tool is executable
// and approved at the hash of what the hub renders now: the check of
// cairn config exec (the wrapper names its tool on its argv, so the one
// rendering that launched it is checked, not any tool's). The item is
// matched by reference, scope and layer, so a project's item never borrows
// the approval of the user's item of the same name. It reads only.
func TrustedFor(ctx context.Context, h Hub, it Item, tool string) (bool, error) {
	p, err := BuildPlan(ctx, h, Filter{Items: []Ref{it.Ref}, Tools: []string{tool}, NoOrphans: true})
	if err != nil && !errors.Is(err, ErrInventoryCorrupt) {
		return false, err
	}
	for _, s := range p.Steps {
		if s.Item.Ref.String() == it.Ref.String() && s.Rendering.Tool == tool &&
			s.Item.Scope == it.Scope && s.Item.LayerKey() == it.LayerKey() {
			return s.Rendering.Executable && s.Rendering.Trusted && s.Rendering.State != StateProposed, nil
		}
	}
	return false, nil
}

// RepoPrompt is what approving a repo proposal shows (spec 12): for an
// executable item its TrustPrompt, then the whole repo file it came from,
// every line quoted (nothing redacted, shortened or collapsed). Approving
// a non-executable item approves the repo file itself (the task store,
// R8), which also approves its [task] setup command.
func RepoPrompt(h Hub, s Step) string { return repoPrompt(h, s, false) }

// repoPrompt is RepoPrompt; redact as in trustPrompt, the repo file
// redacted as a whole before it is split into lines.
func repoPrompt(h Hub, s Step, redact bool) string {
	red := redactor(redact)
	var b strings.Builder
	l, _ := h.layerOf(s.Item)
	if s.Rendering.Executable {
		b.WriteString(trustPrompt(s, redact))
	} else {
		fmt.Fprintf(&b, "%s (%s layer, %s): approving it approves the whole repository file, its [task] setup command included\n",
			esc(s.Item.Ref.String()), esc(s.Item.LayerKey()), esc(s.Item.Source()))
	}
	if !s.Rendering.Executable {
		if argv := RepoSetup(h, s); len(argv) > 0 {
			b.WriteString("  setup command (cairn task runs it, one argument per line):\n")
			for _, a := range argv {
				b.WriteString("    " + strconv.Quote(red(a)) + "\n")
			}
		}
	}
	fmt.Fprintf(&b, "  proposed by %s (project %s), shown whole, one line per line, quoted:\n", esc(l.File), esc(l.Project))
	text := red(strings.TrimSuffix(string(l.data), "\n"))
	for _, line := range strings.Split(text, "\n") {
		b.WriteString("    " + strconv.Quote(line) + "\n")
	}
	return b.String()
}

// RepoSetup is the [task] setup argv of the repo file s's item came from
// (nil when there is none or it does not parse): approving that file for a
// non-executable item also lets cairn task run it.
func RepoSetup(h Hub, s Step) []string {
	l, ok := h.layerOf(s.Item)
	if !ok || l.data == nil {
		return nil
	}
	argv, err := task.SetupCommand(l.data)
	if err != nil {
		return nil
	}
	return argv
}

// TrustFromRepo is cairn config trust <item> --from-repo: the item as a
// repo proposes it (of project, or of the one repo that proposes it). An
// executable item is approved per tool at a hash that includes the whole
// repo file (one config.trust event, like TrustItem); for any other item
// the repo file itself is approved in the task (R8) trust store, which has
// no history. Each approval is asked with RepoPrompt, without any lock.
// With nothing approved it returns ErrUnchanged.
func TrustFromRepo(ctx context.Context, h Hub, ref Ref, project string, tools []string, hs history.Store,
	approve func(s Step, shown string) (bool, error)) (TrustResult, error) {
	var res TrustResult
	sel, err := trustSteps(ctx, h, ref, tools, true, project)
	if err != nil {
		return res, err
	}
	pid := sel.project
	if sel.repoFile {
		s := sel.steps[0]
		l, _ := h.layerOf(s.Item)
		if repoFileTrusted(h.Env, pid, l.RepoHash) {
			res.Already = append(res.Already, cleanLine("repo file of project "+pid))
			return res, ErrUnchanged
		}
		ok, err := approve(s, RepoPrompt(h, s))
		if err != nil || !ok {
			if err == nil {
				err = ErrUnchanged
			}
			return res, err
		}
		if err := repoTrustStore(h.Env).Trust(pid, l.RepoHash); err != nil {
			return res, fmt.Errorf("record the approval of %s: %s", cleanLine(l.File), safeMsg(err))
		}
		res.Changed = append(res.Changed, cleanLine("repo file of project "+pid))
		return res, nil
	}
	res.Unrendered = sel.unrendered
	set := map[string]string{}
	for _, s := range sel.steps {
		switch {
		case s.Rendering.Trusted:
			res.Already = append(res.Already, cleanLine(s.trustKey))
			continue
		case set[s.trustKey] == s.trustHash:
			continue
		}
		ok, err := approve(s, RepoPrompt(h, s))
		if err != nil {
			return res, err
		}
		if ok {
			set[s.trustKey] = s.trustHash
		}
	}
	if len(set) == 0 {
		return res, ErrUnchanged
	}
	return commitTrust(ctx, h.Env, hs, "trust "+ref.String()+" --from-repo", func() (map[string]string, error) { return set, nil }, res)
}

// TrustPreviewResult is cairn config trust <item> --preview: what the
// prompt of cairn config trust would show for each rendering, redacted,
// and the command that asks for real.
type TrustPreviewResult struct {
	Item       string
	Renderings []TrustShown
	Unrendered []string
	Command    string
}

// TrustShown is one rendering's prompt. Hidden is set when redaction
// changed it: the terminal prompt of cairn config trust shows it exactly.
type TrustShown struct {
	Tool, Target, Prompt string
	Trusted, Hidden      bool
}

// TrustPreview is what cairn config trust ref (fromRepo: --from-repo, of
// project) would show, step for step, with index.Redact applied to every
// value shown (see trustPrompt; Hidden when that changed it): it needs
// no terminal, takes no lock, writes nothing and records no event.
// Approving happens only at the CLI prompt, which shows the exact text.
func TrustPreview(ctx context.Context, h Hub, ref Ref, tools []string, fromRepo bool, project string) (TrustPreviewResult, error) {
	cmd := "cairn config trust " + cleanLine(ref.String())
	if fromRepo {
		cmd += " --from-repo"
		if project != "" {
			cmd += " --project " + cleanLine(project)
		}
	}
	res := TrustPreviewResult{Item: cleanLine(ref.String()), Renderings: []TrustShown{}, Unrendered: []string{}, Command: cmd}
	sel, err := trustSteps(ctx, h, ref, tools, fromRepo, project)
	if err != nil {
		return res, err
	}
	res.Unrendered = append(res.Unrendered, sel.unrendered...)
	seen := map[string]bool{}
	for _, s := range sel.steps {
		if k := s.trustKey + "\x00" + s.trustHash; s.trustKey != "" {
			if seen[k] {
				continue
			}
			seen[k] = true
		}
		exact, shown, trusted := TrustPrompt(s), trustPrompt(s, true), s.Rendering.Trusted
		if fromRepo {
			exact, shown = RepoPrompt(h, s), repoPrompt(h, s, true)
		}
		if sel.repoFile {
			l, _ := h.layerOf(s.Item)
			trusted = repoFileTrusted(h.Env, sel.project, l.RepoHash)
		}
		res.Renderings = append(res.Renderings, TrustShown{Tool: ui.SafeLine(s.Rendering.Tool),
			Target: ui.SafeLine(targetLabel(s.Rendering.Path, s.Rendering.Key)), Prompt: shown, Trusted: trusted, Hidden: shown != exact})
	}
	return res, nil
}
