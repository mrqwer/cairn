package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mrqwer/cairn/internal/agents/task"
	"github.com/mrqwer/cairn/internal/knowledge"
	"github.com/mrqwer/cairn/internal/ui"
	"github.com/mrqwer/cairn/internal/view"
)

// safeError prints its message through ui.SafeLine (errors echo user input:
// titles, refs, file names) and keeps the wrapped error for errors.Is.
type safeError struct{ err error }

func (e safeError) Error() string { return ui.SafeLine(e.err.Error()) }
func (e safeError) Unwrap() error { return e.err }

func safeErr(err error) error {
	if err == nil {
		return nil
	}
	var ee *ExitError
	if errors.As(err, &ee) {
		return err
	}
	return safeError{err}
}

// knowledgeWriteJSON is the --json result of the write verbs.
type knowledgeWriteJSON struct {
	Verb      string   `json:"verb"`
	Ref       string   `json:"ref"`
	Changed   bool     `json:"changed"`
	Messages  []string `json:"messages"`
	Checks    []string `json:"checks,omitempty"`
	KeptCopy  string   `json:"kept_copy,omitempty"`
	Undoable  bool     `json:"undoable"`
	EventKind string   `json:"event_kind,omitempty"`
}

var unsafeNameRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// editCopyPath picks a fresh private file below dir for name, creating dir
// (0700) and the file (0600, exclusive) so an earlier kept copy is never
// overwritten.
func editCopyPath(dir, name string, content []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", err
	}
	name = strings.Trim(unsafeNameRe.ReplaceAllString(name, "_"), "._")
	if name == "" {
		name = "note"
	}
	if len(name) > 80 {
		name = name[:80]
	}
	for n := 1; n < 1000; n++ {
		p := filepath.Join(dir, name+".md")
		if n > 1 {
			p = filepath.Join(dir, fmt.Sprintf("%s-%d.md", name, n))
		}
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, werr := f.Write(content)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			_ = os.Remove(p)
			return "", werr
		}
		return p, nil
	}
	return "", errors.New("no free file name in " + dir)
}

// withKept adds the kept-copy hint to err.
func withKept(err error, kept string) error {
	if err == nil || kept == "" {
		return safeErr(err)
	}
	return safeError{fmt.Errorf("%w\nyour edit is kept at %s", err, kept)}
}

// editorFailed is the error of an editor that failed or was interrupted: the
// copy is kept and named only when the editor changed it.
func editorFailed(err error, kept string, orig []byte) error {
	if cur, rerr := readCopy(kept); rerr == nil && bytes.Equal(cur, orig) {
		_ = os.Remove(kept)
		return safeErr(err)
	}
	return withKept(err, kept)
}

// interrupted reports an interrupt after the editor: the message goes to
// stderr, the exit code is the interrupt code.
func interrupted(cmd *cobra.Command, kept, what string) error {
	msg := "interrupted; " + what
	if kept != "" {
		msg += "\nyour edit is kept at " + kept
	}
	_, _ = fmt.Fprintln(cmd.ErrOrStderr(), ui.SafeText(msg))
	return &ExitError{Code: exitInterrupted}
}

// readCopy reads an edited copy, at most maxRecordBytes.
func readCopy(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	s, err := readLimited(f)
	return []byte(s), err
}

// commitKnowledge prepares and applies c. expect, when set, is what the
// caller read earlier: a note that differs by now is refused. A no-op says
// "nothing to change" and exits 0. kept is the editor copy: removed on
// success or no-op, named in the error otherwise.
func commitKnowledge(cmd *cobra.Command, e *knowledgeEnv, c knowledge.Change, expect []byte, kept string, asJSON bool, extra []string) error {
	out := cmd.OutOrStdout()
	ed, err := e.Store.Prepare(cmd.Context(), c)
	if err != nil {
		return withKept(err, kept)
	}
	if expect != nil && !bytes.Equal(ed.Before, expect) {
		return withKept(fmt.Errorf("%s: %w while the editor was open; nothing written", ed.Ref, knowledge.ErrChanged), kept)
	}
	res := knowledgeWriteJSON{Verb: c.Verb, Ref: ed.Ref, Messages: append([]string{}, ed.Messages...), Checks: extra}
	_, err = e.Store.Apply(cmd.Context(), ed, e.hist)
	switch {
	case errors.Is(err, knowledge.ErrUnchanged):
		if kept != "" {
			_ = os.Remove(kept)
		}
		if asJSON {
			return writeJSON(out, res)
		}
		for _, m := range ed.Messages {
			_, _ = fmt.Fprintln(out, ui.SafeLine(m))
		}
		_, _ = fmt.Fprintf(out, "nothing to change: %s\n", ui.SafeLine(ed.Ref))
		return nil
	case err != nil:
		return withKept(err, kept)
	}
	if kept != "" {
		_ = os.Remove(kept)
	}
	res.Changed, res.Undoable, res.EventKind = true, true, "knowledge."+c.Verb
	if asJSON {
		return writeJSON(out, res)
	}
	for _, m := range ed.Messages {
		_, _ = fmt.Fprintln(out, ui.SafeLine(m))
	}
	switch c.Verb {
	case knowledge.VerbRm:
		_, _ = fmt.Fprintf(out, "removed: %s (cairn undo restores it)\n", ui.SafeLine(ed.Ref))
	case knowledge.VerbConfirm:
		_, _ = fmt.Fprintf(out, "confirmed: %s (cairn undo reverts it)\n", ui.SafeLine(ed.Ref))
	default:
		_, _ = fmt.Fprintf(out, "saved: %s\n", ui.SafeLine(ed.Ref))
	}
	return nil
}

func parseAnchors(specs []string) ([]knowledge.Anchor, error) {
	var as []knowledge.Anchor
	for _, s := range specs {
		a, err := knowledge.ParseAnchor(s)
		if err != nil {
			return nil, err
		}
		as = append(as, a)
	}
	return as, nil
}

// confirmKnowledge asks before a destructive verb unless yes; a stdin that
// is not a terminal refuses instead of waiting for an answer.
func confirmKnowledge(cmd *cobra.Command, yes, asJSON bool, what string) (bool, error) {
	if yes {
		return true, nil
	}
	if !interactive(cmd.InOrStdin()) {
		return false, fmt.Errorf("%s needs confirmation: re-run with --yes", what)
	}
	w := cmd.OutOrStdout()
	if asJSON {
		w = cmd.ErrOrStderr()
	}
	return ask(ctxOf(cmd), cmd.InOrStdin(), w, what+"?")
}

func addTemplate(title string) string { return "# " + ui.SafeLine(title) + "\n\n" }

func newKnowledgeAddCmd() *cobra.Command {
	var typ, project, task_, path, textFile string
	var tags, anchors, convs []string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "add <title>",
		Short: "Write a note (editor on a template, or --text-file)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			title := strings.TrimSpace(args[0])
			if title == "" {
				return errors.New("a note needs a title")
			}
			as, err := parseAnchors(anchors)
			if err != nil {
				return safeErr(err)
			}
			e, err := loadKnowledge()
			if err != nil {
				return safeErr(err)
			}
			if project == "" {
				if cwd, err := os.Getwd(); err == nil {
					if p, ok := knowledge.ProjectOfDir(view.KnowledgeProjects(e.WS, wsRoot), cwd); ok {
						project = p.ID
					}
				}
			}
			var body, kept string
			switch {
			case cmd.Flags().Changed("text-file"):
				r := cmd.InOrStdin()
				if textFile != "-" {
					f, err := os.Open(textFile)
					if err != nil {
						return safeErr(err)
					}
					defer func() { _ = f.Close() }()
					r = f
				}
				if body, err = readLimited(r); err != nil {
					return safeErr(err)
				}
			default:
				// Refuse a bad --type, --path or --project before the user writes.
				if _, err := e.Store.Prepare(cmd.Context(), knowledge.Change{
					Verb: knowledge.VerbAdd, Title: title, Type: typ, Project: project, Task: task_, Path: path,
					Body: "x\n", Tags: tags, Conversations: convs,
				}); err != nil {
					return safeErr(err)
				}
				tpl := addTemplate(title)
				if kept, err = editCopyPath(e.Store.EditDir, "add-"+title, []byte(tpl)); err != nil {
					return safeErr(err)
				}
				argv := append(editorArgv(), kept)
				if err := runEditor(argv); err != nil {
					return editorFailed(fmt.Errorf("editor %s: %w; nothing saved", argv[0], err), kept, []byte(tpl))
				}
				if cmd.Context().Err() != nil {
					return interrupted(cmd, kept, "nothing saved")
				}
				b, err := readCopy(kept)
				if err != nil {
					return withKept(err, kept)
				}
				body = string(b)
				if strings.TrimSpace(body) == "" || strings.TrimSpace(body) == strings.TrimSpace(tpl) {
					_ = os.Remove(kept)
					return errors.New("empty note: nothing saved")
				}
			}
			if strings.TrimSpace(body) == "" {
				return errors.New("empty note: nothing saved")
			}
			cfg, _, err := loadConfig()
			if err != nil {
				return withKept(err, kept)
			}
			var failed []string
			for _, c := range task.Gate(body, cfg.Tasks.GateBanned...) {
				if !c.OK {
					failed = append(failed, c.Text)
				}
			}
			advice := cmd.OutOrStdout()
			if asJSON {
				advice = cmd.ErrOrStderr()
			}
			if len(failed) > 0 && typ == knowledge.TypeRecord {
				for _, f := range failed {
					_, _ = fmt.Fprintf(advice, "  fail  %s\n", ui.SafeLine(f))
				}
				return withKept(errors.New("a record note must pass the quality gate; nothing saved"), kept)
			}
			err = commitKnowledge(cmd, e, knowledge.Change{
				Verb: knowledge.VerbAdd, Title: title, Type: typ, Project: project, Task: task_, Path: path,
				Body: body, Tags: tags, Conversations: convs, Anchors: as,
			}, nil, kept, asJSON, failed)
			if err == nil {
				for _, f := range failed {
					_, _ = fmt.Fprintf(advice, "  fail  %s\n", ui.SafeLine(f))
				}
				if len(failed) > 0 {
					_, _ = fmt.Fprintln(advice, "advice only: saved anyway (the gate is enforced for --type record)")
				}
			}
			return err
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&typ, "type", "", "decision, runbook, how-to, record, incident or note (default note)")
	fl.StringVar(&project, "project", "", "project (default: the one containing the current directory)")
	fl.StringArrayVar(&tags, "tag", nil, "tag (repeatable)")
	fl.StringArrayVar(&anchors, "anchor", nil, "anchor project:path[#Lstart-end] (repeatable)")
	fl.StringVar(&task_, "task", "", "task id")
	fl.StringArrayVar(&convs, "conversation", nil, "conversation id (repeatable)")
	fl.StringVar(&path, "path", "", "path below the knowledge root (default <project or notes>/<slug>.md)")
	fl.StringVar(&textFile, "text-file", "", "take the body from FILE (- is standard input) instead of the editor")
	fl.BoolVar(&asJSON, "json", false, "machine-readable result")
	return cmd
}

func newKnowledgeEditCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "edit <note>",
		Short: "Edit a note in $VISUAL/$EDITOR on a private copy",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadKnowledge()
			if err != nil {
				return safeErr(err)
			}
			raw, n, err := e.Store.Raw(cmd.Context(), args[0])
			if err != nil {
				return safeErr(err)
			}
			name := n.Ref
			if n.ID != nil {
				name = *n.ID
			}
			// The lock is not held while the editor runs; Apply compares the
			// note with what was read here.
			kept, err := editCopyPath(e.Store.EditDir, name, raw)
			if err != nil {
				return safeErr(err)
			}
			argv := append(editorArgv(), kept)
			if err := runEditor(argv); err != nil {
				return editorFailed(fmt.Errorf("editor %s: %w; the note is unchanged", argv[0], err), kept, raw)
			}
			if cmd.Context().Err() != nil {
				return interrupted(cmd, kept, "the note is unchanged")
			}
			edited, err := readCopy(kept)
			if err != nil {
				return withKept(err, kept)
			}
			if len(bytes.TrimSpace(edited)) == 0 && len(bytes.TrimSpace(raw)) > 0 {
				return withKept(errors.New("the editor left an empty file; the note is unchanged"), kept)
			}
			if bytes.Equal(edited, raw) {
				_ = os.Remove(kept)
				if asJSON {
					return writeJSON(cmd.OutOrStdout(), knowledgeWriteJSON{Verb: knowledge.VerbEdit, Ref: n.Ref, Messages: []string{}})
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "nothing to change: %s\n", ui.SafeLine(n.Ref))
				return nil
			}
			return commitKnowledge(cmd, e, knowledge.Change{Verb: knowledge.VerbEdit, Ref: n.Ref, Edited: edited}, raw, kept, asJSON, nil)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable result")
	return cmd
}

func newKnowledgeSimpleCmd(verb, short string) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   verb + " <note>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadKnowledge()
			if err != nil {
				return safeErr(err)
			}
			return commitKnowledge(cmd, e, knowledge.Change{Verb: verb, Ref: args[0]}, nil, "", asJSON, nil)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable result")
	return cmd
}

func newKnowledgeRmCmd() *cobra.Command {
	var yes, asJSON bool
	cmd := &cobra.Command{
		Use:   "rm <note>",
		Short: "Delete a note (cairn undo restores it)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadKnowledge()
			if err != nil {
				return safeErr(err)
			}
			raw, n, err := e.Store.Raw(cmd.Context(), args[0])
			if err != nil {
				return safeErr(err)
			}
			ok, err := confirmKnowledge(cmd, yes, asJSON, "remove "+ui.SafeLine(n.Ref))
			if err != nil {
				return safeErr(err)
			}
			if !ok {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "nothing removed")
				return nil
			}
			return commitKnowledge(cmd, e, knowledge.Change{Verb: knowledge.VerbRm, Ref: n.Ref}, raw, "", asJSON, nil)
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable result")
	return cmd
}

func newKnowledgeAdoptCmd() *cobra.Command {
	var yes, asJSON bool
	var anchors []string
	var project string
	cmd := &cobra.Command{
		Use:   "adopt <note>",
		Short: "Make a foreign note managed (adds cairn: 1, an id and the given keys)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			as, err := parseAnchors(anchors)
			if err != nil {
				return safeErr(err)
			}
			e, err := loadKnowledge()
			if err != nil {
				return safeErr(err)
			}
			raw, n, err := e.Store.Raw(cmd.Context(), args[0])
			if err != nil {
				return safeErr(err)
			}
			ok, err := confirmKnowledge(cmd, yes, asJSON, "adopt "+ui.SafeLine(n.Ref)+" (rewrites its frontmatter)")
			if err != nil {
				return safeErr(err)
			}
			if !ok {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "nothing changed")
				return nil
			}
			return commitKnowledge(cmd, e, knowledge.Change{Verb: knowledge.VerbAdopt, Ref: n.Ref, Anchors: as, Project: project}, raw, "", asJSON, nil)
		},
	}
	fl := cmd.Flags()
	fl.StringArrayVar(&anchors, "anchor", nil, "anchor project:path[#Lstart-end] (repeatable)")
	fl.StringVar(&project, "project", "", "project of the note")
	fl.BoolVar(&yes, "yes", false, "do not ask for confirmation")
	fl.BoolVar(&asJSON, "json", false, "machine-readable result")
	return cmd
}

func newKnowledgeConfirmCmd() *cobra.Command {
	var anchors []string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "confirm <note>",
		Short: "Say a note is still true: re-base its stale anchors to the current code",
		Long: "Re-bases the stale anchors of a managed note (or only the --anchor ones) to the\n" +
			"current HEAD. A moved anchor takes its new path, a deleted one is removed, an\n" +
			"anchor without a baseline gets one. cairn undo reverts it.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			e, err := loadKnowledge()
			if err != nil {
				return safeErr(err)
			}
			return commitKnowledge(cmd, e, knowledge.Change{Verb: knowledge.VerbConfirm, Ref: args[0], Targets: anchors}, nil, "", asJSON, nil)
		},
	}
	cmd.Flags().StringArrayVar(&anchors, "anchor", nil, "only this anchor target (repeatable); default every stale anchor")
	cmd.Flags().BoolVar(&asJSON, "json", false, "machine-readable result")
	return cmd
}

// addKnowledgeWriteCmds registers the write verbs.
func addKnowledgeWriteCmds(parent *cobra.Command) {
	parent.AddCommand(
		newKnowledgeAddCmd(),
		newKnowledgeEditCmd(),
		newKnowledgeSimpleCmd(knowledge.VerbArchive, "Hide a managed note from find and ls"),
		newKnowledgeSimpleCmd(knowledge.VerbUnarchive, "Show an archived managed note again"),
		newKnowledgeRmCmd(),
		newKnowledgeAdoptCmd(),
		newKnowledgeConfirmCmd(),
	)
}
