package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/view"
)

const applyHub = "version = 1\n[context.base]\ntools = [\"claude\"]\n[skill.review]\ntools = [\"claude\"]\n"

const skillBody = "---\nname: review\ndescription: d\n---\nbody\n"

// applyEnv is a hub with a context block (appended to the user's own
// CLAUDE.md) and a skill directory.
func applyEnv(t *testing.T) string {
	t.Helper()
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), applyHub)
	hubPut(t, filepath.Join(hubDir(dir), "context", "base.md"), "Base\n")
	hubPut(t, filepath.Join(hubDir(dir), "skills", "review", "SKILL.md"), skillBody)
	hubPut(t, filepath.Join(dir, ".claude", "CLAUDE.md"), "mine\n")
	return dir
}

func setTTY(t *testing.T, v bool) {
	t.Helper()
	old := hubStdinTTY
	hubStdinTTY = func(*cobra.Command) bool { return v }
	t.Cleanup(func() { hubStdinTTY = old })
}

func hubExit(err error) int {
	var ee *ExitError
	if err == nil {
		return 0
	}
	if asExit(err, &ee) {
		return ee.Code
	}
	return 1
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestApplyDryRunEqualsDiff(t *testing.T) {
	dir := applyEnv(t)
	d, err := runHost(t, "", "config", "diff")
	if err != nil {
		t.Fatalf("%v\n%s", err, d)
	}
	a, err := runHost(t, "", "config", "apply", "--dry-run")
	if err != nil || a != d {
		t.Fatalf("%v\ndiff:\n%s\napply --dry-run:\n%s", err, d, a)
	}
	if !strings.Contains(d, "+ Base") || !strings.Contains(d, "context.base") {
		t.Fatalf("no diff shown:\n%s", d)
	}
	if got := readFile(t, filepath.Join(dir, ".claude", "CLAUDE.md")); got != "mine\n" {
		t.Fatalf("dry run wrote: %q", got)
	}
	dj, err := runHost(t, "", "config", "diff", "--json")
	if err != nil {
		t.Fatal(err)
	}
	aj, err := runHost(t, "", "config", "apply", "--dry-run", "--json")
	if err != nil || aj != dj {
		t.Fatalf("%v\n%s\n%s", err, dj, aj)
	}
}

func TestDiffExitCode3(t *testing.T) {
	applyEnv(t)
	if _, err := runHost(t, "", "config", "diff"); err != nil {
		t.Fatalf("plain diff exits 0: %v", err)
	}
	if _, err := runHost(t, "", "config", "diff", "--exit-code"); hubExit(err) != 3 {
		t.Fatalf("want 3, got %v", err)
	}
	if _, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatal(err)
	}
	if out, err := runHost(t, "", "config", "diff", "--exit-code"); err != nil || !strings.Contains(out, "nothing to change") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestApplyNonTTYNeedsYes(t *testing.T) {
	dir := applyEnv(t)
	setTTY(t, false)
	out, err := runHost(t, "y\n", "config", "apply")
	if hubExit(err) != 1 || err == nil || !strings.Contains(out+err.Error(), "--yes") {
		t.Fatalf("want refusal exit 1: %v\n%s", err, out)
	}
	if got := readFile(t, filepath.Join(dir, ".claude", "CLAUDE.md")); got != "mine\n" {
		t.Fatalf("wrote without confirmation: %q", got)
	}
	// --json is not interactive either.
	if _, err := runHost(t, "y\n", "config", "apply", "--json"); hubExit(err) != 1 {
		t.Fatalf("json without --yes: %v", err)
	}
}

func TestApplyAsksOnTerminal(t *testing.T) {
	dir := applyEnv(t)
	setTTY(t, true)
	out, err := runHost(t, "n\n", "config", "apply")
	if err != nil || !strings.Contains(out, "Apply these changes? [y/N]") || !strings.Contains(out, "appends to your file") || !strings.Contains(out, "+ Base") {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFile(t, filepath.Join(dir, ".claude", "CLAUDE.md")); got != "mine\n" {
		t.Fatalf("declined but wrote: %q", got)
	}
	// "y" for the plan, "y" again for the block appended to a file cairn did not create.
	out, err = runHostCtx(t, context.Background(), &lineReader{lines: []string{"y\n", "y\n"}}, "config", "apply")
	if err != nil || !strings.Contains(out, "wrote ") {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFile(t, filepath.Join(dir, ".claude", "CLAUDE.md")); !strings.Contains(got, "Base") || !strings.HasPrefix(got, "mine\n") {
		t.Fatalf("%q", got)
	}
}

func TestApplyNothingExit0(t *testing.T) {
	applyEnv(t)
	if _, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatal(err)
	}
	out, err := runHost(t, "", "config", "apply", "--yes")
	if err != nil || strings.Count(out, "nothing to") != 1 || !strings.Contains(out, "nothing to apply") {
		t.Fatalf("one line expected: %v\n%s", err, out)
	}
}

func TestApplyExit4WhenSkipped(t *testing.T) {
	dir := applyEnv(t)
	if _, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(dir, ".claude", "skills", "review", "SKILL.md")
	hubPut(t, skill, skillBody+"my edit\n")
	hubPut(t, filepath.Join(hubDir(dir), "skills", "review", "SKILL.md"), skillBody+"new\n")
	hubPut(t, filepath.Join(hubDir(dir), "context", "base.md"), "Base v2\n")
	out, err := runHost(t, "", "config", "apply", "--yes")
	if hubExit(err) != 4 {
		t.Fatalf("want exit 4, got %v\n%s", err, out)
	}
	if !strings.Contains(out, "wrote ") ||
		!strings.Contains(out, "skipped ") ||
		!strings.Contains(out, "fix: cairn config apply --overwrite") {
		t.Fatalf("%s", out)
	}
	if got := readFile(t, skill); !strings.Contains(got, "my edit") {
		t.Fatalf("hand edit replaced: %q", got)
	}
}

func TestApplyOverwriteShowsReplacedFile(t *testing.T) {
	dir := applyEnv(t)
	if _, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(dir, ".claude", "skills", "review")
	hubPut(t, filepath.Join(skillDir, "SKILL.md"), skillBody+"my edit\n")
	if _, err := runHost(t, "", "config", "apply", "--yes", "--overwrite", filepath.Join(dir, "nowhere")); err == nil {
		t.Fatal("overwrite of a path that is not a target must be an error")
	}
	out, err := runHost(t, "", "config", "apply", "--yes", "--overwrite", skillDir)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	i, j := strings.Index(out, "my edit"), strings.Index(out, "wrote ")
	if i < 0 || j < 0 || i > j || !strings.Contains(out, "replaces your edits: ") {
		t.Fatalf("diff and replaced file must come before the write:\n%s", out)
	}
	if got := readFile(t, filepath.Join(skillDir, "SKILL.md")); strings.Contains(got, "my edit") || !strings.Contains(got, "body") {
		t.Fatalf("%q", got)
	}
}

// lineReader returns one line per Read, like a terminal, so that two
// prompts in a row each get their own answer.
type lineReader struct{ lines []string }

func (r *lineReader) Read(p []byte) (int, error) {
	if len(r.lines) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.lines[0])
	r.lines[0] = r.lines[0][n:]
	if r.lines[0] == "" {
		r.lines = r.lines[1:]
	}
	return n, nil
}

func runHostCtx(t *testing.T, ctx context.Context, in io.Reader, args ...string) (string, error) {
	t.Helper()
	cmd := NewRootCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetIn(in)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(ctx)
	return buf.String(), err
}

func TestApplyInterruptExit130(t *testing.T) {
	dir := applyEnv(t)
	// The interrupt arrives after the plan is shown: once while asking, once
	// before the engine takes the lock.
	for _, args := range [][]string{{"config", "apply"}, {"config", "apply", "--yes"}} {
		ctx, cancel := context.WithCancel(context.Background())
		old := hubStdinTTY
		hubStdinTTY = func(*cobra.Command) bool { cancel(); return len(args) == 2 }
		out, err := runHostCtx(t, ctx, strings.NewReader(""), args...)
		hubStdinTTY = old
		cancel()
		if hubExit(err) != 130 || !strings.Contains(out, "interrupted") && len(args) == 3 {
			t.Fatalf("%v: want 130, got %v\n%s", args, err, out)
		}
		if got := readFile(t, filepath.Join(dir, ".claude", "CLAUDE.md")); got != "mine\n" {
			t.Fatalf("wrote after interrupt: %q", got)
		}
	}
}

func TestApplyUnknownItemAndTool(t *testing.T) {
	applyEnv(t)
	out, err := runHost(t, "", "config", "apply", "--yes", "--item", "skill.nope")
	if err == nil || !strings.Contains(err.Error(), "no item skill.nope") {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := runHost(t, "", "config", "apply", "--yes", "--tool", "nosuchtool"); err == nil {
		t.Fatal("unknown tool must be an error")
	}
	if _, err := runHost(t, "", "config", "rm", "--yes", "skill.nope"); err == nil || !strings.Contains(err.Error(), "no item skill.nope") {
		t.Fatalf("%v", err)
	}
}

func TestApplyItemFilter(t *testing.T) {
	dir := applyEnv(t)
	out, err := runHost(t, "", "config", "apply", "--yes", "--item", "skill.review")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFile(t, filepath.Join(dir, ".claude", "CLAUDE.md")); got != "mine\n" {
		t.Fatalf("context written though only the skill was asked: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, ".claude", "skills", "review", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	// --target narrows to one path.
	out, err = runHost(t, "", "config", "diff", filepath.Join(dir, ".claude", "CLAUDE.md"))
	if err != nil || !strings.Contains(out, "context.base") || strings.Contains(out, "skill.review") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestApplyUndoRestoresBytes(t *testing.T) {
	dir := applyEnv(t)
	claude := filepath.Join(dir, ".claude", "CLAUDE.md")
	if _, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatal(err)
	}
	if readFile(t, claude) == "mine\n" {
		t.Fatal("not applied")
	}
	h, err := runHost(t, "", "history")
	if err != nil || !strings.Contains(h, "config.apply") {
		t.Fatalf("history kind: %v\n%s", err, h)
	}
	if out, err := runHost(t, "", "undo"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFile(t, claude); got != "mine\n" {
		t.Fatalf("undo did not restore: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, ".claude", "skills", "review")); !os.IsNotExist(err) {
		t.Fatalf("skill dir remains: %v", err)
	}
}

func TestUndoConfigPartialConflictMessage(t *testing.T) {
	dir := applyEnv(t)
	if _, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatal(err)
	}
	hubPut(t, filepath.Join(dir, ".claude", "skills", "review", "SKILL.md"), "someone else wrote this\n")
	out, err := runHost(t, "", "undo")
	if hubExit(err) != 1 || !strings.Contains(out, "left alone because they changed") || !strings.Contains(out, "cairn history restore <id>") {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFile(t, filepath.Join(dir, ".claude", "CLAUDE.md")); got != "mine\n" {
		t.Fatalf("the unchanged target must be undone: %q", got)
	}
}

func TestApplyJSONRedacted(t *testing.T) {
	dir := applyEnv(t)
	tok := "ghp_" + strings.Repeat("A1b2", 9)
	hubPut(t, filepath.Join(hubDir(dir), "context", "base.md"), "Base\ntoken "+tok+"\n")
	d, err := runHost(t, "", "config", "diff")
	if err != nil || strings.Contains(d, tok) || !strings.Contains(d, "token [redacted]") {
		t.Fatalf("the diff must show the secret line masked: %v\n%s", err, d)
	}
	dj, err := runHost(t, "", "config", "diff", "--json")
	if err != nil || strings.Contains(dj, tok) || !strings.Contains(dj, "token [redacted]") {
		t.Fatalf("%v\n%s", err, dj)
	}
	out, err := runHost(t, "", "config", "apply", "--yes", "--json")
	if err != nil || strings.Contains(out, tok) {
		t.Fatalf("%v\n%s", err, out)
	}
	var got struct {
		Plan struct {
			Items []struct{ Renderings []struct{ Diff string } }
		}
		Written []map[string]any `json:"written"`
	}
	if jerr := json.Unmarshal([]byte(out), &got); jerr != nil || len(got.Written) == 0 || len(got.Plan.Items) == 0 {
		t.Fatalf("%v\n%s", jerr, out)
	}
	for _, it := range got.Plan.Items {
		for _, r := range it.Renderings {
			if strings.Contains(r.Diff, tok) {
				t.Fatal("diff in json leaks")
			}
		}
	}
}

func TestApplyJSONShape(t *testing.T) {
	applyEnv(t)
	out, err := runHost(t, "", "config", "apply", "--yes", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, k := range []string{"plan", "written", "skipped", "warnings", "event", "interrupted", "unchanged"} {
		if _, ok := got[k]; !ok {
			t.Errorf("missing %q in %s", k, out)
		}
	}
}

func TestApplyErrorQuotingFileIsRedacted(t *testing.T) {
	dir, _ := hubTestEnv(t)
	tok := "ghp_" + strings.Repeat("Z9y8", 9)
	// The token sits on the failing line (3), which the parser rejects.
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n[mcp.x]\nenv = \""+tok+"\n")
	for _, args := range [][]string{{"config", "apply", "--yes"}, {"config", "diff"}, {"config", "rm", "--yes", "mcp.x"}, {"config", "release", "--yes", "mcp.x"}} {
		out, err := runHost(t, "", args...)
		if err == nil && args[1] != "release" {
			t.Fatalf("%v must fail:\n%s", args, out)
		}
		all := out
		if err != nil {
			all += err.Error()
		}
		if strings.Contains(all, tok) {
			t.Fatalf("%v leaked a token: %v\n%s", args, err, out)
		}
		if args[1] != "release" && !strings.Contains(all, "hub.toml:3") {
			t.Fatalf("%v: the failing line is not named:\n%s", args, all)
		}
	}
}

func TestDiffTargetInsideAndUnknown(t *testing.T) {
	dir := applyEnv(t)
	if _, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(dir, ".claude", "skills", "review", "SKILL.md")
	hubPut(t, skill, skillBody+"my edit\n")
	out, err := runHost(t, "", "config", "diff", skill, "--exit-code")
	if hubExit(err) != 3 || strings.Contains(out, "nothing to change") {
		t.Fatalf("a file inside a target selects it: %v\n%s", err, out)
	}
	if out, err := runHost(t, "", "config", "diff", filepath.Join(dir, ".claude", "nowhere"), "--exit-code"); hubExit(err) != 1 || err == nil || !strings.Contains(err.Error(), "no target at") {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := runHost(t, "", "config", "diff", "CLAUDE.md"); err == nil {
		t.Fatal("a bare word is an item name; unknown is an error")
	}
	if _, err := runHost(t, "", "config", "apply", "--yes", "--exit-code"); err == nil || !strings.Contains(err.Error(), "--exit-code") {
		t.Fatalf("apply must reject --exit-code: %v", err)
	}
}

func TestApplyRemovalsAndOrphansUnderFilter(t *testing.T) {
	dir := applyEnv(t)
	if _, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(dir, ".claude", "skills", "review")
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n[context.base]\ntools = [\"claude\"]\n")
	// A filter never removes what is gone from the hub.
	if out, err := runHost(t, "", "config", "apply", "--yes", "--tool", "claude"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := os.Stat(skillDir); err != nil {
		t.Fatalf("a filtered apply removed an orphan: %v", err)
	}
	if _, err := runHost(t, "", "config", "apply", "--yes", "--target", filepath.Join(dir, ".claude", "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(skillDir); err != nil {
		t.Fatalf("--target removed an orphan: %v", err)
	}
	out, err := runHost(t, "", "config", "apply", "--yes")
	if err != nil || !strings.Contains(out, "removed ") || strings.Contains(out, "wrote ") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestApplyFixHintCopyPasteableWithRandomHome(t *testing.T) {
	base, _ := hubTestEnv(t)
	home := filepath.Join(base, "Q7xK2pLm9ZrT4vWb8N3c")
	t.Setenv("HOME", home)
	for env, sub := range map[string]string{"XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "XDG_DATA_HOME": "data", "XDG_CACHE_HOME": "cache", "XDG_RUNTIME_DIR": "run"} {
		t.Setenv(env, filepath.Join(home, sub))
	}
	hubPut(t, filepath.Join(hubDir(home), "hub.toml"), applyHub)
	hubPut(t, filepath.Join(hubDir(home), "context", "base.md"), "Base\n")
	hubPut(t, filepath.Join(hubDir(home), "skills", "review", "SKILL.md"), skillBody)
	hubPut(t, filepath.Join(home, ".claude", "CLAUDE.md"), "mine\n")
	if _, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(home, ".claude", "skills", "review")
	hubPut(t, filepath.Join(skillDir, "SKILL.md"), "edited\n")
	out, _ := runHost(t, "", "config", "diff")
	if strings.Contains(out, "[redacted]") && strings.Contains(out, "fix:") && !strings.Contains(out, "fix: cairn config apply --overwrite "+skillDir) {
		t.Fatalf("fix hint masked:\n%s", out)
	}
	if !strings.Contains(out, "fix: cairn config apply --overwrite "+skillDir) {
		t.Fatalf("no copy-pasteable fix:\n%s", out)
	}
	j, _ := runHost(t, "", "config", "diff", "--json")
	if !strings.Contains(j, `"path": "`+skillDir+`"`) && !strings.Contains(j, `"path":"`+skillDir+`"`) {
		t.Fatalf("json path masked:\n%s", j)
	}
	// The printed hint works as typed.
	if out, err := runHost(t, "", "config", "apply", "--yes", "--overwrite", skillDir); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestUndoConfigPrintsConfigCommand(t *testing.T) {
	applyEnv(t)
	if _, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatal(err)
	}
	out, err := runHost(t, "", "undo")
	if err != nil || !strings.Contains(out, "cairn config apply") || strings.Contains(out, "Run: cairn sync") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestRmJSONHasNoNullArrays(t *testing.T) {
	applyEnv(t)
	if _, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatal(err)
	}
	out, err := runHost(t, "", "config", "rm", "--yes", "--json", "skill.review")
	if err != nil || strings.Contains(out, "null") {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestApplyPruneAll(t *testing.T) {
	dir := applyEnv(t)
	if _, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatal(err)
	}
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n")
	out, err := runHost(t, "", "config", "apply", "--yes")
	if hubExit(err) != 1 || !strings.Contains(out+err.Error(), "--prune-all") {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, serr := os.Stat(filepath.Join(dir, ".claude", "skills", "review", "SKILL.md")); serr != nil {
		t.Fatalf("removed without --prune-all: %v", serr)
	}
	if out, err := runHost(t, "", "config", "apply", "--yes", "--prune-all"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, serr := os.Stat(filepath.Join(dir, ".claude", "skills", "review")); !os.IsNotExist(serr) {
		t.Fatalf("not pruned: %v", serr)
	}
}

func TestRmPrintsUndo(t *testing.T) {
	dir := applyEnv(t)
	if _, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatal(err)
	}
	setTTY(t, false)
	if _, err := runHost(t, "y\n", "config", "rm", "skill.review"); hubExit(err) != 1 {
		t.Fatalf("rm without --yes on a non-terminal must refuse: %v", err)
	}
	out, err := runHost(t, "", "config", "rm", "--yes", "skill.review")
	if err != nil || !strings.Contains(out, "cairn undo") || !strings.Contains(out, ".claude/skills/review") {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, serr := os.Stat(filepath.Join(dir, ".claude", "skills", "review")); !os.IsNotExist(serr) {
		t.Fatalf("output remains: %v", serr)
	}
	if strings.Contains(readFile(t, filepath.Join(hubDir(dir), "hub.toml")), "skill.review") {
		t.Fatal("hub.toml still declares it")
	}
	if out, err := runHost(t, "", "undo"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, serr := os.Stat(filepath.Join(dir, ".claude", "skills", "review", "SKILL.md")); serr != nil {
		t.Fatalf("undo of rm: %v", serr)
	}
}

func TestReleaseKeepsBytes(t *testing.T) {
	dir := applyEnv(t)
	if _, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(dir, ".claude", "skills", "review", "SKILL.md")
	before := readFile(t, skill)
	out, err := runHost(t, "", "config", "release", "--yes", "skill.review")
	if err != nil || !strings.Contains(out, "cairn undo") || !strings.Contains(out, "left as they are") {
		t.Fatalf("%v\n%s", err, out)
	}
	if readFile(t, skill) != before {
		t.Fatal("release touched bytes")
	}
	out, err = runHost(t, "", "config", "release", "--yes", "skill.review")
	if err != nil || !strings.Contains(out, "nothing to release") {
		t.Fatalf("%v\n%s", err, out)
	}
	if _, err := runHost(t, "", "config", "release", "--yes", "skill.nope"); err == nil {
		t.Fatal("unknown item")
	}
}

func TestConfigApplyHelpSaysWhatItWrites(t *testing.T) {
	for _, c := range []string{"apply", "diff", "rm", "release"} {
		if _, err := runHost(t, "", "config", c, "--help"); err != nil {
			t.Errorf("%s help: %v", c, err)
		}
		// The help is short; what a command writes is in the guide.
		out := guideSection(t, "cairn config "+c)
		if !strings.Contains(out, "managed.json") && c != "diff" {
			t.Errorf("%s details do not mention managed.json:\n%s", c, out)
		}
		if !strings.Contains(out, "history") && c != "diff" {
			t.Errorf("%s details do not mention history", c)
		}
	}
}

// guideSection is the section of docs/guide/commands.md on command path.
func guideSection(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "guide", "commands.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(b), "## `"+path+"`\n")
	if !ok {
		t.Fatalf("docs/guide/commands.md has no section on %s", path)
	}
	sec, _, _ := strings.Cut(rest, "\n## ")
	return sec
}

func TestFinishApplyExitMapping(t *testing.T) {
	cmd := NewRootCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	o := &applyOpts{}
	planView := view.HubStatusJSON{}
	if err := finishApply(cmd, o, planView, confighub.Result{Interrupted: true}, false, true); hubExit(err) != 130 {
		t.Fatalf("interrupted: %v", err)
	}
	if err := finishApply(cmd, o, planView, confighub.Result{Skipped: []confighub.Rendering{{Path: "/x", State: "edited"}}}, false, false); hubExit(err) != 4 {
		t.Fatalf("skipped: %v", err)
	}
	if err := finishApply(cmd, o, planView, confighub.Result{}, true, false); err != nil {
		t.Fatalf("unchanged: %v", err)
	}
}

// rm's preview says what happens per target: adopted output is released
// (kept as it is), never "deleted"; after rm an edited target of the gone
// item is not pointed at apply --overwrite.
func TestRmPreviewReleaseAndEditedHint(t *testing.T) {
	dir, _ := hubTestEnv(t)
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n[skill.demo]\ntools = [\"claude\"]\n")
	hubPut(t, filepath.Join(hubDir(dir), "skills", "demo", "SKILL.md"), "---\nname: demo\ndescription: d\n---\nDemo\n")
	hubPut(t, filepath.Join(dir, ".claude", "CLAUDE.md"), "# Mine\n")
	setTTY(t, false)
	if out, err := runHost(t, "", "config", "apply", "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := runHost(t, "", "config", "adopt", "--item", "claude:context.claude-user", "--yes"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	setTTY(t, true)
	out, _ := runHost(t, "n\n", "config", "rm", "context.claude-user")
	if !strings.Contains(out, "release") || strings.Contains(out, "delete") {
		t.Fatalf("rm preview of adopted output:\n%s", out)
	}
	setTTY(t, false)
	skill := filepath.Join(dir, ".claude", "skills", "demo", "SKILL.md")
	hubPut(t, skill, readFile(t, skill)+"my edit\n")
	out, err := runHost(t, "", "config", "rm", "skill.demo", "--yes")
	if hubExit(err) != 4 || strings.Contains(out, "--overwrite") || !strings.Contains(out, "skipped") {
		t.Fatalf("rm of an edited skill: %v\n%s", err, out)
	}
}

// A tool directory kept in a dotfiles repository (~/.claude a symlink
// into it): a target path given through the link selects the target,
// whose plan path is the resolved one, and --overwrite accepts it.
func TestApplyTargetThroughSymlinkedToolDir(t *testing.T) {
	dir := applyEnv(t)
	dots := filepath.Join(dir, "dotfiles", "claude")
	if err := os.MkdirAll(filepath.Dir(dots), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, ".claude"), dots); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dots, filepath.Join(dir, ".claude")); err != nil {
		t.Fatal(err)
	}
	claudeMD := filepath.Join(dir, ".claude", "CLAUDE.md")
	if out, err := runHost(t, "", "config", "diff", claudeMD); err != nil || !strings.Contains(out, "context.base") || strings.Contains(out, "skill.review") {
		t.Fatalf("diff through the link: %v\n%s", err, out)
	}
	if out, err := runHost(t, "", "config", "apply", "--yes", "--item", "skill.review"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	skill := filepath.Join(dir, ".claude", "skills", "review")
	hubPut(t, filepath.Join(skill, "SKILL.md"), "edited\n")
	if out, err := runHost(t, "", "config", "apply", "--yes", "--overwrite", skill); err != nil {
		t.Fatalf("overwrite through the link: %v\n%s", err, out)
	}
	if got := readFile(t, filepath.Join(dots, "skills", "review", "SKILL.md")); got == "edited\n" {
		t.Fatal("not overwritten")
	}
}
