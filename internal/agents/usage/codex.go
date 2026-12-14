package usage

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// codex fills a from codex app-server run on the account: initialize,
// then account/rateLimits/read.
func (f Fetcher) codex(ctx context.Context, t Target, a *Account) {
	a.Email, a.Plan = codexAuthMeta(t.Dir)
	if t.LoggedIn != "" {
		if _, err := os.Lstat(filepath.Join(t.Dir, t.LoggedIn)); err != nil {
			a.State, a.Note = StateLoggedOut, "not logged in — cairn account login "+t.Tool+" "+t.Name
			return
		}
	}
	look := f.LookPath
	if look == nil {
		look = exec.LookPath
	}
	bin, err := look(t.Binary)
	if err != nil {
		a.State, a.Note = StateError, t.Binary+" is not on PATH"
		return
	}
	res, err := codexRateLimits(ctx, bin, f.environ(t))
	if err != nil {
		a.State, a.Note = StateError, err.Error()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			a.Note = t.Binary + " app-server gave no answer in time"
		}
		return
	}
	if rpcAuthError(res.err) {
		a.State, a.Note = StateExpired, loginNote(t)
		return
	}
	if res.err != "" {
		if tokenShaped.MatchString(res.err) {
			res.err = "an error cairn does not show (it looks like it holds a credential)"
		}
		a.State, a.Note = StateError, t.Binary+": "+res.err
		return
	}
	ws, plan, ok := codexWindows(res.result)
	if !ok {
		a.State, a.Note = StateError, t.Binary+" app-server answered nothing cairn can read"
		return
	}
	if plan != "" {
		a.Plan = plan
	}
	a.State, a.Windows = StateOK, ws
}

// environ is the tool's environment on t: the inherited one without the
// account variable, plus t's.
func (f Fetcher) environ(t Target) []string {
	base := f.Environ
	if base == nil {
		base = os.Environ()
	}
	var env []string
	for _, kv := range base {
		if k, _, _ := strings.Cut(kv, "="); t.EnvVar == "" || k != t.EnvVar {
			env = append(env, kv)
		}
	}
	return append(env, t.Env...)
}

type rpcAnswer struct {
	result json.RawMessage
	err    string
}

// rpcAuthError reports whether an app-server error is about the login.
func rpcAuthError(msg string) bool {
	m := strings.ToLower(msg)
	return strings.Contains(m, "auth") || strings.Contains(m, "login") || strings.Contains(m, "token")
}

// maxRPCLine bounds one line of app-server output that is read.
const maxRPCLine = 1 << 20

// codexRateLimits runs bin app-server and asks for the rate limits. The
// process is killed (its group) when done or when ctx ends.
func codexRateLimits(ctx context.Context, bin string, env []string) (rpcAnswer, error) {
	c := exec.Command(bin, "app-server", "--stdio") //nolint:gosec // the tool's own program, from its adapter
	c.Env = env
	// Its own group, killed whole when done; and killed when cairn dies
	// first (a closed popup).
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	in, err := c.StdinPipe()
	if err != nil {
		return rpcAnswer{}, err
	}
	out, err := c.StdoutPipe()
	if err != nil {
		return rpcAnswer{}, err
	}
	if err := c.Start(); err != nil {
		return rpcAnswer{}, fmt.Errorf("cannot run %s app-server", filepath.Base(bin))
	}
	defer func() {
		_ = in.Close()
		_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		_ = c.Wait()
	}()
	lines := make(chan []byte)
	go func() {
		defer close(lines)
		r := bufio.NewReaderSize(out, 64<<10)
		for {
			b, err := r.ReadSlice('\n')
			if errors.Is(err, bufio.ErrBufferFull) {
				// A line past maxRPCLine is dropped, never held whole.
				long := append([]byte(nil), b...)
				for errors.Is(err, bufio.ErrBufferFull) {
					b, err = r.ReadSlice('\n')
					if len(long) <= maxRPCLine {
						long = append(long, b...)
					}
				}
				b = long
			} else {
				b = append([]byte(nil), b...)
			}
			if len(b) > 0 && len(b) <= maxRPCLine {
				select {
				case lines <- b:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	send := func(m any) error {
		b, _ := json.Marshal(m)
		_, err := in.Write(append(b, '\n'))
		return err
	}
	wait := func(id int) (rpcAnswer, error) {
		for {
			select {
			case <-ctx.Done():
				return rpcAnswer{}, ctx.Err()
			case b, ok := <-lines:
				if !ok {
					return rpcAnswer{}, errors.New("app-server ended without an answer")
				}
				var m struct {
					ID     *int            `json:"id"`
					Result json.RawMessage `json:"result"`
					Error  *struct {
						Message string `json:"message"`
					} `json:"error"`
				}
				if json.Unmarshal(b, &m) != nil || m.ID == nil || *m.ID != id {
					continue
				}
				if m.Error != nil {
					return rpcAnswer{err: m.Error.Message}, nil
				}
				return rpcAnswer{result: m.Result}, nil
			}
		}
	}
	if err := send(map[string]any{"id": 1, "method": "initialize", "params": map[string]any{
		"clientInfo": map[string]string{"name": "cairn", "version": "1"}, "capabilities": nil}}); err != nil {
		return rpcAnswer{}, errors.New("app-server took no input")
	}
	if r, err := wait(1); err != nil || r.err != "" {
		if err == nil {
			return r, nil
		}
		return r, err
	}
	if err := send(map[string]any{"method": "initialized"}); err != nil {
		return rpcAnswer{}, errors.New("app-server took no input")
	}
	if err := send(map[string]any{"id": 2, "method": "account/rateLimits/read", "params": nil}); err != nil {
		return rpcAnswer{}, errors.New("app-server took no input")
	}
	return wait(2)
}

type codexSnapWindow struct {
	UsedPercent        *float64 `json:"usedPercent"`
	WindowDurationMins int      `json:"windowDurationMins"`
	ResetsAt           float64  `json:"resetsAt"`
}

type codexSnapshot struct {
	Primary   *codexSnapWindow `json:"primary"`
	Secondary *codexSnapWindow `json:"secondary"`
	PlanType  string           `json:"planType"`
}

// codexWindows reads account/rateLimits/read's result: the "codex" limit
// of rateLimitsByLimitId, else rateLimits.
func codexWindows(result json.RawMessage) ([]Window, string, bool) {
	var r struct {
		RateLimits *codexSnapshot            `json:"rateLimits"`
		ByID       map[string]*codexSnapshot `json:"rateLimitsByLimitId"`
	}
	if json.Unmarshal(result, &r) != nil {
		return nil, "", false
	}
	s := r.ByID["codex"]
	if s == nil {
		s = r.RateLimits
	}
	if s == nil {
		return nil, "", false
	}
	ws := []Window{}
	for _, w := range []*codexSnapWindow{s.Primary, s.Secondary} {
		if w == nil || w.UsedPercent == nil {
			continue
		}
		ws = append(ws, Window{Label: span(w.WindowDurationMins), Percent: *w.UsedPercent, ResetsAt: epoch(w.ResetsAt)})
	}
	return ws, s.PlanType, true
}

// span is a window length: "5h", "7d", "90m".
func span(min int) string {
	switch {
	case min <= 0:
		return "?"
	case min%(24*60) == 0:
		return fmt.Sprintf("%dd", min/(24*60))
	case min%60 == 0:
		return fmt.Sprintf("%dh", min/60)
	}
	return fmt.Sprintf("%dm", min)
}

// codexAuthMeta is the address and plan in the claims of the account's
// id token (auth.json): read in-process, nothing else of the file kept.
func codexAuthMeta(dir string) (email, plan string) {
	b, err := ReadPrivate(filepath.Join(dir, "auth.json"), maxCredentials, true)
	if err != nil {
		return "", ""
	}
	var auth struct {
		Tokens struct {
			IDToken string `json:"id_token"`
		} `json:"tokens"`
	}
	if json.Unmarshal(b, &auth) != nil {
		return "", ""
	}
	parts := strings.Split(auth.Tokens.IDToken, ".")
	if len(parts) != 3 {
		return "", ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return "", ""
	}
	var claims struct {
		Email string `json:"email"`
		Auth  struct {
			Plan string `json:"chatgpt_plan_type"`
		} `json:"https://api.openai.com/auth"`
	}
	if json.NewDecoder(io.LimitReader(strings.NewReader(string(payload)), maxCredentials)).Decode(&claims) != nil {
		return "", ""
	}
	return claims.Email, claims.Auth.Plan
}
