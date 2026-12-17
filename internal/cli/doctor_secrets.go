package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v3/internal/agents/conv"
	"github.com/mrqwer/cairn/v3/internal/agents/secretscan"
	"github.com/mrqwer/cairn/v3/internal/doctor"
	"github.com/mrqwer/cairn/v3/internal/ui"
)

// secretsConv is one conversation whose transcript holds secrets.
type secretsConv struct {
	ID         string               `json:"id"`
	Name       string               `json:"name"`
	Tool       string               `json:"tool"`
	Account    string               `json:"account"`
	Project    string               `json:"project"`
	Transcript string               `json:"transcript"`
	GitRoot    string               `json:"git_root,omitempty"`
	Findings   []secretscan.Finding `json:"findings"`
	hits       []secretscan.Hit
}

// secretsReport is cairn doctor secrets: the conversations with secrets,
// how many transcripts were scanned, those that could not be read, and
// whether the scan stopped at its deadline.
type secretsReport struct {
	Conversations []secretsConv `json:"conversations"`
	Scanned       int           `json:"scanned"`
	Skipped       []secretsSkip `json:"skipped"`
	Incomplete    bool          `json:"incomplete,omitempty"`
}

type secretsSkip struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// secretsCacheFile is the scan cache (hashes and line numbers only).
func (e *agentsEnv) secretsCacheFile() string {
	return filepath.Join(e.dirs.Cache, "agents", "secrets-scan.json")
}

// scanSecrets scans the transcripts of the conversations f selects
// (archived included), each file once, through the scan cache, until
// deadline (zero: no deadline; checked between lines). A conversation's
// transcripts are its current one and those of the ids the tool gave it
// before (PriorNativeIDs: claude continues a conversation under a new id
// on resume, and the earlier file keeps its history). A conversation is
// listed once per transcript with findings. Findings are not read back
// (secretsConv.hits only): showFindings does that for the ones printed.
func (e *agentsEnv) scanSecrets(f conv.Filter, deadline time.Time) (secretsReport, error) {
	f.Archived = true
	cs, err := e.store.List(f)
	if err != nil {
		return secretsReport{}, err
	}
	cache := secretscan.LoadCache(e.secretsCacheFile())
	rep := secretsReport{Conversations: []secretsConv{}, Skipped: []secretsSkip{}}
	seen := map[string]bool{}
scan:
	for _, c := range cs {
		for _, p := range e.secretsTranscripts(c) {
			if seen[p] {
				continue
			}
			if !deadline.IsZero() && time.Now().After(deadline) {
				rep.Incomplete = true
				break scan
			}
			seen[p] = true
			hits, err := cache.ScanUntil(p, deadline)
			if errors.Is(err, secretscan.ErrUnfinished) {
				rep.Incomplete = true
			} else if err != nil {
				rep.Skipped = append(rep.Skipped, secretsSkip{Path: p, Reason: err.Error()})
				continue
			} else {
				rep.Scanned++
			}
			if len(hits) > 0 {
				rep.Conversations = append(rep.Conversations, secretsConv{
					ID: c.ID, Name: c.Name, Tool: c.Tool, Account: accountOf(c), Project: c.Project,
					Transcript: p, GitRoot: secretscan.GitRoot(p), hits: hits,
				})
			}
			if rep.Incomplete {
				break scan
			}
		}
	}
	cache.Prune(seen, rep.Incomplete || f.Project != "" || !f.Since.IsZero())
	// A cache that cannot be written costs only time on the next scan.
	_ = cache.Save()
	return rep, nil
}

// secretsTranscripts are c's transcript files: the current one, then
// those of its earlier native ids that are still on disk.
func (e *agentsEnv) secretsTranscripts(c conv.Conversation) []string {
	a, ok := e.adapters[c.Tool]
	var ps []string
	if p := c.TranscriptRef; !ok && p != "" {
		ps = append(ps, p)
	}
	if ok {
		if p := e.transcriptPath(c, a); p != "" {
			ps = append(ps, p)
		}
		for _, id := range c.PriorNativeIDs {
			if p := e.transcriptOfID(a, id); p != "" && !slices.Contains(ps, p) {
				ps = append(ps, p)
			}
		}
	}
	return ps
}

// conversations is how many distinct conversations r lists.
func (r secretsReport) conversations() int {
	ids := map[string]bool{}
	for _, c := range r.Conversations {
		ids[c.ID] = true
	}
	return len(ids)
}

// showFindings reads each conversation's hits back, masked.
func (r *secretsReport) showFindings() {
	for i := range r.Conversations {
		c := &r.Conversations[i]
		fs, err := secretscan.Show(c.Transcript, c.hits)
		if err != nil {
			fs = []secretscan.Finding{}
			for _, h := range c.hits {
				fs = append(fs, secretscan.Finding{Line: h.Line, Rule: h.Rule, Masked: "(unreadable now)"})
			}
		}
		c.Findings = fs
	}
}

func newDoctorSecretsCmd() *cobra.Command {
	var project, since string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "secrets",
		Short: "Find API keys and tokens in transcripts, masked (read-only; exit 1 when found)",
		Example: "  cairn doctor secrets\n" +
			"  cairn doctor secrets --project api --since 90d\n" +
			"  cairn doctor secrets --json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			f := conv.Filter{Project: project}
			if since != "" {
				t, err := parseSince(since, time.Now())
				if err != nil {
					return err
				}
				f.Since = t
			}
			e, err := loadAgents()
			if err != nil {
				return err
			}
			rep, err := e.scanSecrets(f, time.Time{})
			if err != nil {
				return err
			}
			rep.showFindings()
			out := cmd.OutOrStdout()
			if asJSON {
				if err := writeJSON(out, rep); err != nil {
					return err
				}
			} else {
				renderSecrets(cmd, rep)
			}
			if len(rep.Conversations) > 0 {
				return &ExitError{Code: 1}
			}
			return nil
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&project, "project", "", "only this project's conversations")
	fl.StringVar(&since, "since", "", "only conversations active since: 90d, 36h or a date 2006-01-02")
	fl.BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

func renderSecrets(cmd *cobra.Command, rep secretsReport) {
	out := cmd.OutOrStdout()
	st, styled := styleFor(out)
	dim := func(s string) string {
		if styled {
			return st.Dim(s)
		}
		return s
	}
	n := 0
	for _, c := range rep.Conversations {
		name := ui.SafeLine(c.Name)
		if name == "" {
			name = "(unnamed)"
		}
		project := ui.SafeLine(c.Project)
		if project == "" {
			project = "-"
		}
		_, _ = fmt.Fprintf(out, "%s %s %s %s\n", ui.Pad(c.ID, 26), ui.Pad(name, 28),
			ui.Pad(ui.SafeLine(c.Tool+"@"+c.Account), 16), project)
		for _, fd := range c.Findings {
			n++
			_, _ = fmt.Fprintf(out, "    line %-6d %-21s %s\n", fd.Line, fd.Rule, ui.SafeLine(fd.Masked))
		}
		_, _ = fmt.Fprintln(out, dim("    "+ui.SafeLine(c.Transcript)))
		if c.GitRoot != "" {
			_, _ = fmt.Fprintf(out, "    inside the git work tree %s: is it committed? %s\n", ui.SafeLine(c.GitRoot),
				ui.SafeLine(quoteArgv([]string{"git", "-C", c.GitRoot, "log", "--oneline", "--", c.Transcript})))
		}
	}
	switch {
	case len(rep.Conversations) == 0:
		_, _ = fmt.Fprintf(out, "no secrets found in %d transcript(s)\n", rep.Scanned)
	default:
		_, _ = fmt.Fprintf(out, "%d conversation(s) hold %d secret(s) (%d transcript(s) scanned)\n", rep.conversations(), n, rep.Scanned)
		_, _ = fmt.Fprintln(out, "fix: revoke each key at its provider and make a new one; cairn never changes transcripts")
	}
	if len(rep.Skipped) > 0 {
		_, _ = fmt.Fprintf(out, "%d skipped:\n", len(rep.Skipped))
		for _, s := range rep.Skipped {
			_, _ = fmt.Fprintf(out, "  %s: %s\n", ui.SafeLine(s.Path), ui.SafeLine(s.Reason))
		}
	}
}

// secretsBudget is how long cairn doctor scans transcripts for its
// summary row; the cache keeps what it read, so the next run goes on.
var secretsBudget = 2 * time.Second

// secretsChecks is one "Secrets in transcripts" check when transcripts
// hold secrets (none otherwise, so a clean home keeps the same list).
func secretsChecks(now time.Time) []doctor.Check {
	e, err := loadAgents()
	if err != nil {
		return nil // the agents rows say why
	}
	rep, err := e.scanSecrets(conv.Filter{}, now.Add(secretsBudget))
	if err != nil || len(rep.Conversations) == 0 {
		return nil
	}
	ev := fmt.Sprintf("%d conversation(s) hold secrets in their transcripts", rep.conversations())
	if rep.Incomplete {
		ev = "at least " + ev + " (scan not finished; it goes on at the next run)"
	}
	r := doctor.Result{Status: doctor.Warn, Evidence: ev, Fix: "cairn doctor secrets"}
	return []doctor.Check{check{"agents.secrets", "Secrets in transcripts", func(context.Context) doctor.Result { return r }}}
}
