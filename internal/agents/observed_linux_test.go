package agents

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScanProcsLinux(t *testing.T) {
	dir := t.TempDir()
	old := ProcDir
	ProcDir = dir
	t.Cleanup(func() { ProcDir = old })
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "stat"), "cpu 1 2 3\nbtime 1700000000\n")
	fields := make([]string, 20)
	for i := range fields {
		fields[i] = "0"
	}
	fields[1], fields[19] = "1", "500" // ppid, starttime: 5 s after boot
	write(filepath.Join(dir, "123", "cmdline"), "claude\x00--resume\x00abc\x00")
	write(filepath.Join(dir, "123", "environ"), "HOME=/h\x00CAIRN_CONVERSATION=01ABC\x00")
	write(filepath.Join(dir, "123", "stat"), "123 (claude code) S "+strings.Join(fields[1:], " "))
	if err := os.Symlink("/work/a", filepath.Join(dir, "123", "cwd")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(dir, "124", "cmdline"), "bash\x00")
	write(filepath.Join(dir, "self", "cmdline"), "claude\x00")
	ps := ScanProcs(context.Background(), obsAdapters)
	if len(ps) != 1 {
		t.Fatalf("procs %+v", ps)
	}
	p := ps[0]
	if p.PID != 123 || p.PPID != 1 || p.Tool != "claude" || p.Cwd != "/work/a" || p.Conv != "01ABC" ||
		strings.Join(p.Args, " ") != "--resume abc" || !p.Start.Equal(time.Unix(1700000005, 0)) {
		t.Fatalf("proc %+v", p)
	}
}
