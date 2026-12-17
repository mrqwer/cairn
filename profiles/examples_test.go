// Package profiles_test checks that every example profile under examples/
// loads with cairn's real loaders and plans without errors, in a temporary
// HOME and XDG tree and on a private tmux socket (the default tmux server is
// never contacted).
package profiles_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/agents/profile"
	"github.com/mrqwer/cairn/v3/internal/cli"
	"github.com/mrqwer/cairn/v3/internal/config"
	"github.com/mrqwer/cairn/v3/internal/fsx"
	"github.com/mrqwer/cairn/v3/internal/testenv"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/workspace"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

var sock = fmt.Sprintf("cairn-profiles-%d", os.Getpid())

func examples(t *testing.T) []string {
	t.Helper()
	ents, err := os.ReadDir("examples")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	if len(out) < 3 {
		t.Fatalf("want at least 3 example profiles, found %v", out)
	}
	return out
}

// isolate points HOME, every XDG directory and tmux at a fresh temp dir and
// copies the example into $XDG_CONFIG_HOME/cairn, as a user would.
func isolate(t *testing.T, example string) (string, xdg.Dirs) {
	t.Helper()
	home := t.TempDir()
	for env, sub := range map[string]string{
		"XDG_CONFIG_HOME": ".config", "XDG_STATE_HOME": ".local/state", "XDG_DATA_HOME": ".local/share",
		"XDG_CACHE_HOME": ".cache", "XDG_RUNTIME_DIR": "run",
	} {
		dir := filepath.Join(home, sub)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv(env, dir)
	}
	// The socket path must fit its limit whatever the example's name.
	t.Setenv("TMUX_TMPDIR", testenv.SocketDir(t))
	t.Setenv("HOME", home)
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	t.Setenv("CAIRN_TMUX_SOCKET", sock)
	t.Setenv(config.EnvName("profile"), "")
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(dirs.Config, os.DirFS(filepath.Join("examples", example))); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := exec.LookPath("tmux"); err == nil {
			_ = exec.Command("tmux", "-L", sock, "kill-server").Run() // private socket in TMUX_TMPDIR only
		}
	})
	return home, dirs
}

// makeRoots creates every project root below the temp HOME.
func makeRoots(t *testing.T, dirs xdg.Dirs) int {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dirs.Config, "projects", "*.toml"))
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		p, err := workspace.Decode(data)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if !strings.HasPrefix(p.Root, "~/") {
			t.Fatalf("%s: root %q must start with ~/ (no machine-specific paths)", f, p.Root)
		}
		if err := os.MkdirAll(filepath.Join(dirs.Home, p.Root[2:]), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return len(files)
}

func run(t *testing.T, args ...string) string {
	t.Helper()
	cmd := cli.NewRootCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("cairn %s: %v\n%s", strings.Join(args, " "), err, buf.String())
	}
	return buf.String()
}

func TestExampleProfilesLoadAndPlan(t *testing.T) {
	for _, ex := range examples(t) {
		t.Run(ex, func(t *testing.T) {
			_, dirs := isolate(t, ex)
			nProjects := makeRoots(t, dirs)

			cfg, prov, err := config.Load(fsx.Root{Dir: "/"}, dirs, os.Getenv)
			if err != nil {
				t.Fatalf("config.Load: %v", err)
			}
			if ex == "tmux-heavy" {
				// cairn.toml picks profile laptop; its layer must win.
				if o := prov["agents.max_running"]; cfg.Agents.MaxRunning != 2 || o.Layer != "profile" {
					t.Fatalf("agents.max_running = %d from %+v, want 2 from the laptop profile layer", cfg.Agents.MaxRunning, o)
				}
			}
			if ex == "devlog-owner" {
				// Modules are set, not detected; the laptop layer turns host on.
				if o := prov["modules.host"]; !cfg.Modules["host"] || o.Layer != "profile" {
					t.Fatalf("modules.host = %v from %+v, want true from the laptop profile layer", cfg.Modules["host"], o)
				}
				for _, m := range []string{"notes", "hub", "knowledge"} {
					if o := prov["modules."+m]; !cfg.Modules[m] || o.Layer != "user" {
						t.Fatalf("modules.%s = %v from %+v, want true from cairn.toml", m, cfg.Modules[m], o)
					}
				}
			}
			if errs := cfg.Validate(); len(errs) > 0 {
				t.Fatalf("config.Validate: %v", errs)
			}

			projects, lerrs, err := workspace.Load(fsx.Root{Dir: "/"}, dirs)
			if err != nil || len(lerrs) > 0 {
				t.Fatalf("workspace.Load: %v %v", err, lerrs)
			}
			if len(projects) != nProjects {
				t.Fatalf("loaded %d projects, want %d", len(projects), nProjects)
			}

			profs, perrs, err := profile.Load(fsx.Root{Dir: "/"}, dirs)
			if err != nil || len(perrs) > 0 {
				t.Fatalf("profile.Load: %v %v", err, perrs)
			}
			for _, p := range projects {
				if ex == "devlog-owner" && !strings.HasPrefix(p.Note, filepath.Join(dirs.Home, "notes")+"/") {
					t.Fatalf("project %s: note %q, want a path in the vault ~/notes", p.ID, p.Note)
				}
				if d := p.Agents.DefaultProfile; d != "" {
					if _, ok := profs[d]; !ok {
						t.Fatalf("project %s: default_profile %q is not in agents/profiles.toml", p.ID, d)
					}
				}
			}

			// The same files through the CLI a user runs (config + hub, agent profiles).
			if out := run(t, "config", "validate"); !strings.Contains(out, "configuration ok") {
				t.Fatalf("config validate:\n%s", out)
			}
			run(t, "agents", "profile", "ls")

			if _, err := exec.LookPath("tmux"); err != nil {
				t.Skip("tmux not installed: cairn plan not run")
			}
			var pj view.PlanJSON
			out := run(t, "plan", "--json")
			if err := json.Unmarshal([]byte(out), &pj); err != nil {
				t.Fatalf("plan --json: %v\n%s", err, out)
			}
			if len(pj.LoadErrors) > 0 {
				t.Fatalf("plan load errors: %+v", pj.LoadErrors)
			}
			active := 0
			for _, p := range projects {
				if p.Status == workspace.StatusActive {
					active++
				}
			}
			creates := 0
			for _, op := range pj.Ops {
				if op.Destructive {
					t.Fatalf("destructive op on an empty server: %+v", op)
				}
				if op.Kind == "create-session" {
					creates++
				}
			}
			if creates != active {
				t.Fatalf("plan creates %d sessions, want one per active project (%d):\n%s", creates, active, out)
			}
		})
	}
}

// Example profiles are copied by strangers: no personal paths, addresses or
// tokens (principle 13).
func TestExampleProfilesHoldNothingPersonal(t *testing.T) {
	bad := []*regexp.Regexp{
		regexp.MustCompile(`/home/[a-z][a-z0-9_-]*/`),
		regexp.MustCompile(`/Users/[A-Za-z]`),
		regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[a-z]{2,}`),
		regexp.MustCompile(`(sk-|ghp_|xoxb-|AKIA)[A-Za-z0-9]{8,}`),
	}
	err := filepath.WalkDir("examples", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, re := range bad {
			if m := re.Find(data); m != nil {
				t.Errorf("%s: %q looks personal; use ~/projects/<name> or a placeholder", path, m)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// cairnCmdRe finds the cairn command lines in tmux.conf.example: inside
// double quotes or a #( ) status format, up to a pipe or a redirection.
var cairnCmdRe = regexp.MustCompile(`(?:"|#\()(cairn [^"|)>]*)`)

// Every cairn command a tmux.conf.example binds must exist in the real CLI:
// subcommand, flags, argument count and --screen values.
func TestTmuxConfExamplesUseRealCommands(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("examples", "*", "tmux.conf.example"))
	if len(files) == 0 {
		t.Fatal("no tmux.conf.example found")
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}
			for _, m := range cairnCmdRe.FindAllStringSubmatch(line, -1) {
				n++
				if err := checkCairnCommand(strings.Fields(m[1])[1:]); err != nil {
					t.Errorf("%s: %q: %v", f, m[1], err)
				}
			}
		}
		if n == 0 {
			t.Errorf("%s: no cairn command found", f)
		}
	}
}

func checkCairnCommand(args []string) error {
	root := cli.NewRootCmd()
	cmd, rest, err := root.Find(args)
	if err != nil {
		return err
	}
	if cmd == root || !cmd.Runnable() {
		return fmt.Errorf("not a runnable cairn command")
	}
	if err := cmd.ParseFlags(rest); err != nil {
		return err
	}
	if err := cmd.ValidateArgs(cmd.Flags().Args()); err != nil {
		return err
	}
	if fl := cmd.Flags().Lookup("screen"); fl != nil && fl.Changed {
		_, err := view.ParseScreen(fl.Value.String())
		return err
	}
	return nil
}
