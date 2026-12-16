package index_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
)

// Secret-looking literals are built at runtime so no complete token is
// ever written in a source file.
func gluedSecrets() map[string]string {
	a36 := strings.Repeat("aB3", 12)
	a24 := strings.Repeat("q7", 12)
	hex24 := strings.Repeat("0f", 12)
	return map[string]string{
		"github ghp":   "gh" + "p_" + a36,
		"github gho":   "gh" + "o_" + a36,
		"github pat":   "github" + "_pat_" + a24 + "_Z9",
		"gitlab":       "glpat" + "-" + a24,
		"slack bot":    "xox" + "b-" + "1234567890-" + a24,
		"slack app":    "xapp" + "-" + "1-A0123456789-" + a24,
		"hugging face": "hf" + "_" + a36,
		"npm":          "npm" + "_" + a36,
		"shopify":      "shp" + "at_" + hex24,
		"stripe live":  "sk" + "_live_" + a24,
		"stripe test":  "pk" + "_test_" + a24,
		"stripe rk":    "rk" + "_live_" + a24,
		"digitalocean": "dop" + "_v1_" + strings.Repeat("ab", 20),
		"google oauth": "ya29" + "." + a24,
		"aws akia":     "AKIA" + "ABCDEFGHIJKLMNOP",
		"aws asia":     "ASIA" + "ABCDEFGHIJKLMNOP",
		"google api":   "AIza" + "Sy" + strings.Repeat("A1b2", 8) + "xyz"[:1],
	}
}

func TestRedactGluedDistinctivePrefixes(t *testing.T) {
	for name, sec := range gluedSecrets() {
		for _, c := range []struct{ label, pre, post string }{
			{"glued after letters", "abc", ""},
			{"glued after digits", "x9", ""},
			{"glued after underscore", "foo_", ""},
			{"glued after unicode letter", "é", " end"},
			{"after cyrillic", "токен", ""},
			{"after colon", "token:", ""},
			{"start of string", "", ""},
			{"end of string", "see ", ""},
			{"in url", "https://h.example/x?k=", "&y=1"},
			{"in json", `{"v":"`, `"}`},
			{"after space", "a ", " b"},
		} {
			in := c.pre + sec + c.post
			got := index.Redact(in)
			if !strings.Contains(got, index.Mask) {
				t.Errorf("%s / %s: not masked: %q", name, c.label, got)
			}
			if len(sec) > 12 && strings.Contains(got, sec[8:]) {
				t.Errorf("%s / %s: body leaked: %q", name, c.label, got)
			}
			if !strings.HasPrefix(got, c.pre) || !strings.HasSuffix(got, c.post) {
				t.Errorf("%s / %s: context damaged: %q", name, c.label, got)
			}
		}
	}
}

func TestRedactGenericPrefixKeepsBoundary(t *testing.T) {
	for _, s := range []string{
		"task-management-planning-document",
		"risk-assessment-framework-draft",
		"the task-management-plan-for-q3 is due",
		"disk-partition-layout-overview",
		"desk-organization-guidelines",
		"mask-generation-pipeline-stage",
	} {
		if got := index.Redact(s); got != s {
			t.Errorf("ordinary words redacted: %q -> %q", s, got)
		}
	}
	// at a boundary the generic prefix still matches
	for _, s := range []string{"sk" + "-proj-AbCdEf0123456789xyz", "use pk" + "-abcdefghijklmnop", "(rk" + "-abcdefghijklmnop)"} {
		if got := index.Redact(s); !strings.Contains(got, index.Mask) || strings.Contains(got, "abcdefghij") {
			t.Errorf("generic key not masked: %q -> %q", s, got)
		}
	}
}

func TestRedactorVersionBumped(t *testing.T) {
	if index.RedactorVersion != "6" {
		t.Fatalf("RedactorVersion = %q, want 6", index.RedactorVersion)
	}
}

func TestRedactLargeInputStaysFast(t *testing.T) {
	if os.Getenv("CAIRN_PERF") != "1" || raceEnabled {
		t.Skip("timed performance test: set CAIRN_PERF=1 (just perf); skipped under -race")
	}
	var b strings.Builder
	for b.Len() < 1<<20 {
		b.WriteString("the quick brown fox ghp_short hf_ npm_ AKIA sk-a task-management-plan abcghp_ ")
	}
	in := b.String()
	start := time.Now()
	index.Redact(in)
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("1 MiB took %v", d)
	}
}

func BenchmarkRedact1MiB(b *testing.B) {
	in := strings.Repeat("plain text with task-management-plan and abc"+"ghp_"+strings.Repeat("aB3", 12)+" and more words here\n", 1<<20/90)
	b.SetBytes(int64(len(in)))
	for i := 0; i < b.N; i++ {
		index.Redact(in)
	}
}

// TestRedactKeepsSessionNames: "session <name>" in cairn's own output is a
// tmux session, kept; a long credential after "session" is still masked.
func TestRedactKeepsSessionNames(t *testing.T) {
	for in, want := range map[string]string{
		"ok demo: session demo_2 created":             "ok demo: session demo_2 created",
		"ok alpha: session cairn-e2e-12345 1 windows": "ok alpha: session cairn-e2e-12345 1 windows",
		"session aB3dE5fG7hJ9kL1mN3pQ5rS7tU9":         "session [redacted]",
		"session s3cr3tt0k3n1234":                     "session [redacted]",
		"session npm_abc123def456ghi":                 "session [redacted]",
		"session 0f8e7d6c5b4a39281706":                "session [redacted]",
	} {
		if got := index.Redact(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// TestRedactKeepsNumberedPathSegments: a temporary directory's name (a
// name, then a number) is a path, kept; a random segment is masked.
func TestRedactKeepsNumberedPathSegments(t *testing.T) {
	for in, want := range map[string]string{
		"/tmp/TestWebShots2160995846/001/.claude":     "/tmp/TestWebShots2160995846/001/.claude",
		"/tmp/cairn-shots-2160995846/001/.claude":     "/tmp/cairn-shots-2160995846/001/.claude",
		"/tmp/go-build2160995846/b001/exe":            "/tmp/go-build2160995846/b001/exe",
		"/srv/keys/aB3dE5fG7hJ9kL1mN3pQ/x":            "/srv/keys/[redacted]/x",
		"/srv/keys/AKIAabcdefghijk12345678/x":         "/srv/keys/[redacted]/x",
		"/download/tokenabcdefghijklmnopqr9876543210": "/download/[redacted]",
	} {
		if got := index.Redact(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
