package host

import "io"

// termOptions say what startTerm runs.
type termOptions struct {
	Bin     string
	Args    []string
	Env     []string // the whole environment
	Dir     string
	Out     io.Writer // the tool's output
	Console bool      // this process's terminal: raw mode, size relay
}

type writerFunc func([]byte) error

func (f writerFunc) Write(b []byte) (int, error) {
	if err := f(b); err != nil {
		return 0, err
	}
	return len(b), nil
}
