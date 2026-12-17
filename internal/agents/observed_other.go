//go:build !linux

package agents

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/agents/adapter"
	"github.com/mrqwer/cairn/v3/internal/execx"
)

// procRunner runs ps and lsof (a test replaces it).
var procRunner execx.Runner = execx.OSRunner{}

// psArgs lists every process: pid, parent, owner, elapsed time and the
// command line (split at spaces: a path with a space is cut there).
var psArgs = []string{"-axww", "-o", "pid=,ppid=,uid=,etime=,args="}

// ScanProcs lists the running processes of the tools of as that belong
// to this user, with ps; their working directories come from lsof when
// it is installed (macOS has it), else they stay unknown. The
// environment is not read: CAIRN_CONVERSATION stays unknown.
func ScanProcs(ctx context.Context, as []adapter.Adapter) []ToolProc {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := procRunner.Run(ctx, "ps", psArgs...)
	if err != nil {
		return nil
	}
	ps := parsePS(out, as, os.Getuid(), time.Now())
	if len(ps) == 0 {
		return nil
	}
	pids := make([]string, len(ps))
	for i, p := range ps {
		pids[i] = strconv.Itoa(p.PID)
	}
	if lo, err := procRunner.Run(ctx, "lsof", "-a", "-d", "cwd", "-Fn", "-p", strings.Join(pids, ",")); err == nil || len(lo) > 0 {
		cwd := parseLsofCwd(lo)
		for i := range ps {
			ps[i].Cwd = cwd[ps[i].PID]
		}
	}
	return ps
}

// parsePS reads ps psArgs output: the processes of uid that run a tool.
func parsePS(out []byte, as []adapter.Adapter, uid int, now time.Time) []ToolProc {
	var ps []ToolProc
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		pid, e1 := strconv.Atoi(f[0])
		ppid, e2 := strconv.Atoi(f[1])
		u, e3 := strconv.Atoi(f[2])
		if e1 != nil || e2 != nil || e3 != nil || u != uid {
			continue
		}
		tool := ToolOf(as, f[4:])
		if tool == "" {
			continue
		}
		p := ToolProc{PID: pid, PPID: ppid, Tool: tool, Args: f[5:]}
		if d, ok := parseEtime(f[3]); ok {
			p.Start = now.Add(-d)
		}
		ps = append(ps, p)
	}
	return ps
}

// parseEtime reads ps's elapsed time, [[dd-]hh:]mm:ss.
func parseEtime(s string) (time.Duration, bool) {
	days := 0
	if d, rest, ok := strings.Cut(s, "-"); ok {
		n, err := strconv.Atoi(d)
		if err != nil {
			return 0, false
		}
		days, s = n, rest
	}
	parts := strings.Split(s, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	total := 0
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return 0, false
		}
		total = total*60 + n
	}
	return time.Duration(days)*24*time.Hour + time.Duration(total)*time.Second, true
}

// parseLsofCwd reads lsof -Fn output ("p<pid>" then "n<path>" lines).
func parseLsofCwd(out []byte) map[int]string {
	m := map[int]string{}
	pid := 0
	for _, l := range strings.Split(string(out), "\n") {
		switch {
		case strings.HasPrefix(l, "p"):
			pid, _ = strconv.Atoi(l[1:])
		case strings.HasPrefix(l, "n") && pid > 0:
			m[pid] = l[1:]
		}
	}
	return m
}
