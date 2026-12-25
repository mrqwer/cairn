//go:build unix

package winterm

import "errors"

// Term is a program running in a pseudo console.
type Term struct {
	pid     int
	started string
}

// Start always fails here.
func Start(Options) (*Term, error) {
	return nil, errors.New("cairn-desk run works on Windows only for now; here cairn does this with tmux")
}

// Wait is never reached here.
func (t *Term) Wait() (int, error) { return 0, errors.ErrUnsupported }

func (t *Term) write([]byte) error { return errors.ErrUnsupported }
