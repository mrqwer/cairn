package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/mrqwer/cairn/v4/internal/agents/index"
	"github.com/mrqwer/cairn/v4/internal/execx"
	"github.com/mrqwer/cairn/v4/internal/proc"
	"github.com/mrqwer/cairn/v4/internal/ui"
	"github.com/mrqwer/cairn/v4/internal/view"
)

// MaxOutput is how much of a job's output is kept (spec §6, §9).
const MaxOutput = 1 << 20

const (
	keepJobs = 20
	subBuf   = 256
)

// Default grace periods; each Runner keeps its own copy, so a test can
// shorten them.
const (
	// killGrace is how long a job may take to stop after its context
	// ends and SIGINT was sent, before the group is killed.
	killGrace = 5 * time.Second
	// drainGrace is how long the output may stay open after the child
	// exited (a straggler in its group holding the pipe).
	drainGrace = time.Second
)

var (
	// ErrBusy is returned while another job runs; its text names the
	// running command: "busy: cairn …".
	ErrBusy = errors.New("busy")
	// ErrNoJob is returned by Cancel when nothing runs.
	ErrNoJob = errors.New("no job is running")
)

// execFn replaces the process (a seam for tests).
var execFn = execx.Exec

// Job is one run-mode command. Lines are redacted and sanitised.
type Job struct {
	ID        int
	Argv      []string
	Started   time.Time
	Ended     time.Time // zero while it runs
	Done      bool
	Code      int
	Lines     []string
	Truncated bool
}

func (j *Job) snapshot() *Job {
	c := *j
	c.Argv = append([]string(nil), j.Argv...)
	c.Lines = append([]string(nil), j.Lines...)
	return &c
}

// JobEvent is an output line of a job, or its end (Done with Code).
type JobEvent struct {
	Job  int
	Line string
	Done bool
	Code int
}

// Runner runs cairn commands for one UI process, one job at a time.
type Runner struct {
	bin     Binary
	surface string
	origin  string
	socket  string
	environ []string

	mu      sync.Mutex
	nextID  int
	jobs    []*Job
	running *Job     // the run-mode job, until its output is read
	busy    []string // argv of the job or handoff in progress
	pgid    int      // the running job's process group, 0 once it exited
	handoff int      // the handoff child's pid, 0 when none runs

	killGrace, drainGrace time.Duration

	subMu   sync.Mutex
	nextSub int
	subs    map[int]chan JobEvent
}

// NewRunner runs the binary b for surface ("ui" or "web"). Children get
// environ with CAIRN_ORIGIN=origin and CAIRN_TMUX_SOCKET=socket (when
// set) in place of the caller's values; a web child gets no TMUX or
// TMUX_PANE, since it is not inside the user's tmux client.
func NewRunner(b Binary, surface, origin, socket string, environ []string) *Runner {
	return &Runner{bin: b, surface: surface, origin: origin, socket: socket,
		environ: append([]string(nil), environ...), subs: map[int]chan JobEvent{},
		killGrace: killGrace, drainGrace: drainGrace}
}

// env is the child environment; run mode adds NO_COLOR=1.
func (r *Runner) env(runMode bool) []string {
	drop := map[string]bool{"CAIRN_ORIGIN": true, "CAIRN_TMUX_SOCKET": true, "NO_COLOR": true}
	if r.surface == "web" {
		drop["TMUX"], drop["TMUX_PANE"] = true, true
	}
	out := make([]string, 0, len(r.environ)+3)
	for _, kv := range r.environ {
		k, _, _ := strings.Cut(kv, "=")
		if !drop[k] {
			out = append(out, kv)
		}
	}
	out = append(out, "CAIRN_ORIGIN="+r.origin)
	if r.socket != "" {
		out = append(out, "CAIRN_TMUX_SOCKET="+r.socket)
	}
	if runMode {
		out = append(out, "NO_COLOR=1")
	}
	return out
}

func (r *Runner) cmd(argv []string, env []string) *exec.Cmd {
	return &exec.Cmd{Path: r.bin.Path, Args: append([]string{"cairn"}, argv...), Env: env}
}

// Busy is ErrBusy naming the job or handoff in progress, nil when none:
// a caller can refuse before doing work for a run that cannot start.
func (r *Runner) Busy() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.busyErr()
}

// busyErr is ErrBusy naming the command in progress; r.mu is held.
func (r *Runner) busyErr() error {
	if r.busy == nil {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrBusy, command(r.busy))
}

// Start runs argv in the background (run mode): stdin is /dev/null, so a
// command that would prompt fails at once; stdout and stderr share one
// pipe; the child leads its own process group. Ending ctx interrupts the
// job as Cancel does. The returned Job is a snapshot; follow the job with
// Subscribe and Job.
func (r *Runner) Start(ctx context.Context, argv []string) (*Job, error) {
	return r.StartInput(ctx, argv, nil)
}

// StartInput is Start with stdin as the child's input in place of
// /dev/null (nil: /dev/null), e.g. the text of agent send --stdin.
func (r *Runner) StartInput(ctx context.Context, argv []string, stdin []byte) (*Job, error) {
	if err := r.bin.Check(r.surface); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.busyErr(); err != nil {
		return nil, err
	}
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		return nil, err
	}
	defer func() { _ = devnull.Close() }()
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := r.cmd(argv, r.env(true))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devnull, pw, pw
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = cmd.Start()
	_ = pw.Close()
	if err != nil {
		_ = pr.Close()
		return nil, err
	}
	r.nextID++
	job := &Job{ID: r.nextID, Argv: append([]string(nil), argv...), Started: time.Now()}
	r.jobs = append(r.jobs, job)
	if len(r.jobs) > keepJobs {
		r.jobs = append([]*Job(nil), r.jobs[len(r.jobs)-keepJobs:]...)
	}
	r.running, r.busy, r.pgid = job, job.Argv, cmd.Process.Pid
	go r.watch(ctx, job, cmd, pr)
	return job.snapshot(), nil
}

// watch reaps the child, reads its output to the end and closes the job.
func (r *Runner) watch(ctx context.Context, job *Job, cmd *exec.Cmd, pr *os.File) {
	pgid := cmd.Process.Pid
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		r.read(job, pr)
	}()
	exited := make(chan struct{})
	go func() {
		select {
		case <-exited:
			return
		case <-ctx.Done():
		}
		_ = syscall.Kill(-pgid, syscall.SIGINT)
		select {
		case <-exited:
		case <-time.After(r.killGrace):
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
	}()
	_ = cmd.Wait()
	r.mu.Lock()
	r.pgid = 0 // the leader is reaped: Cancel signals nothing from now on
	r.mu.Unlock()
	close(exited)
	r.settle(pgid, readDone, pr)
	code := exitCode(cmd.ProcessState)
	r.mu.Lock()
	job.Done, job.Code, job.Ended = true, code, time.Now()
	r.running, r.busy = nil, nil
	r.mu.Unlock()
	r.publish(JobEvent{Job: job.ID, Done: true, Code: code})
}

// settle waits, after the leader of group pgid was reaped, for the
// output reader to finish. A process still in the group that holds the
// pipe after drainGrace is an orphan of the command and is killed; one
// that left the group (a setsid daemon such as the tmux server) is not
// the command's to kill, so the pipe is closed on it instead.
func (r *Runner) settle(pgid int, readDone <-chan struct{}, pr *os.File) {
	select {
	case <-readDone:
		return
	case <-time.After(r.drainGrace):
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
	select {
	case <-readDone:
	case <-time.After(r.drainGrace):
		_ = pr.Close()
		<-readDone
	}
}

// exitCode is the child's exit code, 128+N when signal N ended it.
func exitCode(ps *os.ProcessState) int {
	if ps == nil {
		return -1
	}
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ps.ExitCode()
}

var (
	keyBegin = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY`)
	keyEnd   = regexp.MustCompile(`-----END [A-Z0-9 ]*PRIVATE KEY`)
)

// read splits the output into lines and keeps the first MaxOutput bytes;
// past that it adds "output truncated" once and drains the rest so the
// child never blocks on a full pipe.
func (r *Runner) read(job *Job, pr *os.File) {
	defer func() { _ = pr.Close() }()
	buf := make([]byte, 32<<10)
	var partial []byte
	captured, truncated, inKey := 0, false, false
	// A list or object under a secret key spans lines too; the stream's
	// LineRedactor carries it from line to line as Redact does in a text.
	var lr index.LineRedactor
	emit := func(raw []byte) {
		// Sanitise first: an escape sequence inside a token must not
		// hide it from Redact and rebuild it once removed.
		line := ui.SafeLine(string(raw))
		switch {
		case inKey:
			// A key block spans lines; Redact sees one line at a time.
			inKey = !keyEnd.MatchString(line)
			line = index.Mask
		case keyBegin.MatchString(line) && !keyEnd.MatchString(line):
			inKey = true
			line = lr.Line(line)
		default:
			line = lr.Line(line)
		}
		r.addLine(job, line)
	}
	for {
		n, err := pr.Read(buf)
		data := buf[:n]
		if !truncated && n > 0 {
			hitCap := false
			if room := MaxOutput - captured; len(data) > room {
				data, hitCap = data[:room], true
			}
			captured += len(data)
			for {
				i := bytes.IndexByte(data, '\n')
				if i < 0 {
					partial = append(partial, data...)
					break
				}
				emit(append(partial, data[:i]...))
				partial = partial[:0]
				data = data[i+1:]
			}
			if hitCap {
				if len(partial) > 0 {
					emit(partial)
				}
				partial, truncated = nil, true
				r.mu.Lock()
				job.Truncated = true
				r.mu.Unlock()
				r.addLine(job, OutputTruncated)
			}
		}
		if err != nil {
			break
		}
	}
	if len(partial) > 0 {
		emit(partial)
	}
}

func (r *Runner) addLine(job *Job, line string) {
	r.mu.Lock()
	job.Lines = append(job.Lines, line)
	r.mu.Unlock()
	r.publish(JobEvent{Job: job.ID, Line: line})
}

// Cancel sends SIGINT to the running job's process group: the CLI
// finishes its current step, as on Ctrl-C.
func (r *Runner) Cancel() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running == nil || r.pgid == 0 {
		return ErrNoJob
	}
	return syscall.Kill(-r.pgid, syscall.SIGINT)
}

// CancelJob is Cancel for job id only: ErrNoJob unless id is the job
// running now (a web page's cancel names its job, which may have ended
// while another started).
func (r *Runner) CancelJob(id int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running == nil || r.running.ID != id || r.pgid == 0 {
		return ErrNoJob
	}
	return syscall.Kill(-r.pgid, syscall.SIGINT)
}

// Subscribe follows every job's lines and ends. A subscriber too slow to
// keep up misses lines (Job has them all) but never a Done event. Call
// the returned func to stop; it closes the channel.
func (r *Runner) Subscribe() (<-chan JobEvent, func()) {
	ch := make(chan JobEvent, subBuf)
	r.subMu.Lock()
	r.nextSub++
	id := r.nextSub
	r.subs[id] = ch
	r.subMu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			r.subMu.Lock()
			delete(r.subs, id)
			close(ch)
			r.subMu.Unlock()
		})
	}
}

func (r *Runner) publish(ev JobEvent) {
	r.subMu.Lock()
	defer r.subMu.Unlock()
	for _, ch := range r.subs {
		select {
		case ch <- ev:
			continue
		default:
		}
		if !ev.Done {
			continue
		}
		select { // make room for the end: drop the oldest line
		case <-ch:
		default:
		}
		select {
		case ch <- ev:
		default:
		}
	}
}

// Socket is the tmux socket the runner's commands use ("" the default).
func (r *Runner) Socket() string { return r.socket }

// Jobs are snapshots of the last 20 jobs, oldest first.
func (r *Runner) Jobs() []*Job {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*Job, len(r.jobs))
	for i, j := range r.jobs {
		out[i] = j.snapshot()
	}
	return out
}

// Job is a snapshot of one of the last 20 jobs.
func (r *Runner) Job(id int) (*Job, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, j := range r.jobs {
		if j.ID == id {
			return j.snapshot(), true
		}
	}
	return nil, false
}

// limitWriter keeps the first max bytes and accepts the rest unread.
type limitWriter struct {
	buf bytes.Buffer
	max int64
}

func (w *limitWriter) Write(p []byte) (int, error) {
	if room := w.max - int64(w.buf.Len()); room > 0 {
		w.buf.Write(p[:min(room, int64(len(p)))])
	}
	return len(p), nil
}

// Output runs a read-only command (a preview) and returns at most limit
// bytes of its combined output, with escape sequences removed and
// secrets redacted but lines as printed, and its exit code. It does not
// count as a job, so it runs while one does. A straggler left in the
// command's group is killed as in Start.
// When timeout passes the child's group is killed and the error wraps
// context.DeadlineExceeded.
func (r *Runner) Output(ctx context.Context, argv []string, limit int64, timeout time.Duration) ([]byte, int, error) {
	return r.output(ctx, argv, limit, timeout, true)
}

// OutputJSON is Output without the text redaction, for cairn's own --json
// output the caller parses: masking a secret-looking name inside the JSON
// would break it. The caller must redact every string it shows.
func (r *Runner) OutputJSON(ctx context.Context, argv []string, limit int64, timeout time.Duration) ([]byte, int, error) {
	return r.output(ctx, argv, limit, timeout, false)
}

func (r *Runner) output(ctx context.Context, argv []string, limit int64, timeout time.Duration, redact bool) ([]byte, int, error) {
	if err := r.bin.Check(r.surface); err != nil {
		return nil, -1, err
	}
	if limit <= 0 {
		limit = MaxOutput
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		return nil, -1, err
	}
	defer func() { _ = devnull.Close() }()
	pr, pw, err := os.Pipe()
	if err != nil {
		return nil, -1, err
	}
	cmd := r.cmd(argv, r.env(true))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devnull, pw, pw
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	err = cmd.Start()
	_ = pw.Close()
	if err != nil {
		_ = pr.Close()
		return nil, -1, err
	}
	pgid := cmd.Process.Pid
	lw := &limitWriter{max: limit}
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		defer func() { _ = pr.Close() }()
		_, _ = io.Copy(lw, pr)
	}()
	var killed atomic.Bool
	exited := make(chan struct{})
	go func() {
		select {
		case <-exited:
		case <-ctx.Done():
			killed.Store(true)
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
		}
	}()
	_ = cmd.Wait()
	close(exited)
	r.settle(pgid, readDone, pr)
	// Sanitised before Redact (see read); newlines and tabs stay.
	text := ui.SafeText(lw.buf.String())
	if redact {
		text = index.Redact(text)
	}
	out := []byte(text)
	if killed.Load() {
		return out, -1, fmt.Errorf("cairn %s: %w", view.QuoteArgv(argv), ctx.Err())
	}
	return out, exitCode(cmd.ProcessState), nil
}

// Handoff runs argv attached to tty (stdin, stdout and stderr) in the
// caller's process group, so the terminal's Ctrl-C reaches the child as
// it would from a shell, while the caller ignores SIGINT until the child
// ends. The CLI's own prompt is the confirmation.
func (r *Runner) Handoff(argv []string, tty *os.File) (int, error) {
	if err := r.bin.Check(r.surface); err != nil {
		return -1, err
	}
	r.mu.Lock()
	if err := r.busyErr(); err != nil {
		r.mu.Unlock()
		return -1, err
	}
	r.busy = append([]string(nil), argv...)
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.busy = nil
		r.mu.Unlock()
	}()
	// Catching SIGINT (and never reading it) keeps the default action,
	// exit, away from this process while the child owns the terminal.
	ints := make(chan os.Signal, 1)
	signal.Notify(ints, os.Interrupt)
	defer signal.Stop(ints)
	cmd := r.cmd(argv, r.env(false))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	if err := cmd.Start(); err != nil {
		return -1, err
	}
	r.mu.Lock()
	r.handoff = cmd.Process.Pid
	r.mu.Unlock()
	err := cmd.Wait()
	r.mu.Lock()
	r.handoff = 0
	r.mu.Unlock()
	if cmd.ProcessState == nil {
		return -1, err
	}
	return exitCode(cmd.ProcessState), nil
}

// SignalHandoff sends sig to the running handoff child and to every
// process it started that is still in its process group (an editor), so
// that a UI leaving on SIGTERM leaves nothing behind on the terminal. The
// child shares the caller's group, so the group itself is never signalled:
// only the child's own tree. ErrNoJob when no handoff runs.
func (r *Runner) SignalHandoff(sig syscall.Signal) error {
	r.mu.Lock()
	pid := r.handoff
	r.mu.Unlock()
	if pid == 0 {
		return ErrNoJob
	}
	var err error
	for _, p := range groupTree(pid) {
		if e := syscall.Kill(p, sig); e != nil && !errors.Is(e, syscall.ESRCH) {
			err = errors.Join(err, e)
		}
	}
	return err
}

// groupTree is root and its descendants that share root's process group,
// read from /proc, or ps where there is none (root alone when neither can
// be read).
func groupTree(root int) []int {
	pgrp, err := syscall.Getpgid(root)
	if err != nil {
		return nil
	}
	parent, ok := groupParents(pgrp)
	if !ok {
		return []int{root}
	}
	out := []int{root}
	for pid := range parent {
		for p, n := parent[pid], 0; n < 64 && p > 1; p, n = parent[p], n+1 {
			if p == root {
				out = append(out, pid)
				break
			}
			if _, ok := parent[p]; !ok {
				break
			}
		}
	}
	return out
}

// Where there is no /proc (macOS) groupTree asks ps; tests replace both.
var (
	hasProcFS = runtime.GOOS == "linux"
	psList    = func() ([]proc.Proc, error) { return proc.List(context.Background(), execx.OSRunner{}) }
)

// groupParents maps each process of group pgrp to its parent.
func groupParents(pgrp int) (map[int]int, bool) {
	parent := map[int]int{}
	if !hasProcFS {
		ps, err := psList()
		if err != nil {
			return nil, false
		}
		for _, p := range ps {
			if p.PGID == pgrp {
				parent[p.PID] = p.PPID
			}
		}
		return parent, true
	}
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return nil, false
	}
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		ppid, pg, ok := procStat(pid)
		if ok && pg == pgrp {
			parent[pid] = ppid
		}
	}
	return parent, true
}

// procStat is the parent pid and process group of pid from /proc.
func procStat(pid int) (ppid, pgrp int, ok bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, 0, false
	}
	i := bytes.LastIndexByte(b, ')') // the command name may contain spaces
	if i < 0 {
		return 0, 0, false
	}
	f := strings.Fields(string(b[i+1:])) // state, ppid, pgrp, …
	if len(f) < 3 {
		return 0, 0, false
	}
	ppid, err1 := strconv.Atoi(f[1])
	pgrp, err2 := strconv.Atoi(f[2])
	return ppid, pgrp, err1 == nil && err2 == nil
}

// Exec replaces this process with cairn argv (the terminal must already
// be restored). It returns only on failure.
func (r *Runner) Exec(argv []string) error {
	if err := r.bin.Check(r.surface); err != nil {
		return err
	}
	r.mu.Lock()
	err := r.busyErr()
	r.mu.Unlock()
	if err != nil {
		return err
	}
	return execFn(r.bin.Path, append([]string{"cairn"}, argv...), r.env(false))
}
