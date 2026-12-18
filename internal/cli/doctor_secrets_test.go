package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/conv"
	"github.com/mrqwer/cairn/v4/internal/doctor"
)

// Made-up secrets, built from pieces so no whole token sits in the source.
var (
	secretOpenAI = "sk-" + "proj-" + "N4b7Qe2Rt9Yu1Io3Pa5Sd8Fg6Hj0Kl"
	secretAWS    = "AK" + "IA" + "Q3TZ7XW2NPLM4RVB"
)

func secretLine(text string) string {
	b, _ := json.Marshal(map[string]any{"type": "user", "sessionId": "s",
		"message": map[string]any{"role": "user", "content": text}, "timestamp": "2026-12-01T10:00:00Z"})
	return string(b) + "\n"
}

// cairn doctor secrets lists each conversation whose transcript holds a
// secret (masked, never whole), flags a transcript inside a git work
// tree, filters by project and age, exits 1 on a finding, and cairn
// doctor shows one summary row pointing at it.
func TestDoctorSecrets(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	recent := time.Now().Add(-time.Hour)
	old := time.Now().Add(-200 * 24 * time.Hour)

	clean := filepath.Join(dir, "clean.jsonl")
	writeFile(t, clean, secretLine("hello")+secretLine("nothing to see"))
	leak := filepath.Join(dir, "leak.jsonl")
	writeFile(t, leak, secretLine("hi")+secretLine("cat .env\nOPENAI_API_KEY="+secretOpenAI))
	repo := filepath.Join(dir, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	inRepo := filepath.Join(repo, "chat.jsonl")
	writeFile(t, inRepo, secretLine("aws_access_key_id = "+secretAWS))
	putConvs(t, dir,
		conv.Conversation{ID: "01CLEAN", Tool: "claude", TranscriptRef: clean, Project: "demo", LastActivityAt: recent},
		conv.Conversation{ID: "01LEAK", Name: "env debug", Tool: "claude", Account: "work", TranscriptRef: leak, Project: "demo", LastActivityAt: recent},
		conv.Conversation{ID: "01REPO", Tool: "codex", TranscriptRef: inRepo, Project: "api", LastActivityAt: old},
	)

	out, err := runHost(t, "", "doctor", "secrets")
	var ee *ExitError
	if !errors.As(err, &ee) || ee.Code != 1 {
		t.Fatalf("want exit 1, got %v\n%s", err, out)
	}
	for _, want := range []string{"01LEAK", "env debug", "claude@work", "line 2", "openai-key", "sk-p…j0Kl",
		"01REPO", "aws-key", "AKIA…4RVB", "inside the git work tree " + repo, "2 conversation(s) hold 2 secret(s) (3 transcript(s) scanned)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "01CLEAN") || strings.Contains(out, secretOpenAI) || strings.Contains(out, secretAWS) {
		t.Fatalf("clean conversation listed or a whole secret printed:\n%s", out)
	}

	// Filters: a project, an age.
	out, _ = runHost(t, "", "doctor", "secrets", "--project", "api")
	if strings.Contains(out, "01LEAK") || !strings.Contains(out, "01REPO") {
		t.Fatalf("--project api:\n%s", out)
	}
	out, _ = runHost(t, "", "doctor", "secrets", "--since", "90d", "--json")
	var rep secretsReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if len(rep.Conversations) != 1 || rep.Conversations[0].ID != "01LEAK" || rep.Scanned != 2 ||
		rep.Conversations[0].Findings[0].Masked != "sk-p…j0Kl" || rep.Conversations[0].GitRoot != "" {
		t.Fatalf("--since 90d --json: %+v", rep)
	}
	if strings.Contains(out, secretOpenAI) {
		t.Fatal("json prints a whole secret")
	}
	if _, err := runHost(t, "", "doctor", "secrets", "--since", "soon"); err == nil {
		t.Fatal("bad --since accepted")
	}

	// The cache holds no secret, not even its masked ends.
	cache, err := os.ReadFile(filepath.Join(os.Getenv("XDG_CACHE_HOME"), "cairn", "agents", "secrets-scan.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{secretOpenAI, secretAWS, "j0Kl", "4RVB"} {
		if strings.Contains(string(cache), part) {
			t.Fatalf("cache holds %q", part)
		}
	}

	// The doctor summary row.
	cs := secretsChecks(time.Now())
	r := runOnly(t, cs)
	if r.Status != doctor.Warn || r.Evidence != "2 conversation(s) hold secrets in their transcripts" || r.Fix != "cairn doctor secrets" {
		t.Fatalf("doctor row: %+v", r)
	}
	out, _ = runHost(t, "", "doctor", "agents")
	if !strings.Contains(out, "Secrets in transcripts") || !strings.Contains(out, "cairn doctor secrets") {
		t.Fatalf("cairn doctor agents:\n%s", out)
	}

	// Out of time: no row when nothing was found yet.
	oldBudget := secretsBudget
	secretsBudget = -time.Second
	t.Cleanup(func() { secretsBudget = oldBudget })
	if cs := secretsChecks(time.Now()); len(cs) != 0 {
		t.Fatalf("a scan out of time shows %d rows", len(cs))
	}
}

// A home without secrets shows no secrets row and exits 0.
func TestDoctorSecretsClean(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	clean := filepath.Join(dir, "clean.jsonl")
	writeFile(t, clean, secretLine("commit 4f1c2a9e8b7d6c5a4f3e2d1c0b9a8f7e6d5c4b3a"))
	putConvs(t, dir, conv.Conversation{ID: "01CLEAN", Tool: "claude", TranscriptRef: clean, LastActivityAt: time.Now()})
	out := mustRun(t, "", "doctor", "secrets")
	if !strings.Contains(out, "no secrets found in 1 transcript(s)") {
		t.Fatalf("%s", out)
	}
	if cs := secretsChecks(time.Now()); len(cs) != 0 {
		t.Fatalf("clean home shows %d secrets rows", len(cs))
	}
}

// A conversation the tool continued under a new id (main's Fold keeps the
// old one in PriorNativeIDs) is scanned in its earlier transcripts too: a
// key pasted before an account switch is still found.
func TestDoctorSecretsScansPriorTranscripts(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	proj := filepath.Join(os.Getenv("HOME"), ".claude", "projects", "-demo")
	oldT := filepath.Join(proj, "0a1b2c3d-old.jsonl")
	newT := filepath.Join(proj, "9f8e7d6c-new.jsonl")
	writeFile(t, oldT, secretLine("hi")+secretLine("export OPENAI_API_KEY="+secretOpenAI))
	writeFile(t, newT, secretLine("continued, nothing here"))
	putConvs(t, dir, conv.Conversation{ID: "01SWITCHED", Tool: "claude", NativeID: "9f8e7d6c-new",
		PriorNativeIDs: []string{"0a1b2c3d-old"}, Project: "demo", LastActivityAt: time.Now()})
	out, err := runHost(t, "", "doctor", "secrets")
	var ee *ExitError
	if !errors.As(err, &ee) || ee.Code != 1 {
		t.Fatalf("want exit 1, got %v\n%s", err, out)
	}
	for _, want := range []string{"01SWITCHED", "line 2", "openai-key", oldT, "1 conversation(s) hold 1 secret(s) (2 transcript(s) scanned)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if cs := secretsChecks(time.Now()); len(cs) != 1 || runOnly(t, cs).Evidence != "1 conversation(s) hold secrets in their transcripts" {
		t.Fatalf("doctor row: %+v", cs)
	}
}

// The doctor row's scan stops inside a big transcript at its deadline
// (the deadline is checked between lines, not only between files).
func TestDoctorSecretsDeadlineInsideAFile(t *testing.T) {
	dir, _, _ := agentsTestEnv(t)
	big := filepath.Join(dir, "big.jsonl")
	writeFile(t, big, strings.Repeat(secretLine("plain text "+strings.Repeat("words ", 2000)), 3000)+
		secretLine("OPENAI_API_KEY="+secretOpenAI))
	putConvs(t, dir, conv.Conversation{ID: "01BIG", Tool: "claude", TranscriptRef: big, LastActivityAt: time.Now()})
	e, err := loadAgents()
	if err != nil {
		t.Fatal(err)
	}
	rep, err := e.scanSecrets(conv.Filter{}, time.Now().Add(time.Millisecond))
	if err != nil || !rep.Incomplete || len(rep.Conversations) != 0 {
		t.Fatalf("first: %+v %v", rep, err)
	}
	rep, err = e.scanSecrets(conv.Filter{}, time.Time{})
	if err != nil || rep.Incomplete || len(rep.Conversations) != 1 || rep.Conversations[0].hits[0].Line != 3001 {
		t.Fatalf("second: %+v %v", rep, err)
	}
}
