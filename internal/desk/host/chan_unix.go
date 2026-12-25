//go:build unix

package host

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"
)

// maxSocketPath stays under the smallest sun_path (104 bytes on macOS).
const maxSocketPath = 100

// listen opens the host's channel: a unix socket (0600) in dir (0700), or,
// when that path is too long for a socket, in a private dir under the
// system temp dir.
func listen(dir, id string) (net.Listener, string, error) {
	path := filepath.Join(dir, id+".sock")
	if len(path) > maxSocketPath {
		d, err := privateTemp()
		if err != nil {
			return nil, "", err
		}
		path = filepath.Join(d, id+".sock")
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, "", err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, "", err
	}
	return ln, path, nil
}

// privateTemp is <tmp>/cairn-desk-<uid>, made 0700 and checked to be this
// user's own directory (not a link someone else planted).
func privateTemp() (string, error) {
	d := filepath.Join(os.TempDir(), "cairn-desk-"+strconv.Itoa(os.Getuid()))
	if err := os.Mkdir(d, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	var st unix.Stat_t
	if err := unix.Lstat(d, &st); err != nil {
		return "", err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || int(st.Uid) != os.Getuid() || st.Mode&0o077 != 0 {
		return "", fmt.Errorf("host: %s is not a private directory of this user", d)
	}
	return d, nil
}

func dial(ctx context.Context, endpoint string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", endpoint)
}

// removeEndpoint removes a host's socket file (only one named for it).
func removeEndpoint(info Info) {
	if filepath.Base(info.Endpoint) == info.ID+".sock" {
		_ = os.Remove(info.Endpoint)
	}
}
