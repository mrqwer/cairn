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
	if err != nil || !strings.Contains(out, "Apply these changes? [y/N]") || !strings.Contains(out, "+ Base") {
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
	if err != nil || !strings.Contains(out, "nothing to change") {
		t.Fatalf("%v\n%s", err, out)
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
	for _, args := range [][]string{{"config", "diff", "--json"}, {"config", "diff"}, {"config", "apply", "--yes", "--json"}} {
		out, _ := runHost(t, "", args...)
		if strings.Contains(out, tok) {
			t.Fatalf("%v printed a token:\n%s", args, out)
		}
		if args[1] == "diff" && len(args) == 2 && !strings.Contains(out, "token [redacted]") {
			t.Fatalf("the diff must show the line with the secret masked:\n%s", out)
		}
	}
	out, err := runHost(t, "", "config", "apply", "--yes", "--json")
	var got struct {
		Written []map[string]any `json:"written"`
		Skipped []map[string]any `json:"skipped"`
	}
	if jerr := json.Unmarshal([]byte(out), &got); jerr != nil {
		t.Fatalf("%v %v\n%s", err, jerr, out)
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
	hubPut(t, filepath.Join(hubDir(dir), "hub.toml"), "version = 1\n[mcp.x\nenv = \""+tok+"\n")
	for _, args := range [][]string{{"config", "apply", "--yes"}, {"config", "diff"}, {"config", "rm", "--yes", "mcp.x"}} {
		out, err := runHost(t, "", args...)
		if err == nil {
			t.Fatalf("%v must fail:\n%s", args, out)
		}
		if strings.Contains(out+err.Error(), tok) {
			t.Fatalf("%v leaked a token: %v\n%s", args, err, out)
		}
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
		out, err := runHost(t, "", "config", c, "--help")
		if err != nil || !strings.Contains(out, "managed.json") && c != "diff" {
			t.Errorf("%s help: %v\n%s", c, err, out)
		}
		if !strings.Contains(out, "history") && c != "diff" {
			t.Errorf("%s help does not mention history", c)
		}
	}
}
