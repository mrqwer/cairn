//go:build !linux

package agents

import (
	"testing"
	"time"
)

func TestParsePSAndLsof(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	out := []byte("  10     1   501   01:05 /opt/bin/claude --resume abc\n  11     1   502   00:01 claude\n  12     1   501 1-00:00:01 vim x\n")
	ps := parsePS(out, obsAdapters, 501, now)
	if len(ps) != 1 || ps[0].PID != 10 || ps[0].Tool != "claude" || !ps[0].Start.Equal(now.Add(-65*time.Second)) || len(ps[0].Args) != 2 {
		t.Fatalf("ps %+v", ps)
	}
	if d, ok := parseEtime("1-02:03:04"); !ok || d != 26*time.Hour+3*time.Minute+4*time.Second {
		t.Fatalf("etime %v", d)
	}
	if m := parseLsofCwd([]byte("p10\nfcwd\nn/work/a\np11\nn/b\n")); m[10] != "/work/a" || m[11] != "/b" {
		t.Fatalf("lsof %v", m)
	}
}
