package view

import (
	"github.com/mrqwer/cairn/v3/internal/agents/index"
	"github.com/mrqwer/cairn/v3/internal/plan"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// HostPlanJSON is the output of host plan --json: the sleep settings, the
// actions on your account, root's actions as previewed from your account
// (root computes the exact plan at apply time), the reasons hibernation
// would be refused, and whether root's saved copy of the host settings is
// out of date.
type HostPlanJSON struct {
	Sleep    []SettingJSON    `json:"sleep"`
	Actions  []HostActionJSON `json:"actions"`
	Root     []HostActionJSON `json:"root"`
	Blockers []string         `json:"blockers"`
	Stale    bool             `json:"stale"`
}

// HostActionJSON is one host action with its policy (sleep, gpu, disk,
// backup, wip; empty for a daemon-reload). Content is the file body cairn would
// write, redacted; Pending is false for an action already in place.
type HostActionJSON struct {
	Kind      string `json:"kind"`
	Policy    string `json:"policy"`
	Path      string `json:"path"`
	Unit      string `json:"unit"`
	Key       string `json:"key"`
	Value     string `json:"value"`
	Content   string `json:"content"`
	Reason    string `json:"reason"`
	NeedsRoot bool   `json:"needs_root"`
	Pending   bool   `json:"pending"`
}

// HostActions is acts for --json ([] when none). Paths, units, keys and
// kinds are one-line; values, reasons and file bodies are redacted too.
func HostActions(acts []plan.Action) []HostActionJSON {
	out := []HostActionJSON{}
	for _, a := range acts {
		out = append(out, HostActionJSON{
			Kind: ui.SafeLine(string(a.Kind)), Policy: ui.SafeLine(a.Policy), Path: ui.SafeLine(a.Path), Unit: ui.SafeLine(a.Unit), Key: ui.SafeLine(a.Key), Value: Safe(a.Value),
			Content: index.Redact(ui.SafeText(string(a.Content))), Reason: Safe(a.Reason),
			NeedsRoot: a.NeedsRoot, Pending: a.State != plan.Unchanged,
		})
	}
	return out
}
