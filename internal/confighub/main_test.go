package confighub_test

import (
	"os"
	"testing"

	"github.com/mrqwer/cairn/internal/agents/testtool"
	"github.com/mrqwer/cairn/internal/confighub"
)

// TestMain lets the test binary act as a fake native tool (testtool) and
// keeps the running-tool scan from seeing the real processes of the
// machine the tests run on.
func TestMain(m *testing.M) {
	testtool.MaybeRun()
	confighub.SetRunningToolsForTest(func([]string) ([]string, error) { return nil, nil })
	os.Exit(m.Run())
}
