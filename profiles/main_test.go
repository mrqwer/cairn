package profiles_test

import (
	"testing"

	"github.com/mrqwer/cairn/v4/internal/testenv"
)

// TestMain runs the tests in a short temporary directory without symlinks
// (testenv.ShortTempDir), as on Linux.
func TestMain(m *testing.M) { testenv.Main(m) }
