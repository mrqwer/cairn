package web

import (
	"bytes"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/view/run"
)

// Jobs (spec §6, §8.4): an action confirmed on a preview page runs as the
// runner's one job; GET /jobs/{n} shows its command, its output (redacted
// and sanitised by the runner, capped at 1 MiB) and its exit word, and
// POST /jobs/{n}/cancel interrupts it (SIGINT to its process group: the
// CLI finishes its current step). /events announces each change as
// "event: job" with the job's number, and the page fetches ?frag=job.

// jobRE is a job number as a path segment: no sign, no leading zero.
var jobRE = regexp.MustCompile(`^[1-9][0-9]{0,8}$`)

// jobOfPath is the job of path segment n, when there is one.
func (s *Server) jobOfPath(n string) (*run.Job, bool) {
	if s.d.Runner == nil || !jobRE.MatchString(n) {
		return nil, false
	}
	id, err := strconv.Atoi(n)
	if err != nil {
		return nil, false
	}
	return s.d.Runner.Job(id)
}

type jobView struct {
	ID                  int
	Title, Href         string
	RunsLabel, Command  string
	Lines               []string
	Empty               string
	Running             bool
	Word, Tone          string
	Cancel, CSRF, Label string
}

// jobViewOf is job j as its page shows it.
func (s *Server) jobViewOf(j *run.Job) jobView {
	href := "/jobs/" + strconv.Itoa(j.ID)
	jv := jobView{ID: j.ID, Title: view.WebJobTitle + " " + strconv.Itoa(j.ID), Href: href, RunsLabel: view.WebRunsCommand,
		Command: s.cairnLine(j.Argv), Empty: view.WebJobEmpty, Running: !j.Done}
	for _, l := range j.Lines {
		jv.Lines = append(jv.Lines, line(l))
	}
	switch {
	case !j.Done:
		jv.Word, jv.Tone = view.WebJobRunning, string(view.ToneInfo)
		jv.Cancel, jv.CSRF, jv.Label = href+"/cancel", s.csrf, view.WebJobCancel
	case j.Code == 0:
		jv.Word, jv.Tone = run.ExitWord(j.Code), string(view.ToneOK)
	case answerJob(j.Argv):
		// An answer the CLI refused says why (the prompt changed, ...).
		jv.Word, jv.Tone = view.CLIReason([]byte(strings.Join(j.Lines, "\n")), view.PromptGone), string(view.ToneWarn)
	case j.Code == run.ExitChanged && run.ExpectsRev(j.Argv):
		jv.Word, jv.Tone = view.WebJobChanged, string(view.ToneWarn)
	case j.Code == 3, j.Code == 4, j.Code == 130:
		jv.Word, jv.Tone = run.ExitWord(j.Code), string(view.ToneWarn)
	default:
		jv.Word, jv.Tone = run.ExitWord(j.Code), string(view.ToneCrit)
	}
	return jv
}

// answerJob: argv answers a conversation (agent approve, deny or send).
func answerJob(argv []string) bool {
	return len(argv) > 1 && argv[0] == "agent" && slices.Contains([]string{"approve", "deny", "send"}, argv[1])
}

// jobPage answers GET /jobs/{n}; ?frag=job (or main) is the fragment a
// live swap fetches.
func (s *Server) jobPage(w http.ResponseWriter, r *http.Request) {
	j, ok := s.jobOfPath(r.PathValue("n"))
	if !ok {
		s.notFoundPage(w)
		return
	}
	jv := s.jobViewOf(j)
	md := mainData{W: frameWords, Job: &jv}
	in := s.nowInputs(r.Context())
	md.Now = s.nowOf(&in, true)
	var buf bytes.Buffer
	var err error
	if f := r.URL.Query().Get("frag"); f == "job" || f == "main" {
		err = pageTmpl.ExecuteTemplate(&buf, "main", md)
	} else {
		err = pageTmpl.ExecuteTemplate(&buf, "layout", s.frame("", jv.Title, md))
	}
	if err != nil {
		s.errLog.Printf("job page: %v", err)
		s.errorPage(w, http.StatusInternalServerError, view.WebServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(buf.Bytes())
}

// jobCancel answers POST /jobs/{n}/cancel (the middleware checked
// read-only, Origin, Sec-Fetch-Site and the CSRF field): a running job
// gets SIGINT; an ended one is left as it is. Then 303 to the job.
func (s *Server) jobCancel(w http.ResponseWriter, r *http.Request) {
	j, ok := s.jobOfPath(r.PathValue("n"))
	if !ok {
		s.notFoundPage(w)
		return
	}
	if !j.Done {
		_ = s.d.Runner.CancelJob(j.ID)
	}
	http.Redirect(w, r, "/jobs/"+strconv.Itoa(j.ID), http.StatusSeeOther)
}

// cairnLine is argv as the shell line that does the same: with
// --socket <name> when the server runs its commands on another tmux
// server (the runner passes it as CAIRN_TMUX_SOCKET).
func (s *Server) cairnLine(argv []string) string {
	if s.d.Runner != nil && s.d.Runner.Socket() != "" {
		argv = append([]string{"--socket", s.d.Runner.Socket()}, argv...)
	}
	return ui.SafeText("cairn " + view.QuoteArgv(argv))
}
