package run

import (
	"fmt"
	"strings"

	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/view"
)

// OutputTruncated is the line that replaces job output past MaxOutput.
const OutputTruncated = "output truncated"

// ExitWord is an exit code as the UI shows it.
func ExitWord(code int) string {
	switch code {
	case 0:
		return "done"
	case 1:
		return "failed"
	case 3:
		return "differences found"
	case 4:
		return "partly done"
	case 130:
		return "interrupted"
	}
	return fmt.Sprintf("exit %d", code)
}

// ExitLine is the command log's last line of a job: "exit 0: done".
func ExitLine(code int) string { return fmt.Sprintf("exit %d: %s", code, ExitWord(code)) }

// ExitChanged is the exit code of a command run with --expect-rev whose
// item changed elsewhere since the UI showed it (spec §5); ChangedLine is
// its last line in the command log.
const ExitChanged = 3

// ChangedLine is the command log's last line of a job that found its item
// changed elsewhere.
var ChangedLine = fmt.Sprintf("exit %d: changed elsewhere", ExitChanged)

// ExpectsRev reports an argv that passes --expect-rev (before a "--").
func ExpectsRev(argv []string) bool {
	for _, a := range argv {
		if a == "--" {
			return false
		}
		if strings.HasPrefix(a, "--expect-rev=") || a == "--expect-rev" {
			return true
		}
	}
	return false
}

// CommandLine is the command log's first line of a job: "$ cairn …".
func CommandLine(argv []string) string { return "$ " + command(argv) }

func command(argv []string) string { return ui.SafeLine("cairn " + view.QuoteArgv(argv)) }
