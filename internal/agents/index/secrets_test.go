package index_test

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/agents/index"
)

// Fake secrets are built from pieces so no whole token sits in the source
// (secret scanners would flag the repository).
var (
	fakeAnthropic = "sk-" + "ant-api03-" + "Zq8Lr2Vx9Kp4Tn7Wm3Hb6Yc1Fd5Gs0Jx"
	fakeOpenAI    = "sk-" + "proj-" + "N4b7Qe2Rt9Yu1Io3Pa5Sd8Fg6Hj0Kl"
	fakeGitHub    = "gh" + "p_" + "Rk3Lm8Nq2Wx7Vb5Ct1Zy9Hd4Fs6Gj0Pa2Ke"
	fakeAWS       = "AK" + "IA" + "Q3TZ7XW2NPLM4RVB"
	fakeJWT       = "eyJ" + "hbGciOiJIUzI1NiJ9" + ".eyJ" + "zdWIiOiI0MiIsIm4iOiJ4In0" + "." + "c2lnbmF0dXJlLXZhbHVlLTk4NzY1"
	fakeKey       = "-----BEGIN " + "OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAAbm9uZQ\n-----END " + "OPENSSH PRIVATE KEY-----"
	fakeSlack     = "xo" + "xb-" + "8822113344-Hq2Lw9Xc4Vb7"
	fakeRandom    = "Qm7Xr2Tz9Lp4Kv8Wn3Hb6Jd1Fs5Gc0Ya"
)

func TestFindSecretsRules(t *testing.T) {
	for _, tc := range []struct{ name, in, rule, value string }{
		{"anthropic", "export ANTHROPIC_API_KEY=" + fakeAnthropic, index.RuleAnthropicKey, fakeAnthropic},
		{"openai", "key is " + fakeOpenAI + " ok", index.RuleOpenAIKey, fakeOpenAI},
		{"github", "git push https://x:" + fakeGitHub + "@github.com", index.RuleGitHubToken, fakeGitHub},
		{"aws", "aws_access_key_id = " + fakeAWS, index.RuleAWSKey, fakeAWS},
		{"private key", "cat id\n" + fakeKey + "\ndone", index.RulePrivateKey, fakeKey},
		{"jwt", "Authorization: Bearer " + fakeJWT, index.RuleJWT, fakeJWT},
		{"slack", "SLACK=" + fakeSlack, index.RuleOtherToken, fakeSlack},
		{"high entropy", "DB_PASSWORD=" + fakeRandom, index.RuleHighEntropy, fakeRandom},
	} {
		got := index.FindSecrets(tc.in)
		if len(got) != 1 || got[0].Rule != tc.rule || got[0].Value != tc.value {
			t.Errorf("%s: %+v, want one %s", tc.name, got, tc.rule)
		}
	}
}

func TestFindSecretsSkipsLookalikes(t *testing.T) {
	for _, in := range []string{
		"commit 4f1c2a9e8b7d6c5a4f3e2d1c0b9a8f7e6d5c4b3a",                            // a git SHA
		"session 0c9a3f4e-2b1d-4c8e-9f7a-6b5c4d3e2f1a",                               // a UUID
		"see sk-learn-model-selection-guide",                                         // words
		"publishable " + "pk_" + "live_" + "Zq8Lr2Vx9Kp4Tn7Wm3",                      // not secret
		"aws docs " + "AK" + "IAIOSFODNN7EXAMPLE",                                    // documentation
		"fixture " + "gh" + "p_" + "0123456789abcdefABCDEF0123456789abcd",            // typed in sequence
		"blob " + fakeRandom,                                                         // random, no key word
		"golang.org/x/net v0.1.0 h1:" + fakeRandom + "=",                             // go.sum
		`"integrity": "sha512-` + fakeRandom + `"`,                                   // lockfile
		"token " + strings.Repeat("Qm7Xr2Tz9Lp4Kv8W", 20),                            // a blob, too long for a key
		"path /home/u/.cache/Qm7Xr2Tz9Lp4Kv8Wn3Hb6Jd1Fs5Gc0Ya/x key",                 // a path
		"the auth flow uses ValidateBearerTokenAgainstIssuerMetadata for every call", // identifier
	} {
		if got := index.FindSecrets(in); len(got) != 0 {
			t.Errorf("%q: %+v", in, got)
		}
	}
}

func TestFindSecretsOverlapReportedOnce(t *testing.T) {
	got := index.FindSecrets("api_key=" + fakeOpenAI + " and token=" + fakeGitHub)
	if len(got) != 2 || got[0].Rule != index.RuleOpenAIKey || got[1].Rule != index.RuleGitHubToken {
		t.Fatalf("%+v", got)
	}
}

func TestMaskSecret(t *testing.T) {
	for in, want := range map[string]string{
		fakeOpenAI:  "sk-p…j0Kl",
		fakeAWS:     "AKIA…4RVB",
		fakeKey:     "-----BEGIN OPENSSH PRIVATE KEY-----…",
		"abcdefghi": "ab…",
		"abc":       "…",
	} {
		got := index.MaskSecret(in)
		if got != want {
			t.Errorf("MaskSecret(%q) = %q, want %q", in, got, want)
		}
	}
}

// realisticText is n bytes shaped like a big tool result in a transcript:
// prose, URLs, Go code, paths, hashes and ids, full of the letters the
// token formats begin with ("github", "high", "TASK", "DISK", "risk-",
// "task-", "shp", "hf_", "npm_") but holding no secret.
func realisticText(n int) string {
	parts := []string{
		"The github workflow runs on every push, though the high-memory runner is slower. ",
		"See https://github.com/mrqwer/cairn/blob/main/internal/agents/index/redact.go#L42 for details. ",
		"TASK-1234: DISK usage on /var/lib/docker is at 91%; the risk-assessment-framework says ok. ",
		`func (s *Store) List(f Filter) ([]Conversation, error) { return s.list(f, "task-management-plan") }` + "\\n",
		"commit 4f1c2a9e8b7d6c5a4f3e2d1c0b9a8f7e6d5c4b3a Author: dev <dev@example.org>\\n",
		"session 0c9a3f4e-2b1d-4c8e-9f7a-6b5c4d3e2f1a resumed; shipping the shpinx docs via npm_config_cache. ",
		"hf_hub_download(repo, 'model.safetensors') then ASKED for the xoxo fixture; sk-learn-model-selection. ",
		"/home/user/projects/cairn/internal/agents/secretscan/scan_test.go:120: ok\\t0.42s\\n",
		"ghost text in the SKU list: SKU-55, SKY, SKIP; ghosted the AIzaleas plant. ",
	}
	var b strings.Builder
	for i := 0; b.Len() < n; i++ {
		b.WriteString(parts[i%len(parts)])
	}
	return b.String()[:n]
}

func BenchmarkFindSecretsRealistic(b *testing.B) {
	s := realisticText(2 << 20)
	b.SetBytes(int64(len(s)))
	b.ResetTimer()
	for range b.N {
		if got := index.FindSecrets(s); len(got) != 0 {
			b.Fatalf("%+v", got)
		}
	}
}

// TestFindSecretsThroughput: a 2 MiB line shaped like a real tool result
// is scanned at well over 25 MiB/s (the target is 100 MiB/s; the bound
// leaves room for a loaded machine). The old scanner ran the token
// regexp over the whole line whenever it held "gh" or "SK": 6 MiB/s.
func TestFindSecretsThroughput(t *testing.T) {
	if testing.Short() {
		t.Skip("timing")
	}
	s := realisticText(2 << 20)
	r := testing.Benchmark(func(b *testing.B) {
		b.SetBytes(int64(len(s)))
		for range b.N {
			index.FindSecrets(s)
		}
	})
	mibs := float64(r.Bytes) * float64(r.N) / r.T.Seconds() / (1 << 20)
	if mibs < 25 {
		t.Fatalf("%.1f MiB/s", mibs)
	}
	t.Logf("%.1f MiB/s", mibs)
}

// Digests, public keys and tool-made ids after a secret word are not
// secrets (review M1, M2).
func TestFindSecretsSkipsDigestsKeysAndIDs(t *testing.T) {
	b32 := "0a1b2c3d4f5g6h7i8j9k0l1m2n3p4q5r" // nix base32: no e, o, u, t
	for _, in := range []string{
		"the derivation key sha256-" + b32,
		"npm integrity key sha512-" + fakeRandom + "Xy9+Zq3/Lm8==",
		"store key " + b32 + "-go-1.23.4",
		"authorized key ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI" + fakeRandom + " me@host",
		"key AAAAB3NzaC1yc2EAAAADAQABAAABAQ" + fakeRandom,
		"subagent key agent-a" + fakeRandom[:31],
		"token dir tmp.Xq3L" + fakeRandom,
		"key go-build" + fakeRandom,
	} {
		if got := index.FindSecrets(in); len(got) != 0 {
			t.Errorf("%q: %+v", in, got)
		}
	}
}

// A base64 secret with '/' in it is found; a path is not (review M3).
func TestFindSecretsBase64WithSlash(t *testing.T) {
	aws := "wJalrXUtnFQMI/K7MDENG/bPxRfiCYz9Lp4Kv8Wn3H"
	got := index.FindSecrets("aws_secret_access_key = " + aws)
	if len(got) != 1 || got[0].Rule != index.RuleHighEntropy || got[0].Value != aws {
		t.Fatalf("slashed secret: %+v", got)
	}
	for _, in := range []string{
		"token at internal/agents/index/Qm7Xr2Tz9Lp4Kv8Wn3Hb6Jd1Fs5Gc0Ya",
		"key file /Qm7Xr2Tz9Lp4Kv8Wn3Hb6Jd1Fs5Gc0Ya/data",
		"token in src/main/Qm7Xr2Tz9Lp4Kv8Wn3Hb6Jd1Fs5Gc0Ya/",
	} {
		if got := index.FindSecrets(in); len(got) != 0 {
			t.Errorf("%q: %+v", in, got)
		}
	}
}
