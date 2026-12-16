package confighub

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	agentsdoctor "github.com/mrqwer/cairn/v3/internal/agents/doctor"
	"github.com/pelletier/go-toml/v2"
)

// CheckTimeout bounds one tmux or nvim validation; its process group is
// killed when it ends and the check only warns.
var CheckTimeout = 10 * time.Second

// maxCheckOutput bounds the output kept of one checker run.
const maxCheckOutput = 64 << 10

// maxSocketPath keeps the private tmux socket below the sockaddr_un limit.
const maxSocketPath = 100

var (
	tmuxErrRe = regexp.MustCompile(`snippet\.conf:(\d+): (.*)`)
	luaErrRe  = regexp.MustCompile(`cairn-syntax: (.*)`)
	luaLineRe = regexp.MustCompile(`snippet\.lua:(\d+): (.*)`)
)

// luaCheck compiles the file named by CAIRN_CHECK_FILE with loadfile in
// text mode (it never runs it; a precompiled binary chunk is refused) and
// exits 3 with a marked message on an error.
const luaCheck = `lua local f, e = loadfile(vim.env.CAIRN_CHECK_FILE, "t") ` +
	`if not f then io.stderr:write("cairn-syntax: " .. tostring(e) .. "\n") vim.cmd("cquit 3") end`

// CheckOutput validates rendered bytes before they are written (spec 15):
// every file is at most 1 MiB; "json" and "toml" must parse; "tmux" is
// parsed by `source-file -n` on a private server (`-S <tmp>/sock -f
// /dev/null`, killed afterwards, never the default socket) and "lua" is
// compiled by nvim's loadfile (never run) with HOME and XDG_* in a
// temporary directory. Other formats are not checked. A checker that is
// absent, cannot run or times out yields a warning, never an error: only a
// parse error refuses the file.
func CheckOutput(ctx context.Context, e Env, format string, b []byte) (warn string, err error) {
	if len(b) > maxRendered {
		return "", errors.New("rendered file larger than 1 MiB")
	}
	switch format {
	case "json":
		return "", checkJSON(Normalize(b))
	case "toml":
		var m map[string]any
		if err := toml.Unmarshal(Normalize(b), &m); err != nil {
			return "", errors.New("TOML does not parse: " + cleanLine(firstLine(err.Error())))
		}
		return "", nil
	case "tmux":
		return checkTmux(ctx, e, b)
	case "lua":
		return checkLua(ctx, e, b)
	}
	return "", nil
}

// checkDir makes the private temporary directory of one check below the
// environment's TMPDIR.
func checkDir(e Env) (string, error) {
	return os.MkdirTemp(e.getenv("TMPDIR"), "cairn-check-")
}

// runCheck runs bin directly (no shell) in its own process group with
// exactly env, cwd dir, bounded time and output.
func runCheck(ctx context.Context, dir string, env []string, bin string, args ...string) (out []byte, timedOut bool, err error) {
	cctx, cancel := context.WithTimeout(ctx, CheckTimeout)
	defer cancel()
	out, err = agentsdoctor.Runner{Dir: dir, Env: env, MaxOutput: maxCheckOutput}.Run(cctx, bin, args...)
	return out, cctx.Err() != nil && ctx.Err() == nil, err
}

// checkerFailed is the warning (or, when ctx itself ended, the error) of a
// checker that ran but did not report a parse error.
func checkerFailed(ctx context.Context, tool string, out []byte, timedOut bool, err error) (string, error) {
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case timedOut:
		return fmt.Sprintf("%s check timed out after %s: snippet not validated", tool, CheckTimeout), nil
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return tool + " could not run: snippet not validated", nil
	}
	msg := strings.TrimSpace(string(out))
	if msg == "" {
		msg = err.Error()
	}
	return tool + " check failed (" + cleanLine(firstLine(msg)) + "): snippet not validated", nil
}

func checkTmux(ctx context.Context, e Env, b []byte) (string, error) {
	bin, ok := e.lookTool("tmux")
	if !ok {
		return "tmux not found: snippet not validated", nil
	}
	dir, err := checkDir(e)
	if err != nil {
		return "cannot create a temporary directory: snippet not validated", nil
	}
	defer func() { _ = os.RemoveAll(dir) }()
	sock := filepath.Join(dir, "sock")
	if len(sock) > maxSocketPath {
		return "temporary directory path too long for a tmux socket: snippet not validated", nil
	}
	file := filepath.Join(dir, "snippet.conf")
	if err := os.WriteFile(file, b, 0o600); err != nil {
		return "cannot write a temporary file: snippet not validated", nil
	}
	// TMUX_TMPDIR points into dir as well, so even a tmux that ignored -S
	// could not reach the default server; TMUX (the caller's server) is
	// never passed.
	env := append(agentsdoctor.MinimalEnv(func(string) string { return "" }, dir), "TMUX_TMPDIR="+dir)
	if p := e.getenv("PATH"); p != "" {
		env = append(env, "PATH="+p)
	}
	priv := []string{"-S", sock, "-f", "/dev/null"}
	out, timedOut, runErr := runCheck(ctx, dir, env, bin, append(priv, "start-server", ";", "source-file", "-n", file)...)
	// The server exits by itself without sessions; kill-server makes sure.
	_, _, _ = runCheck(context.WithoutCancel(ctx), dir, env, bin, append(priv, "kill-server")...)
	if runErr == nil {
		return "", nil
	}
	if m := tmuxErrRe.FindSubmatch(out); m != nil && !timedOut {
		return "", fmt.Errorf("tmux snippet does not parse: line %s: %s", m[1], cleanLine(string(m[2])))
	}
	return checkerFailed(ctx, "tmux", out, timedOut, runErr)
}

func checkLua(ctx context.Context, e Env, b []byte) (string, error) {
	bin, ok := e.lookTool("nvim")
	if !ok {
		return "nvim not found: snippet not validated", nil
	}
	dir, err := checkDir(e)
	if err != nil {
		return "cannot create a temporary directory: snippet not validated", nil
	}
	defer func() { _ = os.RemoveAll(dir) }()
	file := filepath.Join(dir, "snippet.lua")
	if err := os.WriteFile(file, b, 0o600); err != nil {
		return "cannot write a temporary file: snippet not validated", nil
	}
	env := append(agentsdoctor.MinimalEnv(func(string) string { return "" }, dir),
		"CAIRN_CHECK_FILE="+file,
		"XDG_CONFIG_HOME="+filepath.Join(dir, "config"), "XDG_DATA_HOME="+filepath.Join(dir, "data"),
		"XDG_STATE_HOME="+filepath.Join(dir, "state"), "XDG_CACHE_HOME="+filepath.Join(dir, "cache"),
		"XDG_RUNTIME_DIR="+filepath.Join(dir, "run"))
	if p := e.getenv("PATH"); p != "" {
		env = append(env, "PATH="+p)
	}
	out, timedOut, runErr := runCheck(ctx, dir, env, bin,
		"--clean", "--headless", "-u", "NONE", "-n", "-i", "NONE", "-c", luaCheck, "-c", "qa!")
	if runErr == nil {
		return "", nil
	}
	if m := luaErrRe.FindSubmatch(out); m != nil && !timedOut {
		if l := luaLineRe.FindSubmatch(m[1]); l != nil {
			return "", fmt.Errorf("lua snippet does not compile: line %s: %s", l[1], cleanLine(string(bytes.TrimSpace(l[2]))))
		}
		return "", errors.New("lua snippet does not load: " + cleanLine(string(bytes.TrimSpace(m[1]))))
	}
	return checkerFailed(ctx, "nvim", out, timedOut, runErr)
}

// lookTool finds a checker binary through Env.LookPath only (tests see
// their fake bin directory, never the system's).
func (e Env) lookTool(name string) (string, bool) {
	if e.LookPath == nil {
		return "", false
	}
	p, err := e.LookPath(name)
	return p, err == nil && p != ""
}
