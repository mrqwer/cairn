package view

import (
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// DoctorResult is one check in doctor --json.
type DoctorResult struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Status   string `json:"status"`
	Evidence string `json:"evidence"`
	Fix      string `json:"fix"`
}

// DoctorJSON is rs for --json ([] when none), with the CLI's status words.
func DoctorJSON(rs []doctor.Result) []DoctorResult {
	out := make([]DoctorResult, 0, len(rs))
	for _, r := range rs {
		// A check's text may hold a file name or a tool's output: one
		// line with no control character, as the screens show it.
		out = append(out, DoctorResult{r.ID, ui.SafeLine(r.Title), r.Status.String(), ui.SafeLine(r.Evidence), ui.SafeLine(r.Fix)})
	}
	return out
}
