// Package proc lists processes where there is no /proc (macOS): one ps
// run, parsed. Linux keeps reading /proc in its callers.
package proc

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/execx"
)

// Proc is one process as ps reports it. Comm is the program's base name
// (macOS ps prints argv[0], a path or not; a login shell keeps its leading
// "-"; a name with spaces, such as tmux's "tmux: server (…)", is kept
// whole unless it is an absolute path).
type Proc struct {
	PID, PPID, PGID, TPGID, UID int
	Comm                        string
}

// PSArgs is the ps argv after the binary: every process, no header, the
// command last so a name with spaces stays whole. Both BSD (macOS) and
// procps ps accept it.
var PSArgs = []string{"-axww", "-o", "pid=,ppid=,pgid=,tpgid=,uid=,comm="}

// Parse reads the output of ps PSArgs; malformed lines are skipped.
func Parse(out []byte) []Proc {
	var ps []Proc
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		var n [5]int
		ok := true
		for i := range n {
			v, err := strconv.Atoi(f[i])
			ok = ok && err == nil
			n[i] = v
		}
		if !ok {
			continue
		}
		// The command is the rest of the line after the five numbers.
		rest := line
		for range 5 {
			rest = strings.TrimLeft(rest, " \t")
			rest = rest[strings.IndexAny(rest, " \t"):]
		}
		comm := strings.TrimSpace(rest)
		if strings.HasPrefix(comm, "/") || !strings.ContainsAny(comm, " \t") {
			comm = filepath.Base(comm)
		}
		ps = append(ps, Proc{PID: n[0], PPID: n[1], PGID: n[2], TPGID: n[3], UID: n[4], Comm: comm})
	}
	return ps
}

// List runs ps through r (5 s at most) and parses it.
func List(ctx context.Context, r execx.Runner) ([]Proc, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := r.Run(ctx, "ps", PSArgs...)
	if err != nil {
		return nil, err
	}
	return Parse(out), nil
}

// Find is the process pid of ps (ok false when it is not listed).
func Find(ps []Proc, pid int) (Proc, bool) {
	for _, p := range ps {
		if p.PID == pid {
			return p, true
		}
	}
	return Proc{}, false
}

// Children are the processes whose parent is pid.
func Children(ps []Proc, pid int) []Proc {
	var out []Proc
	for _, p := range ps {
		if p.PPID == pid {
			out = append(out, p)
		}
	}
	return out
}

// ArgsPS is the ps argv listing each process's pid and full command line.
var ArgsPS = []string{"-axww", "-o", "pid=,args="}

// interpreters run a script named by their first non-option argument. On
// Linux such a process's comm is the script's name (the kernel runs the
// shebang); macOS ps shows the interpreter.
var interpreters = map[string]bool{"node": true, "nodejs": true, "bun": true, "deno": true, "python": true, "python3": true, "ruby": true, "perl": true}

// ParseScripts reads ps ArgsPS output: for each interpreter process, the
// base name of the script it runs (the first argument that is not an
// option). Arguments are split at spaces, so a script path with a space
// is cut there.
func ParseScripts(out []byte) map[int]string {
	m := map[int]string{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil || !interpreters[strings.TrimRight(filepath.Base(f[1]), "0123456789.")] && !interpreters[filepath.Base(f[1])] {
			continue
		}
		for _, a := range f[2:] {
			if !strings.HasPrefix(a, "-") {
				m[pid] = filepath.Base(a)
				break
			}
		}
	}
	return m
}

// Scripts runs ps ArgsPS through r and parses it (ParseScripts).
func Scripts(ctx context.Context, r execx.Runner) (map[int]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := r.Run(ctx, "ps", ArgsPS...)
	if err != nil {
		return nil, err
	}
	return ParseScripts(out), nil
}
