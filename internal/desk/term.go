package desk

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mrqwer/cairn/v4/internal/desk/winterm"
)

// TermOptions configure RunTerm.
type TermOptions struct {
	State  string
	Home   string
	Getenv func(string) string
	// Tool is claude or codex; Binary overrides it (default: on PATH).
	Tool, Binary string
	// Account is an account's name or folder; "": the one holding the
	// conversation Args resume, else the default.
	Account string
	Dir     string
	Args    []string
	// Stdin and Stdout replace this process's console (tests).
	Stdin  io.Reader
	Stdout io.Writer
	Log    io.Writer
}

// termDir holds the terminals the desk can type into.
func termDir(state string) string { return filepath.Join(state, "term") }

// RunTerm runs the tool in this terminal through a pseudo console, so the desk
// can type into it too. It returns the tool's exit code.
func RunTerm(o TermOptions) (int, error) {
	if _, ok := toolHomes[o.Tool]; !ok {
		return 0, fmt.Errorf("unknown tool %q (claude or codex)", o.Tool)
	}
	st, err := openStore(o.State)
	if err != nil {
		return 0, err
	}
	s := &Server{o: Options{State: o.State, Home: o.Home, Getenv: o.Getenv}, store: st, hist: &history{home: o.Home}}
	acct, name, err := s.namedAccount(o.Tool, o.Account, resumeArg(o.Args), o.Dir)
	if err != nil {
		return 0, err
	}
	bin := o.Binary
	if bin == "" {
		if bin, err = exec.LookPath(o.Tool); err != nil {
			return 0, err
		}
	}
	set, unset := s.accountEnv(o.Tool, acct)
	if name != "" {
		_, _ = fmt.Fprintf(o.Log, "cairn-desk: %s, account %s (%s)\n", o.Tool, name, acct)
	}
	t, err := winterm.Start(winterm.Options{Bin: bin, Args: o.Args, Env: childEnv(set, unset), Dir: o.Dir, Stdin: o.Stdin, Stdout: o.Stdout})
	if err != nil {
		return 0, err
	}
	for f, x := range winterm.Files(termDir(o.State)) {
		if !processLive(x.PID, x.Started) {
			_ = os.Remove(f)
		}
	}
	unshare, err := t.Share(termDir(o.State), o.Tool)
	if err != nil {
		_, _ = fmt.Fprintln(o.Log, "cairn-desk: the desk cannot type here:", err)
	} else {
		defer unshare()
	}
	return t.Wait()
}

// namedAccount is resolveAccount that also takes an account's name.
func (s *Server) namedAccount(tool, account, resume, dir string) (folder, name string, err error) {
	as := s.accounts(tool)
	if account != "" {
		i := slices.IndexFunc(as, func(a accountInfo) bool { return strings.EqualFold(a.Name, account) })
		if i < 0 {
			i = slices.IndexFunc(as, func(a accountInfo) bool { return samePath(a.Dir, account) })
		}
		if i < 0 {
			var names []string
			for _, a := range as {
				names = append(names, a.Name)
			}
			return "", "", fmt.Errorf("no %s account %q (there are: %s); add it in Settings", tool, account, strings.Join(names, ", "))
		}
		account = as[i].Dir
	}
	folder, err = s.resolveAccount(tool, account, resume, dir)
	if i := slices.IndexFunc(as, func(a accountInfo) bool { return samePath(a.Dir, folder) }); i >= 0 {
		name = as[i].Name
	}
	return folder, name, err
}

// resumeArg is the conversation id in the tool's arguments, or "".
func resumeArg(args []string) string {
	for i, a := range args {
		if v, ok := strings.CutPrefix(a, "--resume="); ok {
			return v
		}
		if (a == "--resume" || a == "-r" || a == "resume") && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			return args[i+1]
		}
	}
	return ""
}

func childEnv(set, unset []string) []string {
	drop := slices.Clone(unset)
	for _, kv := range set {
		k, _, _ := strings.Cut(kv, "=")
		drop = append(drop, k)
	}
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return slices.ContainsFunc(drop, func(d string) bool { return strings.EqualFold(k, d) })
	})
	return append(env, set...)
}

// termOf is the RunTerm terminal the claude process pid runs in.
func termOf(state string, pid int) (winterm.File, bool) {
	for _, x := range winterm.Files(termDir(state)) {
		if (x.PID == pid || descends(pid, x.PID)) && processLive(x.PID, x.Started) {
			return x, true
		}
	}
	return winterm.File{}, false
}

// elsewhere is openElsewhere for one conversation, with whether the desk can
// type into it.
func (s *Server) elsewhere(tool, account, id string) openIn {
	o := openElsewhere(tool, account)[id]
	if o.Where == "terminal" {
		_, o.Reply = termOf(s.o.State, o.pid)
	}
	return o
}

// typePrompt types a message into the terminal that has the conversation open.
// Only an idle one: in a permission prompt, Enter would be an answer.
func (s *Server) typePrompt(w http.ResponseWriter, r *http.Request) {
	p, ok := s.projectOr404(w, r)
	if !ok {
		return
	}
	var in struct {
		Tool    string `json:"tool"`
		ID      string `json:"id"`
		Account string `json:"account"`
		Prompt  string `json:"prompt"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	dir, err := s.resolveAccount(in.Tool, in.Account, in.ID, p.Path)
	if err == nil && (strings.TrimSpace(in.Prompt) == "" || len(in.Prompt) > maxPrompt) {
		err = fmt.Errorf("prompt must be 1..%d bytes", maxPrompt)
	}
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	path := findConversation(in.Tool, dir, in.ID, p.Path)
	if path == "" {
		fail(w, http.StatusNotFound, errors.New("no such conversation in this project"))
		return
	}
	o := openElsewhere(in.Tool, dir)[in.ID]
	x, ok := termOf(s.o.State, o.pid)
	if o.Where != "terminal" || !ok {
		fail(w, http.StatusConflict, errors.New("it is not open in a terminal started with cairn-desk run"))
		return
	}
	if o.State != "idle" {
		fail(w, http.StatusConflict, errors.New("claude is busy in the terminal; send when it is idle"))
		return
	}
	mark := sentMark{Sum: textSum(in.Prompt)}
	if fi, err := os.Stat(path); err == nil {
		mark.After = fi.Size()
	}
	if err := x.Type(r.Context(), in.Prompt); err != nil {
		fail(w, http.StatusBadGateway, fmt.Errorf("type into the terminal: %w", err))
		return
	}
	writeJSON(w, http.StatusOK, mark)
}
