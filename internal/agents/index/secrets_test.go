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
