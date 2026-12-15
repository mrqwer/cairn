package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"syscall"

	"github.com/pelletier/go-toml/v2"

	"github.com/mrqwer/cairn/internal/tmux"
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
	case errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EROFS):
		where := "the file"
		if errors.As(err, &pe) {
			where = pe.Path
		}
		return "make " + where + " readable and writable by you (cairn doctor checks cairn's directories)"
	case errors.As(err, &te):
		return "cairn doctor checks the tmux server; cairn up starts it again"
	case errors.As(err, &de) || errors.As(err, &sme) || strings.Contains(err.Error(), "toml: "):
		return "correct the file (cairn doctor lists every file it cannot read), or cairn undo the last change"
	case errors.As(err, &ope) || errors.As(err, &dns) || errors.As(err, &ue):
		return "check the network connection; cairn works offline except for what needs it (cairn doctor)"
	}
	return ""
}
