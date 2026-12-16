package confighub_test

import (
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/confighub"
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
	_, ps := confighub.Load(e)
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

func hubWith(t *testing.T, body string) []confighub.Problem {
	t.Helper()
	e := newEnv(t)
	put(t, userHub(e), "hub.toml", "version = 1\n"+body)
	_, ps := confighub.Load(e)
	return ps
}

func TestDigitExemptionOnlyForCountLikeKeys(t *testing.T) {
	digits30 := strings.Repeat("7", 30)
	ps := hubWith(t, "[mcp.x]\ncommand = \"x\"\nenv = { API_KEY = \"123456789012\", PASSWORD = \"123456\", TOKEN = \""+digits30+
		"\", max_tokens = \"4096\", retry_limit = \"3\", cache_size = \"10\" }\n")
	all := problems(ps)
	if len(ps) != 3 {
		t.Fatalf("want 3 problems:\n%s", all)
	}
	for _, k := range []string{"API_KEY", "PASSWORD", "TOKEN"} {
		if !strings.Contains(all, " "+k+" holds") {
			t.Errorf("%s accepted:\n%s", k, all)
		}
	}
	if strings.Contains(all, digits30) || strings.Contains(all, "123456") {
		t.Fatalf("value leaked:\n%s", all)
	}
}

func TestReferencePrefixAndSecretCmdChecked(t *testing.T) {
	tok := tokenLike()
	ps := hubWith(t, "[mcp.docs]\nurl = \"https://e.example/mcp\"\nheaders = { Authorization = { env = \"X\", prefix = \"Bearer "+tok+"\" }, "+
		"Other = { secret_cmd = [\"pass\", \"--token="+tok+"\"] }, Fine = { env = \"Y\", prefix = \"Bearer \" } }\n")
	all := problems(ps)
	if len(ps) != 2 || strings.Contains(all, tok) {
		t.Fatalf("problems:\n%s", all)
	}
	if !strings.Contains(all, "headers Authorization prefix") || !strings.Contains(all, "headers Other secret_cmd") || strings.Contains(all, "Fine") {
		t.Fatalf("problems:\n%s", all)
	}
}

func TestArgsUrlAndHookArgvChecked(t *testing.T) {
	tok := tokenLike()
	ps := hubWith(t, "[mcp.a]\ncommand = \"x\"\nargs = [\"stdio\", \"--token="+tok+"\"]\n"+
		"[mcp.b]\nurl = \"https://me:"+"pw"+"@e.example/mcp\"\n"+
		"[mcp.c]\nurl = \"https://e.example/mcp?api_key=abc&page=2\"\n"+
		"[mcp.d]\nurl = \"https://e.example/mcp?page=2&max_tokens=5\"\n"+
		"[hook.claude.n]\nevent = \"E\"\ncommand = [\"curl\", \"-H\", \"Authorization: Bearer "+tok+"\"]\n")
	all := problems(ps)
	if len(ps) != 4 || strings.Contains(all, tok) || strings.Contains(all, "pw@") || strings.Contains(all, "abc") {
		t.Fatalf("problems:\n%s", all)
	}
	for _, want := range []string{"mcp.a args[1]", "mcp.b url has credentials", "mcp.c url query parameter api_key", "hook.claude.n command[2]"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q:\n%s", want, all)
		}
	}
	if strings.Contains(all, "mcp.d") {
		t.Errorf("harmless url refused:\n%s", all)
	}
}

func TestControlCharactersNeverReachProblemText(t *testing.T) {
	ps := hubWith(t, "[mcp.x]\ncommand = \"x\"\nenv = { \"A\\u001b[31mB_TOKEN\" = \"plain\" }\n"+
		"[mcp.\"a\\u001b[2Jb\"]\ncommand = \"x\"\n"+
		"[hook.\"t\\rool\".n]\nevent = \"E\"\ncommand = [\"x\"]\n")
	if len(ps) < 3 {
		t.Fatalf("problems:\n%s", problems(ps))
	}
	for _, p := range ps {
		for _, s := range []string{p.String(), p.Msg} {
			if strings.ContainsAny(s, "\x1b\r\x00") {
				t.Errorf("control character in %q", s)
			}
		}
	}
}
