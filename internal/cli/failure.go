package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/pelletier/go-toml/v2"

	"github.com/mrqwer/cairn/v3/internal/history"
	"github.com/mrqwer/cairn/v3/internal/tmux"
	"github.com/mrqwer/cairn/v3/internal/xdg"
)

// Explain is the one line main prints for a failed command: the error,
// and when the environment caused it (no tmux, a dead server, a full disk,
// a permission, a broken file, a missing program, no network) the fix,
// always naming cairn doctor, which checks the same things. An error that
// already names a cairn command keeps its own fix.
func Explain(err error) string {
	msg := err.Error()
	fix := fixFor(err)
	if fix == "" || namesCommand.MatchString(msg) {
		return msg
	}
	return msg + "; fix: " + fix
}

// ExplainPanic is the line for a panic in a command: a bug, never a trace
// (CAIRN_DEBUG=1 lets the panic through with its trace).
func ExplainPanic(p any) string {
	msg := strings.Join(strings.Fields(fmt.Sprint(p)), " ")
	return "internal error: " + msg + "; run cairn doctor, and report it with the trace from CAIRN_DEBUG=1 cairn …"
}

// namesCommand matches a message that already tells which cairn command
// fixes it ("see: cairn sync --plan demo"); paths (…/cairn/…) do not match.
var namesCommand = regexp.MustCompile("(^|[\\s(`'\"])cairn [a-z]")

func fixFor(err error) string {
	var (
		ee  *exec.Error
		pe  *fs.PathError
		te  *tmux.Error
		de  *toml.DecodeError
		sme *toml.StrictMissingError
		ope *net.OpError
		dns *net.DNSError
		ue  *url.Error
	)
	switch {
	case errors.Is(err, errNoTmux):
		return "install tmux 3.2 or newer (cairn doctor checks it)"
	case errors.As(err, &ee) && errors.Is(err, exec.ErrNotFound):
		return "install " + ee.Name + " or add it to PATH (cairn doctor --all lists the programs cairn uses)"
	case errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT):
		return "the disk is full: free space there and retry (cairn doctor shows the space left)"
	case errors.As(err, &pe) && pathFix(pe) != "":
		return pathFix(pe)
	case errors.As(err, &te):
		fix, _ := tmuxFix(te.Msg)
		return fix
	case errors.Is(err, history.ErrDamaged):
		return "its line is kept in history.damaged.jsonl; undo another event by id (cairn history lists them; cairn doctor reports damaged lines)"
	case errors.As(err, &de) || errors.As(err, &sme) || strings.Contains(err.Error(), "toml: "):
		return "correct the file (cairn doctor lists every file it cannot read), or cairn undo the last change"
	case errors.As(err, &ope) || errors.As(err, &dns) || errors.As(err, &ue):
		return "check the network connection; cairn works offline except for what needs it (cairn doctor)"
	}
	return ""
}

// pathFix is the fix for a failed file operation: the real directory and
// what makes it work (a temp file that is not there names its directory).
func pathFix(pe *fs.PathError) string {
	where, isDir := pe.Path, false
	if fi, err := os.Stat(where); err != nil {
		where, isDir = filepath.Dir(where), true
	} else {
		isDir = fi.IsDir()
	}
	switch {
	case errors.Is(pe.Err, syscall.EROFS):
		return "the file system of " + where + " is mounted read-only: remount it read-write, or set XDG_CONFIG_HOME / XDG_STATE_HOME to a writable directory (cairn doctor checks cairn's directories)"
	case errors.Is(pe.Err, syscall.EACCES) || errors.Is(pe.Err, syscall.EPERM):
		if isDir {
			return "make " + where + " writable by you: chmod u+rwx " + where + " (cairn doctor checks cairn's directories)"
		}
		return "make " + where + " readable and writable by you: chmod u+rw " + where + " (cairn doctor checks cairn's files)"
	case errors.Is(pe.Err, syscall.EISDIR) || errors.Is(pe.Err, syscall.ENOTDIR):
		return pe.Path + " is not a regular file: move it away (mv " + pe.Path + " " + pe.Path + ".old) and retry (cairn doctor checks cairn's files)"
	case errors.Is(pe.Err, syscall.EIO):
		return "the disk failed on " + pe.Path + " (I/O error): check the disk (dmesg); cairn doctor checks cairn's files"
	case !errors.Is(pe.Err, fs.ErrNotExist) && underCairn(pe.Path):
		return "check " + pe.Path + " (cairn doctor checks cairn's files)"
	}
	return ""
}

// underCairn reports a path in cairn's config, state or runtime directory.
func underCairn(p string) bool {
	dirs, err := xdg.Resolve(os.Getenv)
	if err != nil {
		return false
	}
	for _, d := range []string{dirs.Config, dirs.State, dirs.Runtime} {
		if d != "" && (p == d || strings.HasPrefix(p, d+string(filepath.Separator))) {
			return true
		}
	}
	return false
}

var (
	tmuxCreateRe = regexp.MustCompile(`couldn't create directory (\S+) \(`)
	tmuxUnsafeRe = regexp.MustCompile(`directory (\S+) has unsafe permissions`)
	tmuxSockRe   = regexp.MustCompile(`error connecting to (\S+) \((?:Permission denied|Not a directory)`)
)

// tmuxFix is the fix for what tmux said (msg) when it failed, and whether
// it means no server can be reached at all (its socket directory cannot be
// used): then cairn up cannot help, and the fix names the directory.
func tmuxFix(msg string) (string, bool) {
	const alt = " (or set TMUX_TMPDIR to a directory you own); cairn doctor checks it"
	if m := tmuxCreateRe.FindStringSubmatch(msg); m != nil {
		return "tmux cannot create its socket directory " + m[1] + ": make " + filepath.Dir(m[1]) + " writable by you" + alt, true
	}
	dir := ""
	if m := tmuxUnsafeRe.FindStringSubmatch(msg); m != nil {
		dir = m[1]
	} else if m := tmuxSockRe.FindStringSubmatch(msg); m != nil {
		dir = filepath.Dir(m[1])
	}
	switch {
	case dir != "":
		return "tmux's socket directory " + dir + " must be owned by you with mode 0700: chmod 700 " + dir + alt, true
	case strings.Contains(msg, "No space left"):
		return "the disk is full: free space there and retry (cairn doctor shows the space left)", true
	}
	return "cairn doctor checks the tmux server; cairn up starts it again", false
}
