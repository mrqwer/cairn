//go:build linux

// Command fakehost plays claude under `cairn-desk run` (TestDeskHostedSession):
// on its terminal a line is a prompt; a turn lasts 300 ms, is written to
// claude's transcript under $HOME/.claude and ends with the Stop hook;
// "perm CMD" asks permission ("1" allows, Esc denies). Hooks are the
// commands of the --settings file, run by sh as claude runs them.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const sid = "e2e-host-1"

func main() {
	hooks := map[string]string{}
	for i, a := range os.Args {
		if a == "--settings" && i+1 < len(os.Args) {
			var s struct {
				Hooks map[string][]struct{ Hooks []struct{ Command string } }
			}
			b, _ := os.ReadFile(os.Args[i+1])
			_ = json.Unmarshal(b, &s)
			for e, g := range s.Hooks {
				hooks[e] = g[0].Hooks[0].Command
			}
		}
	}
	if t, err := unix.IoctlGetTermios(0, unix.TCGETS); err == nil {
		t.Lflag &^= unix.ECHO | unix.ICANON | unix.ISIG
		t.Iflag &^= unix.ICRNL
		t.Cc[unix.VMIN], t.Cc[unix.VTIME] = 1, 0
		_ = unix.IoctlSetTermios(0, unix.TCSETS, t)
	}
	cwd, _ := os.Getwd()
	dir := filepath.Join(os.Getenv("HOME"), ".claude", "projects", strings.Map(func(r rune) rune {
		if r < 128 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, cwd))
	_ = os.MkdirAll(dir, 0o700)
	var mu sync.Mutex
	logLine := func(v map[string]any) {
		mu.Lock()
		defer mu.Unlock()
		v["sessionId"], v["cwd"], v["timestamp"] = sid, cwd, time.Now().UTC().Format(time.RFC3339Nano)
		b, _ := json.Marshal(v)
		f, err := os.OpenFile(filepath.Join(dir, sid+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.Write(append(b, '\n'))
			_ = f.Close()
		}
	}
	say := func(f string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Printf(f+"\r\n", a...)
	}
	hook := func(event string, in map[string]any) {
		if hooks[event] == "" {
			return
		}
		in["session_id"], in["hook_event_name"] = sid, event
		b, _ := json.Marshal(in)
		c := exec.Command("sh", "-c", hooks[event])
		c.Stdin = bytes.NewReader(b)
		_ = c.Run()
	}
	assistant := func(text string) {
		logLine(map[string]any{"type": "assistant", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": text}}}})
	}
	endTurn := func(text string) {
		go func() {
			time.Sleep(300 * time.Millisecond)
			assistant(text)
			say("%s", text)
			hook("Stop", map[string]any{})
		}()
	}
	perm := false
	submit := func(text string) {
		hook("UserPromptSubmit", map[string]any{"prompt": text})
		logLine(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": text}})
		say("got: %q", text)
		if cmd, ok := strings.CutPrefix(text, "perm "); ok {
			in := map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": cmd}}
			hook("PreToolUse", in)
			hook("PermissionRequest", in)
			perm = true
			return
		}
		endTurn("answer to " + text)
	}
	say("fake claude ready")
	hook("SessionStart", map[string]any{})
	var line []byte
	buf := make([]byte, 4096)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			return
		}
		for _, c := range buf[:n] {
			switch {
			case perm && (c == '1' || c == 0x1b):
				perm = false
				if c == '1' {
					hook("PostToolUse", map[string]any{})
					endTurn("ran it")
				} else {
					endTurn("denied")
				}
			case c == '\r' || c == '\n':
				if len(line) > 0 {
					submit(string(line))
				}
				line = nil
			default:
				line = append(line, c)
			}
		}
	}
}
