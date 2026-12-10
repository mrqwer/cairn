package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/agents/conv"
	"github.com/mrqwer/cairn/internal/view"
)

// showConv records a claude conversation "show me" with native id native.
func showConv(t *testing.T, dir, native string) {
	t.Helper()
	putLive(t, testStore(dir), conv.Conversation{ID: "01JS0000000000000000000SH1", Tool: "claude", NativeID: native,
		Name: "show me", Project: "demo", State: conv.StateIdle}, false)
}

func agentsShowJSON(t *testing.T, args ...string) view.TailJSON {
	t.Helper()
	o, e, err := runSplit(t, append([]string{"agents", "show"}, args...)...)
	if err != nil {
		t.Fatalf("%v\n%s%s", err, o, e)
	}
	var tj view.TailJSON
	if err := json.Unmarshal([]byte(o), &tj); err != nil {
		t.Fatalf("%v\n%s", err, o)
	}
	return tj
}

func TestAgentsShowTailRedactsAndStrips(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	tok := "gh" + "p_" + strings.Repeat("Ab1", 12)
	writeClaudeTranscript(t, dir, nativeUUID(7), dir, findT0,
		"token "+tok+" here", "\x1b[31mred\x1b[0m and \x1b]52;c;aGVsbG8=\x07copied")
	showConv(t, dir, nativeUUID(7))
	for _, args := range [][]string{{"show me"}, {"show me", "--json"}} {
		o, e, err := runSplit(t, append([]string{"agents", "show"}, args...)...)
		if err != nil {
			t.Fatalf("%v\n%s", err, e)
		}
		for _, bad := range []string{tok, "\x1b", "\\u001b", "52;", "\x07", "\\u0007"} {
			if strings.Contains(o, bad) {
				t.Fatalf("%v: %q leaked:\n%s", args, bad, o)
			}
		}
		if !strings.Contains(o, "token [redacted] here") || !strings.Contains(o, "red and copied") {
			t.Fatalf("%v:\n%s", args, o)
		}
	}
	if o := mustRun(t, "", "agents", "show", "show me"); o != "user  token [redacted] here\nassistant  red and copied\n" {
		t.Fatalf("text mode:\n%q", o)
	}
}

func TestAgentsShowTailBounds(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	var lines []string
	for i := range 300 {
		lines = append(lines, fmt.Sprintf("line %03d", i))
	}
	big := strings.Repeat("x", 1000)
	var bigs []string
	for i := range 100 {
		bigs = append(bigs, fmt.Sprintf("%03d %s", i, big))
	}
	writeClaudeTranscript(t, dir, nativeUUID(8), dir, findT0, strings.Join(lines, "\n"), strings.Join(bigs, "\n"))
	showConv(t, dir, nativeUUID(8))

	tj := agentsShowJSON(t, "show me", "--tail", "200", "--json")
	total := 0
	for _, l := range tj.Lines {
		total += len(l.Text)
	}
	// 100 lines of ~1 KiB beat the line bound: the byte bound cuts first.
	if total > view.MaxTailBytes || !tj.Truncated || !strings.HasPrefix(tj.Lines[len(tj.Lines)-1].Text, "099 ") {
		t.Fatalf("total %d, truncated %v, %d lines", total, tj.Truncated, len(tj.Lines))
	}
	if tj = agentsShowJSON(t, "show me", "--json"); len(tj.Lines) != view.DefaultTailLines {
		t.Fatalf("default tail: %d lines", len(tj.Lines))
	}

	writeClaudeTranscript(t, dir, nativeUUID(8), dir, findT0, strings.Join(lines, "\n"))
	if tj = agentsShowJSON(t, "show me", "--tail", "200", "--json"); len(tj.Lines) != 200 || tj.Lines[0].Text != "line 100" || tj.Truncated {
		t.Fatalf("%d lines, first %+v", len(tj.Lines), tj.Lines[0])
	}
	for _, n := range []string{"0", "201"} {
		if _, err := runHost(t, "", "agents", "show", "show me", "--tail", n); err == nil || err.Error() != "--tail must be 1..200" {
			t.Fatalf("--tail %s: %v", n, err)
		}
	}
}

func TestAgentsShowNoTranscript(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	showConv(t, dir, nativeUUID(9)) // no file
	tj := agentsShowJSON(t, "show me", "--json")
	if len(tj.Lines) != 0 || tj.Note != "no transcript known for show me" || tj.ID != "01JS0000000000000000000SH1" {
		t.Fatalf("%+v", tj)
	}
	o, _, _ := runSplit(t, "agents", "show", "show me", "--json")
	if !strings.Contains(o, `"lines": []`) {
		t.Fatalf("lines not []:\n%s", o)
	}
	if o := mustRun(t, "", "agents", "show", "show me"); o != "no transcript known for show me\n" {
		t.Fatalf("%q", o)
	}
}
