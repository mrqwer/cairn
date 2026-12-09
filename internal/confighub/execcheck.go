package confighub

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mrqwer/cairn/internal/history"
	"github.com/mrqwer/cairn/internal/ui"
)

// execUnit is one piece of executable content a whole-file write would
// put into a tool file: its value hash (ValueHash of an entry, ContentHash
// of a file) and a label for the refusal.
type execUnit struct{ hash, label string }

// ExecWriteCheck refuses whole-file writes from history (restore, undo of
// an undo) that would put executable content into a tool file that is not
// there now and is not approved: every hook element, MCP server with a
// command, setting under an exec key or snippet file the write adds or
// changes must be exactly what a currently trusted step of the hub renders
// at that path (spec 12: nothing executable is written without an
// approval of its exact content). files are the writes: After is what
// would be written. It reads only.
func ExecWriteCheck(e Env, ds []Descriptor, files []history.FileChange) error {
	var need []execUnit
	for _, f := range files {
		if !f.AfterExists || isTrustFile(e, f.Path) || isHubFile(e, filepath.Clean(f.Path)) {
			continue
		}
		cur, err := os.ReadFile(f.Path)
		if err != nil {
			cur = nil
		}
		us := execUnits(e, ds, filepath.Clean(f.Path), cur, f.After)
		need = append(need, us...)
	}
	if len(need) == 0 {
		return nil
	}
	ok := trustedValues(e)
	var bad []string
	for _, u := range need {
		if !ok[u.hash] {
			bad = append(bad, u.label)
		}
	}
	if len(bad) == 0 {
		return nil
	}
	sort.Strings(bad)
	return fmt.Errorf("refused: it would write executable content that is not approved now: %s; apply the hub and approve it (cairn config trust <item>)",
		strings.Join(bad, ", "))
}

// trustedValues is "<path> NUL <hash>" of every value a currently trusted
// executable step renders (ValueHash of an entry, ContentHash of a file):
// what may be written back from history. A hub that does not load cleanly
// trusts nothing.
func trustedValues(e Env) map[string]bool {
	ok := map[string]bool{}
	h, _ := Load(e)
	if h.Broken {
		return ok
	}
	p, _ := BuildPlan(context.Background(), h, Filter{NoOrphans: true})
	for _, s := range p.Steps {
		if !s.Rendering.Executable || !s.Rendering.Trusted {
			continue
		}
		abs := s.Desired.Resolved.Abs
		if s.Rendering.Ownership == "native" {
			if s.Desired.Value != nil {
				ok[filepath.Clean(s.Rendering.Path)+"\x00"+s.Rendering.Key+"\x00"+ValueHash(s.Desired.Value)] = true
			}
			continue
		}
		if s.Desired.Value != nil {
			ok[abs+"\x00"+ValueHash(s.Desired.Value)] = true
		}
		if s.Desired.Bytes != nil {
			ok[abs+"\x00"+ContentHash(s.Desired.Bytes)] = true
		}
	}
	return ok
}

// execUnits lists the executable content of after (a whole tool file) that
// cur does not hold equally, for every enabled target producing path.
func execUnits(e Env, ds []Descriptor, path string, cur, after []byte) []execUnit {
	ms, err := targetsFor(e, ds, path, true)
	if err != nil {
		return nil
	}
	execKeys := map[string][]string{}
	for _, d := range ds {
		execKeys[d.Tool] = d.ExecKeys
	}
	var out []execUnit
	add := func(hash, label string) {
		// A path is cairn's own (Task 8 ruling): stripped of control
		// characters, never redacted.
		out = append(out, execUnit{hash: path + "\x00" + hash, label: ui.SafeLine(path + "#" + label)})
	}
	for _, m := range ms {
		t := m.Target
		switch {
		case t.Ownership == "entry" && (t.Format == "json" || t.Format == "toml"):
			format := docFormat(t, m.Rel)
			wd, err := parseDoc(format, after)
			if err != nil {
				continue
			}
			cd, err := parseDoc(format, cur)
			if err != nil {
				cd = map[string]any{}
			}
			switch {
			case t.Shape == "claude-hook":
				wh, _ := wd["hooks"].(map[string]any)
				ch, _ := cd["hooks"].(map[string]any)
				for ev, arr := range wh {
					have := map[string]int{}
					cArr, _ := ch[ev].([]any)
					for _, el := range cArr {
						have[ValueHash(el)]++
					}
					wArr, _ := arr.([]any)
					for _, el := range wArr {
						h := ValueHash(el)
						if have[h] > 0 {
							have[h]--
							continue
						}
						add(h, "hooks."+ev)
					}
				}
			case t.Kind == KindSetting:
				for _, k := range execKeys[m.Tool] {
					top, _, _ := strings.Cut(k, ".")
					wv, wok, _ := lookup(wd, top)
					cv, cok, _ := lookup(cd, top)
					if wok && (!cok || ValueHash(wv) != ValueHash(cv)) {
						add(ValueHash(wv), top)
					}
				}
			case t.Kind == KindMCP:
				parent, _, ok := strings.Cut(t.Key, ".{id}")
				if !ok {
					continue
				}
				wp, _, _ := lookup(wd, parent)
				cp, _, _ := lookup(cd, parent)
				wm, _ := wp.(map[string]any)
				cm, _ := cp.(map[string]any)
				for id, v := range wm {
					srv, _ := v.(map[string]any)
					if _, cmd := srv["command"]; !cmd {
						continue
					}
					if c, ok := cm[id]; ok && ValueHash(c) == ValueHash(v) {
						continue
					}
					add(ValueHash(v), parent+"."+id)
				}
			}
		case t.Kind == KindSnippet && t.Ownership == "file":
			if !bytes.Equal(cur, after) {
				add(ContentHash(after), "")
			}
		}
	}
	return out
}
