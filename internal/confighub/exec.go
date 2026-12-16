package confighub

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// Test seams: the exec of the server and the path of the cairn binary the
// wrapper rendering names. The path is resolved through symlinks (spec
// 11), so a package manager's versioned store path is what the wrapper
// names: after an upgrade that moves the binary the wrapper renderings
// show pending until the next apply rewrites them.
var (
	execve    = execx.Exec
	cairnPath = func() (string, error) {
		p, err := os.Executable()
		if err != nil {
			return "", err
		}
		return filepath.EvalSymlinks(p)
	}
)

// SetExecForTest is a test seam: only _test.go files may call it. It
// replaces the exec of the server; it returns a restore func.
func SetExecForTest(f func(path string, argv, env []string) error) (restore func()) {
	old := execve
	execve = f
	return func() { execve = old }
}

// SetCairnPathForTest is a test seam: only _test.go files may call it. It
// replaces the lookup of the cairn binary the wrapper rendering names.
func SetCairnPathForTest(f func() (string, error)) (restore func()) {
	old := cairnPath
	cairnPath = f
	return func() { cairnPath = old }
}

// wrapperArgs is the argv after the cairn binary of an MCP server rendered
// through the wrapper: cairn config exec --tool <tool> <item> -- <command>
// <args>... The tool is on the argv so the wrapper checks the approval of
// exactly the rendering that started it (decision: an approval for one
// tool never lets the server start from another tool's file).
//
// A project item's wrapper also names its scope (--scope project:<id>), so
// the wrapper starts exactly that item with its own env references, never
// the user's item of the same name and command line (nor the reverse: no
// --scope is the user scope). User wrappers keep their argv.
func wrapperArgs(it Item, tool string) []string {
	out := []string{"config", "exec", "--tool", tool}
	if it.Scope != "" && it.Scope != "user" {
		out = append(out, "--scope", it.Scope)
	}
	out = append(out, it.Ref.String(), "--", it.Command)
	return append(out, it.Args...)
}

// Exec is cairn config exec: the wrapper an MCP server whose references a
// target cannot expand is rendered as. argv (what follows --) must equal
// the item's command and args, else it is refused; trusted(item, tool)
// must approve the item for that tool at its current hash, else it is refused as
// changed since approval. tool is the tool whose rendering started the
// wrapper (--tool); the item must render for it. The env values are resolved (ResolveRefs) and
// set in the server's environment, and the server replaces this process
// (execve, no shell). No value is ever printed or put on argv.
func Exec(ctx context.Context, h Hub, ref Ref, tool string, argv []string, trusted func(Item, string) (bool, error)) error {
	return ExecIn(ctx, h, ref, tool, "user", argv, trusted)
}

// ExecIn is Exec of the item of scope ("user" or "project:<id>", what the
// wrapper's --scope names): an item of another scope is never started,
// whatever its command line.
func ExecIn(ctx context.Context, h Hub, ref Ref, tool, scope string, argv []string, trusted func(Item, string) (bool, error)) error {
	if scope == "" {
		scope = "user"
	}
	if pid, ok := strings.CutPrefix(scope, "project:"); scope != "user" && (!ok || !ValidID(pid)) {
		return fmt.Errorf("invalid scope %q: want user or project:<id>", ui.SafeLine(scope))
	}
	// The item of that name and scope whose command line is argv and that
	// renders for tool is started when approved at its current hash.
	var cands []Item
	found, cmdItem := false, false
	for _, x := range h.Items {
		if x.Ref.String() != ref.String() || x.Scope != scope {
			continue
		}
		found = true
		if ref.Kind != KindMCP || x.Command == "" {
			continue
		}
		cmdItem = true
		if slices.Equal(argv, append([]string{x.Command}, x.Args...)) {
			cands = append(cands, x)
		}
	}
	name := ui.SafeLine(ref.String())
	switch {
	case !found:
		return fmt.Errorf("no item %s in the hub", name)
	case !cmdItem:
		return fmt.Errorf("%s is not an MCP server with a command", name)
	case len(cands) == 0:
		return fmt.Errorf("refused: the command line differs from %s in the hub; run cairn config apply", name)
	}
	var it Item
	rendered, ok := false, false
	for _, c := range cands {
		if tool == "" || !slices.Contains(c.Tools, tool) {
			continue
		}
		rendered = true
		t, err := trusted(c, tool)
		if err != nil {
			return fmt.Errorf("%s: trust: %s", name, safeMsg(err))
		}
		if t {
			it, ok = c, true
			break
		}
	}
	if !rendered {
		return fmt.Errorf("refused: %s is not rendered for tool %q; run cairn config apply", name, ui.SafeLine(tool))
	}
	if !ok {
		return fmt.Errorf("refused: %s changed since approval; run cairn config trust %s", name, name)
	}
	vals, err := ResolveRefs(ctx, h.Env, it.Env)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	bin, err := lookPath(h.Env, it.Command)
	if err != nil {
		return fmt.Errorf("%s: command %s not found", name, ui.SafeLine(it.Command))
	}
	env := make([]string, 0, len(vals))
	for _, kv := range environ() {
		k, _, _ := strings.Cut(kv, "=")
		if _, set := vals[k]; !set {
			env = append(env, kv)
		}
	}
	for _, k := range sortedKeys(vals) {
		env = append(env, k+"="+vals[k])
	}
	if err := execve(bin, argv, env); err != nil {
		var errno syscall.Errno
		if errors.As(err, &errno) {
			return fmt.Errorf("%s: exec %s: %s", name, ui.SafeLine(it.Command), errno.Error())
		}
		return fmt.Errorf("%s: exec %s failed", name, ui.SafeLine(it.Command))
	}
	return nil
}
