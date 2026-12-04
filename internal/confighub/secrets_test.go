package confighub_test

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/confighub"
)

// tokenLike builds a token-shaped value at runtime; no whole token appears in
// the source.
func tokenLike() string { return "gh" + "p_" + strings.Repeat("Ab1", 12) }

func TestLiteralSecretRefusedNamesKeyNotValue(t *testing.T) {
	e := newEnv(t)
	tok := tokenLike()
	put(t, userHub(e), "hub.toml", "version = 1\n[mcp.github]\ncommand = \"x\"\n"+
		"env = { GITHUB_TOKEN = \""+tok+"\", LOG = \"warn\", max_tokens = \"4096\" }\n"+
		"[mcp.docs]\nurl = \"https://e.example/mcp\"\n"+
		"headers = { Authorization = \"Bearer "+tok+"\", Accept = \"text/plain\" }\n")
	h, ps := confighub.Load(e)
	all := problems(ps)
	if len(ps) != 2 {
		t.Fatalf("want 2 problems:\n%s", all)
	}
	if strings.Contains(all, tok) || strings.Contains(all, "Ab1Ab1") {
		t.Fatalf("a value leaked into the problems:\n%s", all)
	}
	for _, want := range []string{"mcp.github env GITHUB_TOKEN holds a literal secret", `{ env = "GITHUB_TOKEN" }`, "Authorization", "mcp.docs"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q:\n%s", want, all)
		}
	}
	if strings.Contains(all, "LOG") || strings.Contains(all, "max_tokens") {
		t.Errorf("harmless literal refused:\n%s", all)
	}
	for _, p := range ps {
		if p.Warn || p.Line == 0 {
			t.Errorf("problem %+v", p)
		}
	}
	_ = h
}

func TestLiteralValueRuleWithoutSecretKey(t *testing.T) {
	tok := tokenLike()
	it := confighub.Item{
		Ref: confighub.Ref{Kind: confighub.KindMCP, ID: "x"}, File: "hub.toml", Line: 3,
		Env: map[string]confighub.Value{"NOTE": {Literal: tok}, "LOG": {Literal: "warn"}, "OK_REF": {Env: "OK_REF"}, "API_KEY": {Env: "API_KEY"}},
	}
	ps := confighub.CheckLiteralSecrets(it)
	if len(ps) != 1 || !strings.Contains(ps[0].String(), "hub.toml:3: mcp.x env NOTE holds a literal secret") || strings.Contains(ps[0].String(), tok) {
		t.Fatalf("%v", ps)
	}
}
