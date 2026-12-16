package confighub

import (
	"errors"
	"os"
	"slices"
	"strconv"
	"testing"

	"github.com/mrqwer/cairn/v3/internal/proc"
)

// TestScanRunningPS: without /proc (macOS) the running-tool scan reads
// one ps listing; this process is never counted.
func TestScanRunningPS(t *testing.T) {
	oldHas, oldList, oldScripts := hasProcFS, psList, psScripts
	t.Cleanup(func() { hasProcFS, psList, psScripts = oldHas, oldList, oldScripts })
	hasProcFS = false
	psScripts = func() (map[int]string, error) { return map[int]string{11: "gemini.js"}, nil }
	self := strconv.Itoa(os.Getpid())
	ps := proc.Parse([]byte("  10 1 10 0 501 /opt/homebrew/bin/codex\n  11 1 11 0 501 node\n " + self + " 1 1 0 501 claude\n"))
	psList = func() ([]proc.Proc, error) { return ps, nil }
	got, err := scanRunning([]string{"claude", "codex", "agy", "gemini"})
	if err != nil || !slices.Equal(got, []string{"codex", "gemini"}) {
		t.Fatalf("%q %v", got, err)
	}
	psList = func() ([]proc.Proc, error) { return nil, errors.New("no ps") }
	if _, err := scanRunning([]string{"claude"}); err == nil {
		t.Fatal("a failed ps is no error")
	}
}
