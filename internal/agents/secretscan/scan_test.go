package secretscan_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/agents/secretscan"
)

// Fake secrets, built from pieces so no whole token sits in the source.
var (
	fakeOpenAI = "sk-" + "proj-" + "N4b7Qe2Rt9Yu1Io3Pa5Sd8Fg6Hj0Kl"
	fakeGitHub = "gh" + "p_" + "Rk3Lm8Nq2Wx7Vb5Ct1Zy9Hd4Fs6Gj0Pa2Ke"
	fakeRandom = "Qm7Xr2Tz9Lp4Kv8Wn3Hb6Jd1Fs5Gc0Ya"
	fakeKey    = "-----BEGIN " + "RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEAx9Lq2\n-----END " + "RSA PRIVATE KEY-----"
)

// line is one claude-like transcript line with text as a tool result.
func line(t *testing.T, text string) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"type": "user", "uuid": "0c9a3f4e-2b1d-4c8e-9f7a-6b5c4d3e2f1a", "sessionId": "s",
		"message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "content": text}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func appendTo(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(s)
	_ = f.Close()
}

func TestScanLineSkipsNoiseFields(t *testing.T) {
	b, _ := json.Marshal(map[string]any{
		"signature": "key " + fakeRandom, "requestId": "token " + fakeRandom,
		"message": map[string]any{"content": []any{
			map[string]any{"type": "image", "source": map[string]any{"type": "base64", "data": "key " + fakeRandom}},
			map[string]any{"type": "text", "text": "fine"},
		}},
	})
	if got := secretscan.ScanLine(b); len(got) != 0 {
		t.Fatalf("noise fields: %+v", got)
	}
	// The JSON key gives a generic value its context.
	b, _ = json.Marshal(map[string]any{"input": map[string]any{"api_key": fakeRandom}})
	if got := secretscan.ScanLine(b); len(got) != 1 || got[0].Rule != index.RuleHighEntropy {
		t.Fatalf("api_key member: %+v", got)
	}
	// An escaped private key block in a JSON string is one finding; the
	// same key twice on a line is one hit.
	b, _ = json.Marshal(map[string]any{"a": fakeKey, "b": fakeKey})
	if got := secretscan.ScanLine(b); len(got) != 1 || got[0].Rule != index.RulePrivateKey {
		t.Fatalf("private key: %+v", got)
	}
	if got := secretscan.ScanLine([]byte("not json: export TOKEN=" + fakeGitHub)); len(got) != 1 || got[0].Rule != index.RuleGitHubToken {
		t.Fatalf("text line: %+v", got)
	}
}

func TestScanFindsMasksAndCachesOnlyHashes(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "t.jsonl")
	write(t, p, line(t, "hello")+line(t, "OPENAI_API_KEY="+fakeOpenAI)+line(t, "nothing here"))
	cachePath := filepath.Join(dir, "cache", "secrets.json")
	c := secretscan.LoadCache(cachePath)
	hits, err := c.Scan(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Line != 2 || hits[0].Rule != index.RuleOpenAIKey {
		t.Fatalf("hits %+v", hits)
	}
	fs, err := secretscan.Show(p, hits)
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 || fs[0].Masked != "sk-p…j0Kl" || fs[0].Line != 2 {
		t.Fatalf("findings %+v", fs)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{fakeOpenAI, fakeOpenAI[:8], fakeOpenAI[len(fakeOpenAI)-8:], "j0Kl"} {
		if strings.Contains(string(b), part) {
			t.Fatalf("cache holds %q:\n%s", part, b)
		}
	}
	if st, _ := os.Stat(cachePath); st.Mode().Perm() != 0o600 {
		t.Fatalf("cache mode %v", st.Mode())
	}
}

func TestScanIsIncrementalAndInvalidates(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "t.jsonl")
	cachePath := filepath.Join(dir, "c.json")
	write(t, p, line(t, "a")+line(t, "token="+fakeGitHub))
	c := secretscan.LoadCache(cachePath)
	if hits, _ := c.Scan(p); len(hits) != 1 {
		t.Fatalf("first scan %+v", hits)
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}

	// Appended lines are read from where the scan stopped; line numbers go on.
	appendTo(t, p, line(t, "b")+line(t, "key "+fakeOpenAI))
	c = secretscan.LoadCache(cachePath)
	hits, _ := c.Scan(p)
	if len(hits) != 2 || hits[0].Line != 2 || hits[1].Line != 4 || hits[1].Rule != index.RuleOpenAIKey {
		t.Fatalf("after append %+v", hits)
	}

	// A line still being written is reported but not cached.
	appendTo(t, p, `{"type":"user","text":"DB_PASSWORD=`+fakeRandom)
	hits, _ = c.Scan(p)
	if len(hits) != 3 || hits[2].Line != 5 {
		t.Fatalf("partial line %+v", hits)
	}
	appendTo(t, p, `"}`+"\n")
	if hits, _ = c.Scan(p); len(hits) != 3 || hits[2].Line != 5 {
		t.Fatalf("completed line %+v", hits)
	}

	// Rewritten in place (same size or larger, different bytes): scanned again.
	write(t, p, line(t, strings.Repeat("x", 4000))+line(t, "clean")+line(t, "clean again"))
	future := time.Now().Add(time.Hour)
	_ = os.Chtimes(p, future, future)
	if hits, _ = c.Scan(p); len(hits) != 0 {
		t.Fatalf("rewritten file still has hits %+v", hits)
	}

	// Shrunk: scanned again from the start.
	write(t, p, line(t, "token="+fakeGitHub))
	if hits, _ = c.Scan(p); len(hits) != 1 || hits[0].Line != 1 {
		t.Fatalf("shrunk file %+v", hits)
	}

	// Gone: an error, and its entry leaves the cache.
	_ = os.Remove(p)
	if _, err := c.Scan(p); err == nil {
		t.Fatal("missing file scanned")
	}
}

func TestShowChangedLine(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "t.jsonl")
	write(t, p, line(t, "token="+fakeGitHub))
	c := secretscan.LoadCache(filepath.Join(dir, "c.json"))
	hits, _ := c.Scan(p)
	write(t, p, line(t, "token=nothing-secret-left-here"))
	fs, err := secretscan.Show(p, hits)
	if err != nil || len(fs) != 1 || !strings.Contains(fs[0].Masked, "changed") {
		t.Fatalf("%+v %v", fs, err)
	}
}

func TestGitRoot(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "logs", "a"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := secretscan.GitRoot(filepath.Join(repo, "logs", "a", "t.jsonl")); got != repo {
		t.Fatalf("GitRoot = %q, want %q", got, repo)
	}
	if got := secretscan.GitRoot(filepath.Join(dir, "t.jsonl")); got != "" && !strings.HasPrefix(dir, got) {
		t.Fatalf("outside a repo: %q", got)
	}
}
