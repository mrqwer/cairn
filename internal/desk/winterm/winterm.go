// Package winterm runs a program in this terminal through a pseudo console
// (ConPTY), so that another process of the same person can type into it too:
// what tmux does elsewhere. Windows only; Start fails on other systems.
package winterm

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Options say what Start runs.
type Options struct {
	Bin  string
	Args []string
	Env  []string // the whole environment
	Dir  string
	// Stdin and Stdout replace this process's console (tests).
	Stdin  io.Reader
	Stdout io.Writer
}

// maxText bounds one typed message.
const maxText = 256 << 10

// File says how to type into a shared terminal: one <pid>.json per program.
// It is private to the person, as it holds a secret.
type File struct {
	PID     int    `json:"pid"`
	Started string `json:"started"`
	Tool    string `json:"tool"`
	Addr    string `json:"addr"`
	Secret  string `json:"secret"`
}

// typed is text as a terminal pastes it: no control characters, so it cannot
// end the paste early or press a key.
func typed(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return "\x1b[200~" + strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text) + "\x1b[201~"
}

// enterDelay lets the tool take in the paste before Enter.
const enterDelay = 300 * time.Millisecond

// Share lets the readers of dir type into t until stop is called.
func (t *Term) Share(dir, tool string) (stop func(), err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	x := File{PID: t.pid, Started: t.started, Tool: tool, Addr: ln.Addr().String(), Secret: hex.EncodeToString(secret)}
	b, _ := json.Marshal(x)
	file := filepath.Join(dir, fmt.Sprintf("%d.json", t.pid))
	if err := os.WriteFile(file, b, 0o600); err != nil {
		_ = ln.Close()
		return nil, err
	}
	var mu sync.Mutex
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || subtle.ConstantTimeCompare([]byte(r.Header.Get(header)), []byte(x.Secret)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		text, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxText))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if err = t.write([]byte(typed(string(text)))); err == nil {
			time.Sleep(enterDelay)
			err = t.write([]byte("\r"))
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})}
	go func() { _ = srv.Serve(ln) }()
	return func() { _ = srv.Close(); _ = os.Remove(file) }, nil
}

// Files are the shared terminals of dir by file name, ended ones too if they
// left their file behind.
func Files(dir string) map[string]File {
	out := map[string]File{}
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		if filepath.Ext(e.Name()) != ".json" {
			continue
		}
		f := filepath.Join(dir, e.Name())
		b, err := os.ReadFile(f)
		var x File
		if err == nil && json.Unmarshal(b, &x) == nil && x.PID > 0 {
			out[f] = x
		}
	}
	return out
}

const header = "X-Cairn-Term"

// Type types text into the terminal and presses Enter.
func (x File) Type(ctx context.Context, text string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+x.Addr+"/", strings.NewReader(text))
	if err != nil {
		return err
	}
	req.Header.Set(header, x.Secret)
	res, err := (&http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		return err
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return errors.New(res.Status)
	}
	return nil
}
