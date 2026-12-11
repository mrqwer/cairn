package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/internal/agents/conv"
)

// accountsTestEnv is agentsTestEnv whose fake tool has accounts: its base
// dir ~/.fake holds shared entries and a login file.
func accountsTestEnv(t *testing.T) (dir, tool string) {
	t.Helper()
	dir, _, _ = agentsTestEnv(t)
	tool = writeFakeAdapter(t, dir, "")
	p := filepath.Join(dir, "config/cairn/tools/fake.toml")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, []byte(`
[account]
env = "FAKE_HOME"
base = "~/.fake"
private = [".credentials.json", "auth*"]
login = ["`+tool+`", "login"]
logged_in = ".credentials.json"
`)...)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(dir, ".fake")
	for _, d := range []string{"projects/p1"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for n, c := range map[string]string{"projects/p1/s.jsonl": "t\n", "settings.json": "{}", ".credentials.json": "main login"} {
		if err := os.WriteFile(filepath.Join(base, n), []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, tool
}

func accountDir(dir, name string) string { return filepath.Join(dir, "data/cairn/accounts/fake", name) }

func TestAccountsAddLsRmUndo(t *testing.T) {
	dir, tool := accountsTestEnv(t)
	before := len(historyEvents(t))
	out := mustRun(t, "", "accounts", "add", "fake", "work")
	ad := accountDir(dir, "work")
	if l, err := os.Readlink(filepath.Join(ad, "projects")); err != nil || l != filepath.Join(dir, ".fake/projects") {
		t.Fatalf("link %q %v\n%s", l, err, out)
	}
	if _, err := os.Lstat(filepath.Join(ad, ".credentials.json")); !os.IsNotExist(err) {
		t.Fatal("login file linked")
	}
	log := toolLog(t, tool)
	if !strings.Contains(log, "ARGV:\n  login\n") || !strings.Contains(log, "FAKE_HOME="+ad+"\n") {
		t.Fatalf("login not run on the account:\n%s", log)
	}
	if evs := historyEvents(t); len(evs) != before+1 || evs[0].Kind != "accounts.add" {
		t.Fatalf("history %+v", evs)
	}
	for _, args := range [][]string{{"fake", "main"}, {"fake", "Bad_1"}, {"fake", "work"}, {"nope", "x"}} {
		if out, err := runHost(t, "", append([]string{"accounts", "add", "--no-login"}, args...)...); err == nil {
			t.Fatalf("add %v accepted:\n%s", args, out)
		}
	}

	out = mustRun(t, "", "accounts", "ls")
	if !strings.Contains(out, "fake") || !strings.Contains(out, "main") || !strings.Contains(out, "work") {
		t.Fatalf("ls:\n%s", out)
	}
	lines := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) >= 4 && f[0] == "fake" {
			lines[f[1]] = f[2]
		}
	}
	if lines["main"] != "yes" || lines["work"] != "no" {
		t.Fatalf("logged in: %v\n%s", lines, out)
	}

	// A running conversation on the account blocks rm.
	s := testStore(dir)
	c := conv.Conversation{ID: "01RUNNING0000000000000000A", Tool: "fake", Account: "work"}
	if err := s.Put(c); err != nil {
		t.Fatal(err)
	}
	rel, err := s.AcquireLock("fake", "cairn-"+c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := runHost(t, "", "accounts", "rm", "fake", "work", "--force"); err == nil || !strings.Contains(out+err.Error(), "running") {
		t.Fatalf("rm while running: %v\n%s", err, out)
	}
	if f := accountRow(mustRun(t, "", "accounts", "ls", "--tool", "fake"), "work"); len(f) < 4 || f[3] != "1" {
		t.Fatalf("running count: %v", f)
	}
	rel()
	if out, err := runHost(t, "", "accounts", "rm", "fake", "work"); err == nil {
		t.Fatalf("rm without --force off a terminal:\n%s", out)
	}
	if err := os.WriteFile(filepath.Join(ad, ".credentials.json"), []byte("work login"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "accounts", "rm", "fake", "work", "--force")
	if _, err := os.Lstat(ad); !os.IsNotExist(err) {
		t.Fatal("account dir left")
	}
	for _, p := range []string{".fake/projects/p1/s.jsonl", ".fake/settings.json", ".fake/.credentials.json"} {
		if _, err := os.Stat(filepath.Join(dir, p)); err != nil {
			t.Fatalf("link target %s removed: %v", p, err)
		}
	}
	if out := mustRun(t, "", "accounts", "ls"); strings.Contains(out, "work") {
		t.Fatalf("removed account listed:\n%s", out)
	}
	mustRun(t, "", "undo")
	out = mustRun(t, "", "accounts", "ls")
	if !strings.Contains(out, "work") {
		t.Fatalf("undo did not bring the account back:\n%s", out)
	}
	if _, err := os.Readlink(filepath.Join(ad, "projects")); err != nil {
		t.Fatal("ls did not refresh the links")
	}
}

func TestAccountsLoginAndToolWithoutAccounts(t *testing.T) {
	dir, tool := accountsTestEnv(t)
	mustRun(t, "", "accounts", "add", "fake", "alt", "--no-login")
	if toolLog(t, tool) != "" {
		t.Fatal("--no-login ran the login")
	}
	mustRun(t, "", "accounts", "login", "fake", "alt")
	if !strings.Contains(toolLog(t, tool), "FAKE_HOME="+accountDir(dir, "alt")+"\n") {
		t.Fatalf("login:\n%s", toolLog(t, tool))
	}
	if _, err := runHost(t, "", "accounts", "login", "fake", "nope"); err == nil {
		t.Fatal("login of an unknown account")
	}
	if _, err := runHost(t, "", "accounts", "add", "agy", "x", "--no-login"); err == nil {
		t.Fatal("agy has no accounts")
	}
}

// accountRow is the fields of account name's line in accounts ls output.
func accountRow(out, name string) []string {
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[1] == name {
			return f
		}
	}
	return nil
}

func TestAgentsNewAccountDefaultsAndResume(t *testing.T) {
	dir, tool := accountsTestEnv(t)
	mustRun(t, "", "accounts", "add", "fake", "work", "--no-login")
	if out, err := runHost(t, "", "agents", "new", "fake", "--project", "demo", "--account", "nope"); err == nil {
		t.Fatalf("unknown account accepted:\n%s", out)
	}
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "a1", "--account", "work")
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "a2")
	// cairn.toml sets the default; the project's own wins over it.
	if err := os.WriteFile(filepath.Join(dir, "config/cairn/cairn.toml"), []byte("[agents.account]\nfake = \"work\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "a3")
	pf := filepath.Join(dir, "config/cairn/projects/demo.toml")
	b, err := os.ReadFile(pf)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pf, append(b, []byte("\n[agents.account]\nfake = \"main\"\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "", "agents", "new", "fake", "--project", "demo", "--name", "a4")
	got := map[string]string{}
	cs, err := testStore(dir).List(conv.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		got[c.Name] = c.Account
	}
	if got["a1"] != "work" || got["a2"] != "" || got["a3"] != "work" || got["a4"] != "" {
		t.Fatalf("accounts %v", got)
	}
	if out := mustRun(t, "", "agents", "ls"); !strings.Contains(out, "ACCOUNT") || !strings.Contains(out, "work") {
		t.Fatalf("ls:\n%s", out)
	}

	// A resume runs the tool on the recorded account.
	known := t.TempDir()
	putConv(t, dir, conv.Conversation{ID: conv.NewID(findT0, nil), Tool: "fake", NativeID: nativeUUID(9), Cwd: known, Account: "work",
		LaunchArgv: []string{"fake"}, State: conv.StateStopped, CreatedAt: findT0, LastActivityAt: findT0})
	var id string
	cs, _ = testStore(dir).List(conv.Filter{})
	for _, c := range cs {
		if c.NativeID == nativeUUID(9) {
			id = c.ID
		}
	}
	mustRun(t, "", "agents", "resume", id)
	log := toolLog(t, tool)
	if !strings.Contains(log, "resume\n  "+nativeUUID(9)) || !strings.Contains(log, "FAKE_HOME="+accountDir(dir, "work")+"\n") {
		t.Fatalf("resume not on the account:\n%s", log)
	}
}
