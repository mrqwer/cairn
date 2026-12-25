package desk

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAccounts(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	envDir := filepath.Join(home, ".claude-personal")
	for _, d := range []string{envDir, filepath.Join(home, ".claude-work"), filepath.Join(home, ".codex-2")} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := map[string]string{"CLAUDE_CONFIG_DIR": envDir}
	ts := newServerWith(t, Options{State: state, Home: home, Getenv: func(k string) string { return env[k] }})

	list := func() (out []accountInfo) {
		ts.must(200, "GET", "/api/accounts", nil, &out)
		return out
	}
	as := list()
	if len(as) != 3 || as[0].Name != "main" || as[0].Default ||
		as[1].Name != "claude-personal" || !as[1].Default || !as[1].Builtin || as[2].Tool != "codex" || !as[2].Default {
		t.Fatalf("builtin accounts = %+v", as)
	}
	ts.must(201, "POST", "/api/accounts", map[string]string{"tool": "claude", "dir": "~/.claude-work"}, nil)
	ts.must(201, "POST", "/api/accounts", map[string]string{"tool": "codex", "dir": filepath.Join(home, ".codex-2"), "name": "two"}, nil)
	ts.must(201, "POST", "/api/accounts", map[string]string{"tool": "claude", "dir": envDir, "name": "mine"}, nil)
	if as = list(); len(as) != 5 || as[2].Name != "mine" || !as[2].Default || as[2].Builtin {
		t.Fatalf("accounts = %+v", as)
	}
	for name, c := range map[string]struct {
		body map[string]string
		want int
	}{
		"twice":     {map[string]string{"tool": "claude", "dir": "~/.claude-work", "name": "x"}, 409},
		"main":      {map[string]string{"tool": "claude", "dir": "~/.claude", "name": "x"}, 400},
		"same name": {map[string]string{"tool": "claude", "dir": home, "name": "Mine"}, 409},
		"missing":   {map[string]string{"tool": "claude", "dir": "~/nope"}, 400},
		"relative":  {map[string]string{"tool": "claude", "dir": "x"}, 400},
		"bad tool":  {map[string]string{"tool": "agy", "dir": home}, 400},
	} {
		if code, b := ts.call("POST", "/api/accounts", c.body); code != c.want {
			t.Errorf("%s: %d %s, want %d", name, code, b, c.want)
		}
	}
	st, err := openStore(state)
	if err != nil || len(st.accounts()) != 3 {
		t.Fatalf("stored accounts = %+v %v", st.accounts(), err)
	}
	ts.must(204, "POST", "/api/accounts/remove", map[string]string{"tool": "claude", "dir": envDir}, nil)
	ts.must(404, "POST", "/api/accounts/remove", map[string]string{"tool": "claude", "dir": envDir}, nil)
	if as = list(); len(as) != 5 || !as[1].Builtin || as[1].Dir != envDir {
		t.Fatalf("after remove = %+v", as)
	}
}

// TestSessionAccountEnv: the child sees the chosen config folder, and no
// variable at all for the tool's own one.
func TestSessionAccountEnv(t *testing.T) {
	home := t.TempDir()
	envDir, work, cx := filepath.Join(home, ".claude-personal"), filepath.Join(home, ".claude-work"), filepath.Join(home, ".codex-2")
	for _, d := range []string{work, cx} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CLAUDE_CONFIG_DIR", envDir)
	t.Setenv("CODEX_HOME", "")
	ts := newServerWith(t, Options{State: t.TempDir(), Home: home, Getenv: os.Getenv})
	p := ts.addProject()
	ts.must(201, "POST", "/api/accounts", map[string]string{"tool": "claude", "dir": work}, nil)
	ts.must(201, "POST", "/api/accounts", map[string]string{"tool": "codex", "dir": cx}, nil)
	out := filepath.Join(t.TempDir(), "env")
	for _, c := range []struct{ tool, account, dir, env string }{
		{"claude", "", envDir, "CLAUDE_CONFIG_DIR=" + envDir},
		{"claude", work, work, "CLAUDE_CONFIG_DIR=" + work},
		{"claude", filepath.Join(home, ".claude"), filepath.Join(home, ".claude"), "unset"},
		{"codex", cx, cx, "CODEX_HOME=" + cx},
	} {
		_ = os.Remove(out)
		ts.o.ChildEnv = []string{"DESK_FAKE=" + c.tool, "DESK_ENV_OUT=" + out}
		var si sessionInfo
		ts.must(201, "POST", "/api/projects/"+p.ID+"/sessions", map[string]string{"tool": c.tool, "account": c.account, "resume": "r-1"}, &si)
		if si.Account != c.dir {
			t.Errorf("%s %q: account %q, want %q", c.tool, c.account, si.Account, c.dir)
		}
		ss, _ := ts.sess.get(si.Key)
		if err := ts.sess.stop(ss); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(out); err != nil || string(b) != c.env {
			t.Errorf("%s %q: env %q %v, want %q", c.tool, c.account, b, err, c.env)
		}
	}
	if code, b := ts.call("POST", "/api/projects/"+p.ID+"/sessions", map[string]string{"tool": "claude", "account": home}); code != 400 {
		t.Errorf("unlisted folder: %d %s", code, b)
	}
	var ss struct{ Recent []Recent }
	ts.must(200, "GET", "/api/projects/"+p.ID+"/sessions", nil, &ss)
	if len(ss.Recent) == 0 || ss.Recent[0].Account != cx {
		t.Errorf("recent = %+v", ss.Recent)
	}
}

func TestAccountDefaultChosen(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	envDir, work := filepath.Join(home, ".claude-personal"), filepath.Join(home, ".claude-work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	ts := newServerWith(t, Options{State: state, Home: home, Getenv: func(k string) string {
		return map[string]string{"CLAUDE_CONFIG_DIR": envDir}[k]
	}})
	ts.must(201, "POST", "/api/accounts", map[string]string{"tool": "claude", "dir": work}, nil)
	post := func(path, dir string, want int) {
		t.Helper()
		body := map[string]any{"tool": "claude", "dir": dir}
		if path == "enable" {
			body["enabled"] = dir != work
		}
		ts.must(want, "POST", "/api/accounts/"+path, body, nil)
	}
	def := func(want string) {
		t.Helper()
		n := 0
		for i, a := range ts.accounts("claude") {
			if order := []string{filepath.Join(home, ".claude"), envDir, work}; a.Dir != order[i] {
				t.Errorf("order changed: %q at %d", a.Dir, i)
			}
			if a.Default {
				n++
			}
		}
		if dir, err := ts.resolveAccount("claude", "", "", ""); err != nil || dir != want || n != 1 {
			t.Errorf("default = %q %v (%d marked), want %q", dir, err, n, want)
		}
	}
	def(envDir)
	post("default", home, 404)
	post("default", work, 204)
	def(work)
	if as := ts.accounts("codex"); len(as) != 1 || !as[0].Default {
		t.Errorf("codex = %+v", as)
	}
	if st, err := openStore(state); err != nil || st.accountDefault("claude") != work {
		t.Errorf("not kept: %v", err)
	}
	post("enable", work, 204) // off: the environment's folder steps in
	def(envDir)
	post("default", work, 409)
	ts.must(204, "POST", "/api/accounts/enable", map[string]any{"tool": "claude", "dir": work, "enabled": true}, nil)
	def(work)
	post("default", filepath.Join(home, ".claude"), 204)
	def(filepath.Join(home, ".claude"))
	post("default", work, 204)
	post("remove", work, 204)
	def(envDir)
}

func TestAccountSwitchedOff(t *testing.T) {
	home := t.TempDir()
	mainDir, envDir := filepath.Join(home, ".claude"), filepath.Join(home, ".claude-personal")
	o := Options{State: t.TempDir(), Home: home, Getenv: func(k string) string {
		return map[string]string{"CLAUDE_CONFIG_DIR": envDir}[k]
	}}
	ts := newServerWith(t, o)
	ts.fake("claude")
	p := ts.addProject()
	writeLines(t, filepath.Join(envDir, "projects", claudeDirName(p.Path), "c-1.jsonl"), claudeLine("c-1", p.Path, "hi"))
	history := func() int {
		var ss struct{ History []Recent }
		ts.must(200, "GET", "/api/projects/"+p.ID+"/sessions", nil, &ss)
		return len(ss.History)
	}
	enable := func(dir string, on bool, want int) {
		t.Helper()
		ts.must(want, "POST", "/api/accounts/enable", map[string]any{"tool": "claude", "dir": dir, "enabled": on}, nil)
	}
	if n := history(); n != 1 {
		t.Fatalf("history = %d", n)
	}
	enable(envDir, false, 204)
	enable(home, false, 404)
	if as := ts.accounts("claude"); len(as) != 2 || !as[0].Enabled || !as[0].Default || as[1].Enabled || as[1].Default {
		t.Fatalf("accounts = %+v", as)
	}
	if n := history(); n != 0 {
		t.Errorf("history of a switched off account = %d", n)
	}
	if dir, err := ts.resolveAccount("claude", "", "c-1", p.Path); err != nil || dir != mainDir {
		t.Errorf("default = %q %v", dir, err)
	}
	if _, err := ts.resolveAccount("claude", envDir, "", p.Path); err == nil {
		t.Error("a switched off account was accepted")
	}
	enable(mainDir, false, 204)
	if code, b := ts.call("POST", "/api/projects/"+p.ID+"/sessions", map[string]string{"tool": "claude"}); code != 400 {
		t.Errorf("start with every account off: %d %s", code, b)
	}
	if st, err := openStore(o.State); err != nil || len(st.accountsOff()) != 2 {
		t.Errorf("stored = %+v %v", st.accountsOff(), err)
	}
	enable(envDir, true, 204)
	if as := ts.accounts("claude"); !as[1].Default || history() != 1 {
		t.Errorf("switched on again: %+v", as)
	}
}
