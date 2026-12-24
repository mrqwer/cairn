package hubcli

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/v4/internal/handoff"
	"github.com/mrqwer/cairn/v4/internal/hub/client"
)

// NewHandoffCmd is `handoff`: send, read and answer handoffs as a person (the person token).
func NewHandoffCmd(env Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "handoff",
		Short: "Specs, bugs and verifies to teammates: send, ls, show, reply, accept",
	}
	cmd.AddCommand(newLsCmd(env), newShowCmd(env), newSendCmd(env), newReplyCmd(env),
		newAcceptCmd(env), newCloseCmd(env, "reject", "Reject a handoff sent to you"),
		newCloseCmd(env, "cancel", "Cancel a handoff you sent"), newTakeCmd(env), newDecideCmd(env), newContractCmd(env),
		newDraftsCmd(env), newSendDraftCmd(env), newDropDraftCmd(env), newSkillCmd(env), newWorkCmd(env))
	return cmd
}

func newLsCmd(env Env) *cobra.Command {
	var inbox, all, asJSON bool
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List handoffs you sent or received (--inbox: open ones that need you)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if inbox && all {
				return errors.New("--inbox and --all exclude each other")
			}
			c, t, err := env.Client(false)
			if err != nil {
				return err
			}
			filter := "mine"
			if inbox {
				filter = "inbox"
			} else if all {
				filter = "all"
			}
			vs, err := c.List(cmd.Context(), filter)
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(cmd, vs)
			}
			if len(vs) == 0 {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), "no handoffs")
				return err
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			for _, v := range vs {
				_, _ = fmt.Fprintf(tw, "#%s\t%s\t%s\t%s → %s\t%s\t%s\n", v.ID, v.State, v.Kind, sl(v.From), sl(v.To), waiting(v, t.Member), sl(v.Title))
			}
			return tw.Flush()
		},
	}
	cmd.Flags().BoolVar(&inbox, "inbox", false, "only open handoffs sent to you or waiting on you")
	cmd.Flags().BoolVar(&all, "all", false, "every handoff on the hub")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

// waiting is "waiting on you 2h", "waiting on bob 5m", "agents working" or "-".
func waiting(v client.View, me string) string {
	switch {
	case v.State.Terminal():
		return "-"
	case v.WaitingOn == "":
		return "agents working"
	case v.WaitingOn == me:
		return "waiting on you " + ago(v.WaitingForSeconds)
	}
	return "waiting on " + sl(v.WaitingOn) + " " + ago(v.WaitingForSeconds)
}

func newShowCmd(env Env) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show ID",
		Short: "Show a handoff: spec, contract, points, thread",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, t, err := env.Client(false)
			if err != nil {
				return err
			}
			v, err := c.Get(cmd.Context(), trimID(args[0]))
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(cmd, v)
			}
			return printView(cmd.OutOrStdout(), v, t.Member)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable output")
	return cmd
}

// trimID accepts "#12" as well as "12".
func trimID(s string) string { return strings.TrimPrefix(s, "#") }

func printView(w io.Writer, v client.View, me string) error {
	p := func(format string, a ...any) { _, _ = fmt.Fprintf(w, format, a...) }
	p("#%s %s  [%s, %s]\n", v.ID, sl(v.Title), v.Kind, v.State)
	to := sl(v.To)
	if v.Receiver != "" && v.Receiver != v.To {
		to += " (taken by " + sl(v.Receiver) + ")"
	}
	p("from %s → %s  mode %s", sl(v.From), to, v.Mode)
	if v.Direct {
		p("  direct")
	}
	p("\n")
	var extra []string
	if v.Ref != "" {
		extra = append(extra, "ref "+sl(v.Ref))
	}
	if v.Parent != "" {
		extra = append(extra, "parent #"+sl(v.Parent))
	}
	if v.VerifyBy != "" {
		extra = append(extra, "verify by "+sl(v.VerifyBy))
	}
	if v.Due != nil {
		extra = append(extra, "due "+v.Due.Local().Format("2006-01-02"))
	}
	if len(extra) > 0 {
		p("%s\n", strings.Join(extra, "  "))
	}
	if w := waiting(v, me); w != "-" {
		p("%s\n", w)
	}
	for _, x := range v.Warnings {
		p("warning: %s\n", sl(x))
	}
	rev := v.Revs[len(v.Revs)-1]
	p("\n--- spec (revision %d of %d, by %s) ---\n%s\n", rev.N, len(v.Revs), who(rev.By.Member, rev.By.Agent), strings.TrimRight(safe(rev.Spec, false), "\n"))
	if rev.Contract != "" {
		p("\n--- contract ---\n%s\n", strings.TrimRight(safe(rev.Contract, false), "\n"))
	}
	if len(v.Points) > 0 {
		p("\n--- points ---\n")
		for _, pt := range v.Points {
			call := ""
			if pt.NeedsCall {
				call = ", needs a call"
			}
			p("#%d [%s%s] %s/%s by %s (rev %d): %s\n", pt.ID, pt.Status, call, pt.Kind, pt.Class, who(pt.By.Member, pt.By.Agent), pt.Rev, sl(pt.Text))
			for _, e := range pt.Evidence {
				p("    evidence: %s %s\n", sl(e.Ref), sl(e.Note))
			}
			for i, o := range pt.Options {
				p("    option %d: %s\n", i+1, sl(o))
			}
			if pt.Resolution != "" {
				p("    → %s\n", sl(pt.Resolution))
			}
		}
	}
	if len(v.Agenda) > 0 {
		p("\n--- agenda for a call ---\n")
		for _, pt := range v.Agenda {
			p("#%d %s", pt.ID, sl(pt.Text))
			if len(pt.Options) > 0 {
				p(" (options: %s)", sl(strings.Join(pt.Options, " | ")))
			}
			p("\n")
		}
	}
	if len(v.Conditions) > 0 {
		p("\n--- accepted with conditions (yes, if) ---\n")
		for _, c := range v.Conditions {
			p("- %s\n", sl(c))
		}
	}
	if len(v.Msgs) > 0 {
		p("\n--- thread ---\n")
		for _, m := range v.Msgs {
			line := m.Op
			if m.Point > 0 {
				line += fmt.Sprintf(" #%d", m.Point)
			}
			if m.Op == "revise" {
				line += fmt.Sprintf(" → revision %d", m.Rev)
			} else if m.Text != "" {
				line += ": " + sl(m.Text)
			}
			p("%s  %s  %s\n", m.At.Local().Format("01-02 15:04"), who(m.By.Member, m.By.Agent), line)
		}
	}
	return nil
}

// readArg is the text of a file flag: "" none, "-" stdin, else the file.
func readArg(cmd *cobra.Command, path string) (string, error) {
	if path == "" {
		return "", nil
	}
	var b []byte
	var err error
	if path == "-" {
		b, err = io.ReadAll(io.LimitReader(cmd.InOrStdin(), handoff.MaxSpec+1))
	} else {
		b, err = os.ReadFile(path)
	}
	return string(b), err
}

func newSendCmd(env Env) *cobra.Command {
	var h client.NewHandoff
	var kind, mode, specFile, contractFile, due string
	cmd := &cobra.Command{
		Use:   "send --to MEMBER|ROLE --title T --spec FILE",
		Short: "Send a handoff (spec, bug or verify); body sections: Context, What is needed, Contract, Acceptance criteria, Out of scope",
		Example: `  handoff send --to backend --kind bug --ref SHOP-42 --title "Cart total off by one cent" --spec bug.md
  handoff send --to fay --title "Show rounded total" --spec spec.md --contract api.yaml --verify-by qa --direct`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var err error
			if h.Spec, err = readArg(cmd, specFile); err != nil {
				return err
			}
			if h.Contract, err = readArg(cmd, contractFile); err != nil {
				return err
			}
			if due != "" {
				d, err := time.ParseInLocation("2006-01-02", due, time.Local)
				if err != nil {
					return fmt.Errorf("--due %q: want YYYY-MM-DD", due)
				}
				h.Due = &d
			}
			h.Kind, h.Mode, h.Parent = handoff.Kind(kind), env.Mode(handoff.Mode(mode)), trimID(h.Parent)
			c, _, err := env.Client(false)
			if err != nil {
				return err
			}
			v, err := c.Create(cmd.Context(), h)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "sent #%s to %s (%s)\n", v.ID, sl(v.To), v.State)
			for _, w := range v.Warnings {
				_, _ = fmt.Fprintf(out, "warning: %s\n", sl(w))
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&h.To, "to", "", "member or role (backend, frontend, qa, ...)")
	f.StringVar(&h.Title, "title", "", "one line")
	f.StringVar(&kind, "kind", "spec", "spec, bug or verify")
	f.StringVar(&specFile, "spec", "", "markdown file of the spec (- for stdin)")
	f.StringVar(&contractFile, "contract", "", "contract file: OpenAPI fragment, JSON Schema or text (- for stdin)")
	f.StringVar(&h.Ref, "ref", "", "tracker link, e.g. SHOP-42 or a URL")
	f.StringVar(&h.Parent, "parent", "", "the handoff this one comes from")
	f.StringVar(&h.VerifyBy, "verify-by", "", "member or role that verifies once it completes (a verify handoff is created)")
	f.BoolVar(&h.Direct, "direct", false, "no discussion: the receiver accepts (or opens a point)")
	f.StringVar(&mode, "mode", "", "facts-auto, review or manual (default: the hub.mode setting, else facts-auto)")
	f.IntVar(&h.MaxAgentTurns, "max-agent-turns", 0, "agent turn budget (default 20)")
	f.StringVar(&due, "due", "", "due date YYYY-MM-DD")
	for _, n := range []string{"to", "title", "spec"} {
		_ = cmd.MarkFlagRequired(n)
	}
	return cmd
}

// parseEvidence reads REF or REF=NOTE.
func parseEvidence(vs []string) []handoff.Evidence {
	var out []handoff.Evidence
	for _, v := range vs {
		ref, note, _ := strings.Cut(v, "=")
		out = append(out, handoff.Evidence{Ref: ref, Note: note})
	}
	return out
}

func newReplyCmd(env Env) *cobra.Command {
	var m handoff.Message
	var textFile, contractFile string
	var evidence []string
	cmd := &cobra.Command{
		Use:   "reply ID --op OP",
		Short: "Post to a handoff: open, answer, resolve, revise, note, decide, reopen or call a point",
		Example: `  handoff reply 12 --op open --point-kind question --class fact --text "Is the total in cents?" --evidence api/cart.go:88
  handoff reply 12 --op revise --text-file spec-v2.md`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if textFile != "" {
				if m.Text != "" {
					return errors.New("--text and --text-file exclude each other")
				}
				var err error
				if m.Text, err = readArg(cmd, textFile); err != nil {
					return err
				}
			}
			var err error
			if m.Contract, err = readArg(cmd, contractFile); err != nil {
				return err
			}
			m.Evidence = parseEvidence(evidence)
			if m.Op == "decide" {
				// A decision is on the spec revision read now (the hub refuses an old one).
				c, _, err := env.Client(false)
				if err != nil {
					return err
				}
				v, err := c.Get(cmd.Context(), trimID(args[0]))
				if err != nil {
					return err
				}
				m.Rev = v.Revs[len(v.Revs)-1].N
			}
			return post(cmd, env, args[0], m)
		},
	}
	f := cmd.Flags()
	f.StringVar(&m.Op, "op", "", "open (a point), answer, resolve (your own point), revise (new spec: --text-file), note, decide, reopen or call (to the agenda)")
	f.IntVar(&m.Point, "point", 0, "point number")
	f.StringVar(&m.Text, "text", "", "text")
	f.StringVar(&textFile, "text-file", "", "text from a file (- for stdin); with revise, the new spec")
	f.StringVar(&m.PKind, "point-kind", "", "open: question, objection or proposal")
	f.StringVar(&m.Class, "class", "", "open: fact (checkable in code) or decision (people choose)")
	f.StringSliceVar(&m.Options, "option", nil, "open a decision: an option (repeat)")
	f.StringArrayVar(&evidence, "evidence", nil, "REF[=NOTE]: path[:line] or URL in your repo, never file content (repeat)")
	f.StringVar(&contractFile, "contract", "", "revise: new contract file")
	_ = cmd.MarkFlagRequired("op")
	return cmd
}

func post(cmd *cobra.Command, env Env, id string, m handoff.Message) error {
	c, t, err := env.Client(false)
	if err != nil {
		return err
	}
	v, err := c.Post(cmd.Context(), trimID(id), m)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "#%s %s: %s\n", v.ID, v.State, waiting(v, t.Member))
	return err
}

func newAcceptCmd(env Env) *cobra.Command {
	var cond string
	var rev int
	cmd := &cobra.Command{
		Use:   "accept ID",
		Short: "Accept the final call (--if: \"yes, if\" conditions, carried into the verify handoff)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if rev == 0 {
				c, _, err := env.Client(false)
				if err != nil {
					return err
				}
				v, err := c.Get(cmd.Context(), trimID(args[0]))
				if err != nil {
					return err
				}
				rev = v.Revs[len(v.Revs)-1].N
			}
			err := post(cmd, env, args[0], handoff.Message{Op: "accept", Text: cond, Rev: rev})
			var ae *client.APIError
			if errors.As(err, &ae) && ae.Status == http.StatusConflict && strings.Contains(ae.Msg, "spec changed") {
				return fmt.Errorf("not accepted: the spec changed after revision %d; re-read it: %s handoff show %s (%s)", rev, env.prog(), trimID(args[0]), sl(ae.Msg))
			}
			if err == nil {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "accepted revision %d\n", rev)
			}
			return err
		},
	}
	cmd.Flags().StringVar(&cond, "if", "", "accept with conditions")
	cmd.Flags().IntVar(&rev, "rev", 0, "the spec revision you read (show prints it; default: the current one); a newer one makes the hub refuse")
	return cmd
}

func newTakeCmd(env Env) *cobra.Command {
	return &cobra.Command{
		Use:   "take ID",
		Short: "Take a handoff sent to your role: it becomes yours, and your agent may work on it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return post(cmd, env, args[0], handoff.Message{Op: "claim"})
		},
	}
}

func newCloseCmd(env Env, op, short string) *cobra.Command {
	var text string
	cmd := &cobra.Command{
		Use:   op + " ID",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return post(cmd, env, args[0], handoff.Message{Op: op, Text: text})
		},
	}
	cmd.Flags().StringVar(&text, "text", "", "why")
	return cmd
}

func newDecideCmd(env Env) *cobra.Command {
	return &cobra.Command{
		Use:     "decide ID POINT TEXT",
		Short:   "Decide a decision point (an option number picks that option)",
		Example: `  handoff decide 12 3 2      # point 3: option 2`,
		Args:    cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			pt, err := strconv.Atoi(strings.TrimPrefix(args[1], "#"))
			if err != nil {
				return fmt.Errorf("point %q is not a number", args[1])
			}
			text := args[2]
			c, _, err := env.Client(false)
			if err != nil {
				return err
			}
			v, err := c.Get(cmd.Context(), trimID(args[0]))
			if err != nil {
				return err
			}
			if n, err := strconv.Atoi(text); err == nil {
				for _, p := range v.Points {
					if p.ID == pt && n >= 1 && n <= len(p.Options) {
						text = p.Options[n-1]
					}
				}
			}
			// The decision is made on the revision read now.
			return post(cmd, env, args[0], handoff.Message{Op: "decide", Point: pt, Text: text, Rev: v.Revs[len(v.Revs)-1].N})
		},
	}
}

func newContractCmd(env Env) *cobra.Command {
	var rev int
	var save bool
	cmd := &cobra.Command{
		Use:   "contract ID [DIR]",
		Short: "Print the contract of a handoff (the current revision's), or --save it into the project",
		Example: `  handoff contract 12 > api/contract.yaml
  handoff contract 12 --save          # into the project's handoff.contract_dir (default contracts/)
  handoff contract 12 --save api/     # into api/`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 2 && !save {
				return errors.New("a folder goes with --save: handoff contract ID --save DIR")
			}
			c, _, err := env.Client(false)
			if err != nil {
				return err
			}
			v, err := c.Get(cmd.Context(), trimID(args[0]))
			if err != nil {
				return err
			}
			r := v.Revs[len(v.Revs)-1]
			if rev > 0 {
				if rev > len(v.Revs) {
					return fmt.Errorf("#%s has %s", v.ID, plural(len(v.Revs), "revision"))
				}
				r = v.Revs[rev-1]
			}
			if r.Contract == "" {
				return fmt.Errorf("#%s revision %d has no contract", v.ID, r.N)
			}
			if save {
				dir := ""
				if len(args) == 2 {
					dir = args[1]
				}
				p, err := env.saveContract(dir, v, r)
				if err != nil {
					return err
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "saved the contract of #%s (revision %d) to %s\n", v.ID, r.N, p)
				return err
			}
			text := r.Contract
			if f, ok := cmd.OutOrStdout().(*os.File); ok {
				if fi, err := f.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
					text = safe(text, false) // a terminal: no escape sequences from the hub
				}
			}
			_, err = io.WriteString(cmd.OutOrStdout(), text)
			return err
		},
	}
	cmd.Flags().IntVar(&rev, "rev", 0, "a given revision (default the current one)")
	cmd.Flags().BoolVar(&save, "save", false, "write it to a file in DIR (default the project's handoff.contract_dir) instead of printing it")
	return cmd
}

// saveContract writes r's contract to <dir>/<id>-<title>.<ext> (dir "" = Env.ContractDir) and
// returns the path. The name comes from the id and a cleaned title, never from hub text as is.
func (e Env) saveContract(dir string, v client.View, r handoff.Revision) (string, error) {
	if dir == "" {
		if e.ContractDir == nil {
			dir = "contracts"
		} else {
			d, err := e.ContractDir()
			if err != nil {
				return "", err
			}
			dir = d
		}
	}
	ext := ".txt"
	switch t := strings.TrimSpace(r.Contract); {
	case strings.HasPrefix(t, "{") || strings.HasPrefix(t, "["):
		ext = ".json"
	case strings.HasPrefix(t, "openapi:") || strings.HasPrefix(t, "swagger:") || strings.HasPrefix(t, "asyncapi:") || strings.HasPrefix(t, "---"):
		ext = ".yaml"
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	p := filepath.Join(dir, v.ID+"-"+slug(v.Title)+ext)
	tmp, err := os.CreateTemp(dir, ".contract.tmp*")
	if err != nil {
		return "", err
	}
	_, err = tmp.WriteString(r.Contract)
	if err == nil {
		err = tmp.Chmod(0o644)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), p)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return "", err
	}
	return p, nil
}

// slug is a file-name part from a title: lower-case ASCII letters and digits joined by "-",
// at most 40 characters ("contract" when nothing is left).
func slug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
		default:
			dash = true
		}
		if b.Len() >= 40 {
			break
		}
	}
	if b.Len() == 0 {
		return "contract"
	}
	return b.String()
}
