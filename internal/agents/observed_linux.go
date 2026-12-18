package agents

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/adapter"
)

// ProcDir is where ScanProcs reads processes (a test points it at a
// fixture).
var ProcDir = "/proc"

// clockTicks is the kernel's USER_HZ, 100 on every Linux cairn runs on.
const clockTicks = 100

// ScanProcs lists the running processes of the tools of as that belong
// to this user, from /proc: argv, working directory, CAIRN_CONVERSATION
// and start time. A process that ends while it is read is left out.
func ScanProcs(_ context.Context, as []adapter.Adapter) []ToolProc {
	ents, err := os.ReadDir(ProcDir)
	if err != nil {
		return nil
	}
	boot := bootTime()
	uid := uint32(os.Getuid()) //nolint:gosec // a uid fits
	var out []ToolProc
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		dir := filepath.Join(ProcDir, e.Name())
		if fi, err := os.Stat(dir); err != nil || fi.Sys().(*syscall.Stat_t).Uid != uid {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, "cmdline"))
		if err != nil || len(raw) == 0 {
			continue
		}
		argv := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
		tool := ToolOf(as, argv)
		if tool == "" {
			continue
		}
		p := ToolProc{PID: pid, Tool: tool, Args: argv[1:]}
		p.Cwd, _ = os.Readlink(filepath.Join(dir, "cwd"))
		if env, err := os.ReadFile(filepath.Join(dir, "environ")); err == nil {
			for _, kv := range bytes.Split(env, []byte{0}) {
				if v, ok := bytes.CutPrefix(kv, []byte("CAIRN_CONVERSATION=")); ok {
					p.Conv = string(v)
				}
			}
		}
		if st, err := os.ReadFile(filepath.Join(dir, "stat")); err == nil {
			// Fields after the command (in parentheses, maybe with spaces):
			// state ppid ... starttime is the 20th of them.
			if i := bytes.LastIndexByte(st, ')'); i >= 0 {
				f := strings.Fields(string(st[i+1:]))
				if len(f) > 19 {
					p.PPID, _ = strconv.Atoi(f[1])
					if ticks, err := strconv.ParseInt(f[19], 10, 64); err == nil && !boot.IsZero() {
						p.Start = boot.Add(time.Duration(ticks) * time.Second / clockTicks)
					}
				}
			}
		}
		out = append(out, p)
	}
	return out
}

// bootTime is btime of /proc/stat (zero when unknown).
func bootTime() time.Time {
	b, err := os.ReadFile(filepath.Join(ProcDir, "stat"))
	if err != nil {
		return time.Time{}
	}
	for _, l := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "btime "); ok {
			if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
				return time.Unix(n, 0)
			}
		}
	}
	return time.Time{}
}
