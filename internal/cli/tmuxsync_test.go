package cli

import (
	"context"
	"strings"
	"testing"
)

// hookFake is the fake driver with hooks (fakeDriver has none, so the
// other tests see no hook calls).
type hookFake struct {
	*fakeDriver
	hooks map[string]string
}

func (h *hookFake) SetHook(_ context.Context, hook, command string) error {
	h.rec("SetHook %s", hook)
	h.hooks[hook] = command
	return nil
}

func (h *hookFake) UnsetHook(_ context.Context, hook string) error {
	h.rec("UnsetHook %s", hook)
	delete(h.hooks, hook)
	return nil
}

func (h *hookFake) Hooks(context.Context) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range h.hooks {
		out[k] = v
	}
	return out, nil
}

func hookTestEnv(t *testing.T) (string, *hookFake) {
	t.Helper()
	dir, fd := wsTestEnv(t)
	hf := &hookFake{fakeDriver: fd, hooks: map[string]string{}}
	newDriver = func(socket string) (wsDriver, error) { fd.socket = socket; return hf, nil }
	self := dir + "/bin/cairn"
	writeFile(t, self, "")
	old := exePath
	t.Cleanup(func() { exePath = old })
	exePath = func() (string, error) { return self, nil }
	return dir, hf
}

func TestHookCommand(t *testing.T) {
	got, err := hookCommand("/opt/cairn/bin/cairn", "")
	if err != nil || got != `run-shell -b "CAIRN_ORIGIN=tmux /opt/cairn/bin/cairn system poke tmux"` {
		t.Fatalf("%q %v", got, err)
	}
	got, err = hookCommand("/opt/cairn/bin/cairn", "work")
	if err != nil || got != `run-shell -b "CAIRN_ORIGIN=tmux CAIRN_TMUX_SOCKET=work /opt/cairn/bin/cairn system poke tmux"` {
		t.Fatalf("%q %v", got, err)
	}
	for _, bad := range [][2]string{{"/my bin/cairn", ""}, {`/x"y`, ""}, {"/c", "a;b"}, {"/c$HOME", ""}} {
		if _, err := hookCommand(bad[0], bad[1]); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// cairn sync sets the six hooks once the server runs, only when
// sync.tmux_hooks is on; off removes them.
func TestSyncSetsHooksAndOffRemovesThem(t *testing.T) {
	dir, hf := hookTestEnv(t)
	addProject(t, "api", dir)
	mustRun(t, "", "sync", "--plan")
	if len(hf.hooks) != 0 {
		t.Fatalf("plan set hooks %v", hf.hooks)
	}
	mustRun(t, "", "sync")
	if len(hf.hooks) != len(tmuxHookEvents) || !strings.HasSuffix(hf.hooks["window-renamed"], "/bin/cairn system poke tmux\"") {
		t.Fatalf("hooks %v", hf.hooks)
	}
	n := len(hf.calls)
	mustRun(t, "", "sync") // already set: not set again
	for _, c := range hf.calls[n:] {
		if strings.HasPrefix(c, "SetHook") {
			t.Fatalf("set again: %v", hf.calls[n:])
		}
	}
	if out := mustRun(t, "", "system", "tmux", "hooks", "status"); !strings.Contains(out, "window-renamed[77]") {
		t.Fatalf("status:\n%s", out)
	}
	if out := mustRun(t, "", "system", "tmux", "hooks", "off"); !strings.Contains(out, "tmux_hooks = false") || len(hf.hooks) != 0 {
		t.Fatalf("off:\n%s\n%v", out, hf.hooks)
	}
	writeFile(t, testDirs(t).Config+"/cairn.toml", "[sync]\ntmux_hooks = false\n")
	mustRun(t, "", "sync")
	if len(hf.hooks) != 0 {
		t.Fatalf("set with tmux_hooks = false: %v", hf.hooks)
	}
	mustRun(t, "", "system", "tmux", "hooks", "on")
	if len(hf.hooks) != len(tmuxHookEvents) {
		t.Fatalf("on: %v", hf.hooks)
	}
}

// A hand rename is drift; import --print shows it, --keep writes it into
// the config (one event, comments kept) and the plan is clean again.
func TestKeepAdoptsRenames(t *testing.T) {
	dir, fd := wsTestEnv(t)
	path := writeCommented(t, dir)
	mustRun(t, "", "sync")
	s := fd.session(t, "api")
	s.name, s.windows[1].name = "api2", "server"
	plan := mustRun(t, "", "sync", "--plan")
	if !strings.Contains(plan, `session renamed in tmux: "api"→"api2"`) || !strings.Contains(plan, `window run renamed in tmux: "run"→"server"`) {
		t.Fatalf("plan:\n%s", plan)
	}
	if out := mustRun(t, "", "project", "import", "api", "--print"); !strings.Contains(out, `~ window run: "run" → "server"`) ||
		!strings.Contains(out, "--keep") {
		t.Fatalf("print:\n%s", out)
	}
	mustRun(t, "", "project", "import", "api", "--keep", "--yes")
	got := readFile(t, path)
	if !strings.Contains(got, `session = "api2"`) || !strings.Contains(got, "key = \"run\"\nname = \"server\"") || !strings.Contains(got, "# where I work") {
		t.Fatalf("file:\n%s", got)
	}
	if e := histEvents(t)[0]; e.Kind != kindAdoptRenames {
		t.Fatalf("event %+v", e)
	}
	if plan := mustRun(t, "", "sync", "--plan"); strings.Contains(plan, "renamed") {
		t.Fatalf("plan after keep:\n%s", plan)
	}
}

// With sync.adopt_tmux_renames the poke the hooks run adopts at once,
// recorded with origin tmux; without it the poke only bumps the bus.
func TestPokeAdoptsWhenAsked(t *testing.T) {
	dir, fd := wsTestEnv(t)
	path := writeCommented(t, dir)
	mustRun(t, "", "sync")
	fd.session(t, "api").windows[0].name = "editor"
	mustRun(t, "", "system", "poke", "tmux")
	if strings.Contains(readFile(t, path), `name = "editor"`) {
		t.Fatal("adopted without the setting")
	}
	writeFile(t, testDirs(t).Config+"/cairn.toml", "[sync]\nadopt_tmux_renames = true\n")
	t.Setenv("CAIRN_ORIGIN", "tmux")
	mustRun(t, "", "system", "poke", "tmux")
	if !strings.Contains(readFile(t, path), `name = "editor"`) {
		t.Fatalf("file:\n%s", readFile(t, path))
	}
	if e := histEvents(t)[0]; e.Kind != kindAdoptRenames || e.Origin != "tmux" {
		t.Fatalf("event %+v", e)
	}
}
