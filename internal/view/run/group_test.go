package run

import (
	"os"
	"slices"
	"strconv"
	"syscall"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/proc"
)

// TestGroupTreePS: without /proc the handoff child's group members are
// read from ps: the child and its descendants in its group, not a process
// of the group outside its tree nor one of another group.
func TestGroupTreePS(t *testing.T) {
	oldHas, oldList := hasProcFS, psList
	t.Cleanup(func() { hasProcFS, psList = oldHas, oldList })
	hasProcFS = false
	me := os.Getpid()
	pg, err := syscall.Getpgid(me)
	if err != nil {
		t.Fatal(err)
	}
	g, o := strconv.Itoa(pg), strconv.Itoa(pg+100000)
	psList = func() ([]proc.Proc, error) {
		return proc.Parse([]byte(strconv.Itoa(me) + " 1 " + g + " 0 501 cairn\n" +
			"900001 " + strconv.Itoa(me) + " " + g + " 0 501 nvim\n" +
			"900002 900001 " + g + " 0 501 sh\n" +
			"900003 900001 " + o + " 0 501 bg\n" +
			"900004 1 " + g + " 0 501 other\n")), nil
	}
	got := groupTree(me)
	slices.Sort(got)
	want := []int{me, 900001, 900002}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("groupTree = %v, want %v", got, want)
	}
	psList = func() ([]proc.Proc, error) { return nil, os.ErrNotExist }
	if got := groupTree(me); !slices.Equal(got, []int{me}) {
		t.Fatalf("failed ps: %v", got)
	}
}
