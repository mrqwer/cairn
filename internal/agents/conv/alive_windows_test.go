//go:build windows

package conv

import (
	"os"
	"strconv"
	"testing"
)

func TestHolderLiveWindows(t *testing.T) {
	me, stamp := os.Getpid(), holderStamp()
	if stamp == "" || !holderLive(me, stamp) {
		t.Fatalf("this process must be live (stamp %q)", stamp)
	}
	n, _ := strconv.ParseInt(stamp, 10, 64)
	for _, tc := range []struct {
		pid   int
		stamp string
	}{
		{me, strconv.FormatInt(n+1, 10)}, // pid reused by another process
		{me, ""},
		{1 << 30, stamp}, // no such process
	} {
		if holderLive(tc.pid, tc.stamp) {
			t.Errorf("holderLive(%d, %q) = true", tc.pid, tc.stamp)
		}
	}
}
