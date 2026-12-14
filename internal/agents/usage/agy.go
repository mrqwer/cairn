package usage

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// agyPath is the quota method of agy's local language-server API.
const agyPath = "/exa.language_server_pb.LanguageServerService/RetrieveUserQuotaSummary"

// agy fills a from the local API of a running agy of this home: the
// first of its loopback ports that answers.
func (f Fetcher) agy(ctx context.Context, t Target, a *Account) {
	ports := f.AgyPorts
	if ports == nil {
		ports = func(home string) []int { return ProcPorts("/proc", "agy", home) }
	}
	host := f.AgyHost
	if host == "" {
		host = "127.0.0.1"
	}
	ps := ports(t.Home)
	if len(ps) == 0 {
		a.State, a.Note = StateNotRunning, t.Tool+" is not running (its limits come from the running app)"
		return
	}
	for _, p := range ps {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://%s:%d%s", host, p, agyPath), strings.NewReader("{}"))
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := f.client().Do(req)
		if err != nil {
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			continue
		}
		if ws, ok := agyWindows(body); ok {
			a.State, a.Windows = StateOK, ws
			return
		}
	}
	a.State, a.Note = StateError, t.Tool+" runs but its API gave no quota"
}

// agyWindows reads RetrieveUserQuotaSummary: the first group with a
// gemini- bucket; used is 1 - remainingFraction.
func agyWindows(body []byte) ([]Window, bool) {
	var raw struct {
		Response *json.RawMessage `json:"response"`
	}
	if json.Unmarshal(body, &raw) == nil && raw.Response != nil {
		body = *raw.Response
	}
	var r struct {
		Groups []struct {
			Buckets []struct {
				BucketID    string   `json:"bucketId"`
				Window      string   `json:"window"`
				DisplayName string   `json:"displayName"`
				Remaining   *float64 `json:"remainingFraction"`
				ResetTime   any      `json:"resetTime"`
			} `json:"buckets"`
		} `json:"groups"`
	}
	if json.Unmarshal(body, &r) != nil {
		return nil, false
	}
	for _, g := range r.Groups {
		gemini := false
		for _, b := range g.Buckets {
			gemini = gemini || strings.HasPrefix(b.BucketID, "gemini-")
		}
		if !gemini {
			continue
		}
		var ws []Window
		for _, b := range g.Buckets {
			if b.Remaining == nil {
				continue
			}
			rem := min(max(*b.Remaining, 0), 1)
			label := map[string]string{"weekly": "7d", "5h": "5h"}[b.Window]
			if label == "" {
				label = b.DisplayName
			}
			if label == "" {
				label = b.BucketID
			}
			ws = append(ws, Window{Label: label, Percent: (1 - rem) * 100, ResetsAt: parseTime(b.ResetTime)})
		}
		if len(ws) > 0 {
			return ws, true
		}
	}
	return nil, false
}

// ProcPorts lists the loopback TCP ports listened on by this user's
// processes whose name starts with name and whose HOME is home (an agy of
// another home is another account), read from the proc filesystem.
func ProcPorts(proc, name, home string) []int {
	ents, err := os.ReadDir(proc)
	if err != nil {
		return nil
	}
	inodes := map[string]bool{}
	for _, e := range ents {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		dir := filepath.Join(proc, e.Name())
		if fi, err := os.Stat(dir); err != nil {
			continue
		} else if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
			continue
		}
		comm, err := os.ReadFile(filepath.Join(dir, "comm")) //nolint:gosec // proc of this user
		if err != nil || !strings.HasPrefix(strings.TrimSpace(string(comm)), name) {
			continue
		}
		env, err := os.ReadFile(filepath.Join(dir, "environ")) //nolint:gosec // proc of this user
		if err != nil || !bytes.Contains(append([]byte{0}, env...), []byte("\x00HOME="+home+"\x00")) {
			continue
		}
		fds, err := os.ReadDir(filepath.Join(dir, "fd"))
		if err != nil {
			continue
		}
		for _, fd := range fds {
			l, err := os.Readlink(filepath.Join(dir, "fd", fd.Name()))
			if err == nil && strings.HasPrefix(l, "socket:[") && strings.HasSuffix(l, "]") {
				inodes[l[len("socket:["):len(l)-1]] = true
			}
		}
	}
	if len(inodes) == 0 {
		return nil
	}
	var ports []int
	seen := map[int]bool{}
	for _, tab := range []string{"net/tcp", "net/tcp6"} {
		fh, err := os.Open(filepath.Join(proc, tab)) //nolint:gosec // the proc filesystem
		if err != nil {
			continue
		}
		s := bufio.NewScanner(fh)
		for s.Scan() {
			f := strings.Fields(s.Text())
			// sl local rem st tx:rx tr:when retrnsmt uid timeout inode
			if len(f) < 10 || f[3] != "0A" || !inodes[f[9]] {
				continue
			}
			addr, port, ok := strings.Cut(f[1], ":")
			if !ok || (addr != "0100007F" && addr != "00000000000000000000000001000000") {
				continue
			}
			if n, err := strconv.ParseInt(port, 16, 32); err == nil && !seen[int(n)] {
				seen[int(n)] = true
				ports = append(ports, int(n))
			}
		}
		_ = fh.Close()
	}
	return ports
}
