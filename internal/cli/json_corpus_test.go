package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/mrqwer/cairn/v4/internal/view/viewtest"
)

// TestJSONCorpus runs every --json case of the golden corpus on its
// fixture with the corpus data added (viewtest.Populate, Small): the
// hostile strings in names, titles, notes, transcripts and history, and
// the secrets in a transcript, a history snapshot, tool files and an MCP
// argument. Each output is valid JSON with no secret and no control
// character outside a text member; stderr holds no secret either.
func TestJSONCorpus(t *testing.T) {
	for _, c := range jsonCases() {
		t.Run(c.name, func(t *testing.T) {
			f := jsonFixture(t)
			if c.setup != nil {
				c.setup(t, f)
			}
			// After the setup, so its commands see the fixture they expect.
			viewtest.Populate(t, testDirs(t), viewtest.Small)
			setTTY(t, c.tty)
			cmd := NewRootCmd()
			var o, e bytes.Buffer
			cmd.SetOut(&o)
			cmd.SetErr(&e)
			cmd.SetIn(strings.NewReader(c.stdin))
			cmd.SetArgs(c.args)
			if err := cmd.Execute(); err != nil {
				var ee *ExitError
				if !errors.As(err, &ee) {
					t.Fatalf("cairn %s: %v\nstderr:\n%s", strings.Join(c.args, " "), err, e.String())
				}
			}
			viewtest.CheckJSON(t, "cairn "+strings.Join(c.args, " "), o.Bytes())
			for _, leak := range viewtest.Leaks() {
				if strings.Contains(e.String(), leak) {
					t.Errorf("stderr holds %q:\n%s", leak, e.String())
				}
			}
		})
	}
}
