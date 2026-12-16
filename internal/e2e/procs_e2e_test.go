//go:build e2e

package e2e

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/execx"
	"github.com/mrqwer/cairn/v3/internal/proc"
)

// Process helpers for the e2e tests: /proc on Linux, ps (internal/proc)
// where there is none (macOS). None reads "cannot tell" as "gone".

var hasProcFS = func() bool { _, err := os.Stat("/proc/self/stat"); return err == nil }()

// childPIDs are the children of pid.
func childPIDs(pid int) []int {
	if hasProcFS {
		// Every thread's children: a multithreaded parent (this Go test)
		// may fork from any of them.
		tasks, _ := filepath.Glob("/proc/" + strconv.Itoa(pid) + "/task/*/children")
		var out []int
		for _, task := range tasks {
			b, _ := os.ReadFile(task)
			for _, f := range strings.Fields(string(b)) {
				if n, err := strconv.Atoi(f); err == nil {
					out = append(out, n)
				}
			}
		}
		return out
	}
	ps, err := proc.List(context.Background(), execx.OSRunner{})
	if err != nil {
		return nil
	}
	var out []int
	for _, p := range proc.Children(ps, pid) {
		out = append(out, p.PID)
	}
	return out
}

// psState is the ps state of pid ("" when ps does not list it).
func psState(pid int) string {
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// pidGone reports whether pid has exited: no such process, or a zombie.
func pidGone(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return true
	}
	if hasProcFS {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		if err != nil {
			return os.IsNotExist(err)
		}
		i := strings.LastIndexByte(string(b), ')')
		f := strings.Fields(string(b[i+1:]))
		return len(f) > 0 && f[0] == "Z"
	}
	return strings.HasPrefix(psState(pid), "Z")
}

// rssKiB is the resident set of pid in KiB: /proc VmRSS, else ps rss
// (KiB on both procps and BSD ps).
func rssKiB(t *testing.T, pid int) int {
	t.Helper()
	if !hasProcFS {
		out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
		if err != nil {
			t.Fatalf("ps rss of %d: %v", pid, err)
		}
		n, err := strconv.Atoi(strings.TrimSpace(string(out)))
		if err != nil {
			t.Fatalf("ps rss of %d: %q", pid, out)
		}
		return n
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "VmRSS:" {
			n, err := strconv.Atoi(f[1])
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
	}
	t.Fatalf("no VmRSS for %d", pid)
	return 0
}

// groupMembers are the live (not zombie) processes of process group pgrp.
func groupMembers(pgrp int) []int {
	var out []int
	if hasProcFS {
		ents, _ := os.ReadDir("/proc")
		for _, en := range ents {
			pid, err := strconv.Atoi(en.Name())
			if err != nil {
				continue
			}
			b, err := os.ReadFile("/proc/" + en.Name() + "/stat")
			if err != nil {
				continue
			}
			i := strings.LastIndexByte(string(b), ')')
			f := strings.Fields(string(b[i+1:]))
			if len(f) > 2 && f[0] != "Z" && f[2] == strconv.Itoa(pgrp) {
				out = append(out, pid)
			}
		}
		return out
	}
	ps, err := proc.List(context.Background(), execx.OSRunner{})
	if err != nil {
		// Cannot tell: report the group as still there, never as empty.
		return []int{pgrp}
	}
	for _, p := range ps {
		if p.PGID == pgrp && !pidGone(p.PID) {
			out = append(out, p.PID)
		}
	}
	return out
}

// TestProcHelpers: the helpers see this test process and its child, with
// /proc and with ps (the macOS path, also run here).
func TestProcHelpers(t *testing.T) {
	old := hasProcFS
	t.Cleanup(func() { hasProcFS = old })
	for _, procfs := range []bool{old, false} {
		hasProcFS = procfs
		cmd := exec.Command("sleep", "30")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, c := range childPIDs(os.Getpid()) {
			found = found || c == cmd.Process.Pid
		}
		if !found || pidGone(cmd.Process.Pid) || rssKiB(t, os.Getpid()) <= 0 {
			_ = cmd.Process.Kill()
			t.Fatalf("procfs %v: children %v, gone %v", procfs, childPIDs(os.Getpid()), pidGone(cmd.Process.Pid))
		}
		pg, _ := syscall.Getpgid(os.Getpid())
		if len(groupMembers(pg)) == 0 {
			t.Fatalf("procfs %v: own group empty", procfs)
		}
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		if !pidGone(cmd.Process.Pid) {
			t.Fatalf("procfs %v: reaped child not gone", procfs)
		}
	}
}
