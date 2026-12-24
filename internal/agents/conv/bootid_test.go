package conv

import (
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/fsx"
)

// TestReadBootID: the system's boot id is readable on Linux (/proc) and
// macOS (kern.bootsessionuuid), so locks there record and match it.
func TestReadBootID(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("no boot id on " + runtime.GOOS)
	}
	if id := readBootID(); len(id) < 32 || strings.ContainsAny(id, " \n") {
		t.Fatalf("boot id %q", id)
	}
}

// TestLockLiveWithBootID: a held lock looks live with any boot id source
// (a macOS-style UUID here), and not once the boot changed or with none.
func TestLockLiveWithBootID(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows locks record the process creation time, not a boot id (alive_windows_test.go)")
	}
	old := bootID
	t.Cleanup(func() { bootID = old })
	boot := "6B9C3F52-1D2E-4C55-9A0B-6F1E2D3C4B5A"
	bootID = func() string { return boot }
	s := Store{Root: fsx.Root{Dir: "/"}, Dir: t.TempDir()}
	release, err := s.AcquireLock("claude", "n1")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	b, _ := os.ReadFile(s.lockPath("claude", "n1"))
	if string(b) != strconv.Itoa(os.Getpid())+" "+boot || !s.LockLive("claude", "n1") {
		t.Fatalf("held lock %q not live", b)
	}
	boot = "another-boot"
	if s.LockLive("claude", "n1") {
		t.Fatal("a lock from an earlier boot is live")
	}
	release()
	bootID = func() string { return "" }
	r2, err := s.AcquireLock("claude", "n1")
	if err != nil {
		t.Fatal(err)
	}
	defer r2()
	if s.LockLive("claude", "n1") {
		t.Fatal("no boot id: a lock must not look live (the pid may be reused)")
	}
}
