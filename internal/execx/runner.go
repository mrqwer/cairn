// Package execx abstracts running external commands so they can be faked in tests.
package execx

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Runner runs a command and returns its combined output.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// EnvRunner is a Runner that can also add environment variables
// ("KEY=value") to the inherited environment of one command. Wrappers must
// implement RunEnv themselves, so no environment is ever dropped silently.
type EnvRunner interface {
	Runner
	RunEnv(ctx context.Context, env []string, name string, args ...string) ([]byte, error)
}

// OSRunner runs real commands. Env, when non-nil, is the complete
// environment of the child ("KEY=value" pairs); nil inherits the caller's.
// Dir, when set, is the child's working directory. Stdin, when set, is the
// child's input; with Stdout set, the child writes to Stdout and Stderr
// (a terminal stays a terminal) and Run returns no output. Interrupt, when
// set, is sent instead of SIGKILL when ctx ends, so the child can clean up
// (git removes its lock files); it is killed WaitDelay later.
type OSRunner struct {
	Env       []string
	Dir       string
	Stdin     io.Reader
	Stdout    io.Writer
	Stderr    io.Writer
	Interrupt os.Signal
}

func (r OSRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// A grandchild holding the output pipe open must not block Run forever
	// after ctx is cancelled.
	cmd.WaitDelay = 5 * time.Second
	if r.Env != nil {
		cmd.Env = r.Env
	}
	cmd.Dir = r.Dir
	if r.Interrupt != nil {
		sig := r.Interrupt
		cmd.Cancel = func() error { return cmd.Process.Signal(sig) }
	}
	cmd.Stdin = r.Stdin
	if r.Stdout != nil {
		cmd.Stdout, cmd.Stderr = r.Stdout, r.Stderr
		if cmd.Stderr == nil {
			cmd.Stderr = r.Stdout
		}
		return nil, cmd.Run()
	}
	return cmd.CombinedOutput()
}

// RunEnv runs the command with env added to r.Env (or to the caller's
// environment when r.Env is nil).
func (r OSRunner) RunEnv(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	base := r.Env
	if base == nil {
		base = os.Environ()
	}
	r.Env = append(append([]string(nil), base...), env...)
	return r.Run(ctx, name, args...)
}

// Response is a canned result for FakeRunner.
type Response struct {
	Out []byte
	Err error
}

// FakeRunner returns canned responses keyed by the space-joined command line
// and records every call.
type FakeRunner struct {
	Responses map[string]Response
	Calls     [][]string
	// Envs holds the environment additions of each call, aligned with
	// Calls (nil for Run).
	Envs [][]string
}

// RunEnv records env and answers like Run.
func (f *FakeRunner) RunEnv(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	out, err := f.Run(ctx, name, args...)
	f.Envs[len(f.Envs)-1] = append([]string(nil), env...)
	return out, err
}

func (f *FakeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	call := append([]string{name}, args...)
	f.Calls = append(f.Calls, call)
	f.Envs = append(f.Envs, nil)
	key := strings.Join(call, " ")
	resp, ok := f.Responses[key]
	if !ok {
		return nil, fmt.Errorf("execx: unexpected command %q", key)
	}
	return resp.Out, resp.Err
}
