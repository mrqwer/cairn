//go:build unix && !linux && !darwin

package host

import "errors"

type term struct{}

func startTerm(termOptions) (*term, error) {
	return nil, errors.New("cairn-desk run: no pty support on this system yet")
}

func (*term) pid() int               { return 0 }
func (*term) write([]byte) error     { return errors.ErrUnsupported }
func (*term) hangup()                {}
func (*term) wait() (int, error)     { return 1, errors.ErrUnsupported }
func isConsole() bool                { return false }
func consoleKeys(func([]byte) error) {}
