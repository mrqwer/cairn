package view

import "github.com/mrqwer/cairn/internal/doctor"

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
		out = append(out, DoctorResult{r.ID, r.Title, r.Status.String(), r.Evidence, r.Fix})
	}
	return out
}
