package host

import (
	"os"
	"testing"
)

// The test binary doubles as the fake tool and as `cairn-desk hook`.
func TestMain(m *testing.M) {
	switch os.Getenv("HOST_TEST_ROLE") {
	case "tool":
		fakeTool()
		os.Exit(0)
	case "hook":
		os.Exit(RunHook(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	case "exit":
		os.Exit(0)
	}
	os.Exit(m.Run())
}
