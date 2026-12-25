package desk

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"
)

func TestTakeOver(t *testing.T) {
	ts := newServer(t)
	ts.fake("claude")
	home := t.TempDir()
	ts.hist.home = home
	p := ts.addProject()
	acct := filepath.Join(home, ".claude")
	for _, id := range []string{"c-1", "c-2"} {
		writeLines(t, filepath.Join(acct, "projects", claudeDirName(p.Path), id+".jsonl"), claudeLine(id, p.Path, "hi"))
	}

	// "claude" in the args: what the unix check looks for.
	cmd := exec.Command(os.Args[0], "claude")
	cmd.Env = append(os.Environ(), "DESK_FAKE=deaf")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-exited })
	pid := cmd.Process.Pid
	if !startedHere(pid) || startedHere(os.Getpid()) {
		t.Errorf("startedHere: child %v, self %v", startedHere(pid), startedHere(os.Getpid()))
	}

	say := func(id, kind, status, started string) {
		writeLines(t, filepath.Join(acct, "sessions", "1.json"),
			map[string]any{"pid": pid, "sessionId": id, "kind": kind, "status": status, "procStart": started})
	}
	started := processStart(t, pid)
	base := "/api/projects/" + p.ID
	resume := map[string]string{"tool": "claude", "resume": "c-1"}
	take := map[string]string{"tool": "claude", "id": "c-1"}

	// The desk's own process is not "elsewhere".
	say("c-1", "interactive", "idle", started)
	if o := openElsewhere("claude", acct); len(o) != 0 {
		t.Errorf("own process listed: %+v", o)
	}
	old := startedHere
	startedHere = func(int) bool { return false }
	t.Cleanup(func() { startedHere = old })

	var o openNow
	ts.must(200, "GET", base+"/open?tool=claude&id=c-1", nil, &o)
	if o.Where != "terminal" || o.State != "idle" {
		t.Errorf("open = %+v", o)
	}
	ts.must(409, "POST", base+"/sessions", resume, nil)

	// A conversation running here and then opened in a terminal: no sending.
	var si sessionInfo
	ts.must(201, "POST", base+"/sessions", map[string]string{"tool": "claude", "resume": "c-2"}, &si)
	say("c-2", "interactive", "idle", started)
	ts.must(409, "POST", "/api/sessions/"+si.Key+"/send", map[string]string{"prompt": "x"}, nil)

	alive := func(when string) {
		t.Helper()
		select {
		case <-exited:
			t.Fatalf("%s: the process was ended", when)
		case <-time.After(100 * time.Millisecond):
		}
	}
	for _, c := range [][2]string{{"interactive", "busy"}, {"interactive", "waiting"}, {"interactive", ""}, {"bg", "idle"}} {
		say("c-1", c[0], c[1], started)
		ts.must(409, "POST", base+"/takeover", take, nil)
		alive(c[0] + " " + c[1])
	}
	if runtime.GOOS == "windows" {
		say("c-1", "interactive", "idle", "") // start time unknown: not surely claude
		ts.must(500, "POST", base+"/takeover", take, nil)
		alive("no start time")
	}
	ts.must(404, "POST", base+"/takeover", map[string]string{"tool": "claude", "id": "nope"}, nil)

	say("c-1", "interactive", "idle", started)
	ts.must(204, "POST", base+"/takeover", take, nil)
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("the process still runs")
	}
	ts.must(204, "POST", base+"/takeover", take, nil) // closed already
	ts.must(201, "POST", base+"/sessions", resume, nil)
}

// processStart is pid's start as claude writes it; "" where it is not checked.
func processStart(t *testing.T, pid int) string {
	t.Helper()
	if runtime.GOOS != "windows" {
		return ""
	}
	b, err := exec.Command("powershell", "-NoProfile", "-Command", "(Get-Process -Id "+strconv.Itoa(pid)+").StartTime.ToFileTimeUtc()").Output()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for n < len(b) && b[n] >= '0' && b[n] <= '9' {
		n++
	}
	return string(b[:n])
}
