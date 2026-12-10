package run

import "sync"

// Log is the command log: the last n lines (commands, output and exit
// lines), in memory only.
type Log struct {
	mu    sync.Mutex
	n     int
	lines []string
}

// NewLog keeps at most n lines (the UI uses 200).
func NewLog(n int) *Log { return &Log{n: max(n, 1)} }

// Add appends a line, dropping the oldest past n.
func (l *Log) Add(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.lines) == l.n {
		copy(l.lines, l.lines[1:])
		l.lines = l.lines[:l.n-1]
	}
	l.lines = append(l.lines, line)
}

// Lines is a copy of the log, oldest first.
func (l *Log) Lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}
