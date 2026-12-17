package confighub_test

import (
	"testing"

	"github.com/mrqwer/cairn/v3/internal/agents/testtool"
	"github.com/mrqwer/cairn/v3/internal/confighub"
	"github.com/mrqwer/cairn/v3/internal/testenv"
)

// TestMain lets the test binary act as a fake native tool (testtool) and
// keeps the running-tool scan from seeing the real processes of the
// machine the tests run on; the tests run in a short temporary directory
// without symlinks (testenv.ShortTempDir).
func TestMain(m *testing.M) {
	testtool.MaybeRun()
	confighub.SetRunningToolsForTest(func([]string) ([]string, error) { return nil, nil })
	testenv.Main(m)
}
