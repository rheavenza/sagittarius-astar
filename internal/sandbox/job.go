package sandbox

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"github.com/clitorhea/sagittarius-astar.git/internal/logger"
)

// MaxJobBuffer is how much of a background job's latest output is kept.
const MaxJobBuffer = 1 << 20 // 1 MiB

// Job is a command running in the background: a dev server, a watcher, a
// long build. Its stdout and stderr are interleaved into one buffer that
// keeps the latest MaxJobBuffer bytes.
type Job struct {
	Command string
	Started time.Time

	cancel context.CancelFunc
	done   chan struct{}

	mu       sync.Mutex
	buf      []byte // the latest output
	total    int64  // bytes written so far; buf holds [total-len(buf), total)
	exitCode int
	exitErr  error
	ended    time.Time
	stopped  bool
}

func (j *Job) Write(p []byte) (int, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.total += int64(len(p))
	j.buf = append(j.buf, p...)
	if over := len(j.buf) - MaxJobBuffer; over > 0 {
		j.buf = append(j.buf[:0:0], j.buf[over:]...)
	}
	return len(p), nil
}

// Read returns the output from offset on (as much as is still kept), the
// new offset, and how many bytes after offset were already dropped.
func (j *Job) Read(offset int64) (out string, next int64, dropped int64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	first := j.total - int64(len(j.buf))
	if offset < first {
		dropped = first - offset
		offset = first
	}
	if offset > j.total {
		offset = j.total
	}
	return string(j.buf[offset-first:]), j.total, dropped
}

// State reports whether the job is still running and, if not, how it ended.
func (j *Job) State() (running bool, exitCode int, err error, ended time.Time, stopped bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	select {
	case <-j.done:
		return false, j.exitCode, j.exitErr, j.ended, j.stopped
	default:
		return true, 0, nil, time.Time{}, false
	}
}

// Done is closed when the job's process has exited.
func (j *Job) Done() <-chan struct{} { return j.done }

// Stop kills the job's process group and waits briefly for it to exit.
func (j *Job) Stop() {
	j.mu.Lock()
	running := true
	select {
	case <-j.done:
		running = false
	default:
		j.stopped = true
	}
	j.mu.Unlock()
	if running {
		j.cancel()
		select {
		case <-j.done:
		case <-time.After(5 * time.Second):
		}
	}
}

var (
	jobsMu sync.Mutex
	jobs   = map[*Job]bool{}
)

// StartBackground starts command in the background with the same shell as
// Execute. It is killed by Stop or StopAllJobs, never by a timeout. sudo is
// refused: nobody could answer its prompt. parent is only read for
// WithoutPrivileges; the job outlives it.
func StartBackground(parent context.Context, command string, opt Options) (*Job, error) {
	if UsesSudo(command) {
		return nil, errors.New("background commands can't use sudo")
	}
	noPrivileges := withoutPrivileges(parent)
	if noPrivileges {
		if err := checkUnprivileged(command); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", command)
	} else {
		cmd = exec.CommandContext(ctx, "/bin/bash", "-c", command)
	}
	configureProcessGroup(cmd)
	if runtime.GOOS == "windows" {
		// No process groups: kill the whole tree (a dev server's node.exe
		// under powershell) with taskkill.
		cmd.Cancel = func() error {
			if cmd.Process == nil {
				return nil
			}
			_ = exec.Command("taskkill", "/T", "/F", "/PID", fmt.Sprint(cmd.Process.Pid)).Run()
			return cmd.Process.Kill()
		}
	}
	cmd.WaitDelay = waitDelay
	if opt.WorkingDir != "" {
		cmd.Dir = opt.WorkingDir
	}
	j := &Job{Command: command, Started: time.Now(), cancel: cancel, done: make(chan struct{})}
	cmd.Stdout = j
	cmd.Stderr = j
	if err := startCommand(cmd, noPrivileges); err != nil {
		cancel()
		return nil, fmt.Errorf("executor: failed to start command: %w", err)
	}
	logger.L.Info("sandbox: started background job", "command", command, "pid", cmd.Process.Pid)
	jobsMu.Lock()
	jobs[j] = true
	jobsMu.Unlock()

	go func() {
		err := cmd.Wait()
		j.mu.Lock()
		j.ended = time.Now()
		var exitErr *exec.ExitError
		switch {
		case err == nil:
		case errors.As(err, &exitErr):
			j.exitCode = exitErr.ExitCode()
		case errors.Is(err, exec.ErrWaitDelay):
		default:
			j.exitCode, j.exitErr = -1, err
		}
		close(j.done)
		j.mu.Unlock()
		cancel()
		jobsMu.Lock()
		delete(jobs, j)
		jobsMu.Unlock()
	}()
	return j, nil
}

// StopAllJobs kills every background job still running (aig is exiting).
func StopAllJobs() {
	jobsMu.Lock()
	list := make([]*Job, 0, len(jobs))
	for j := range jobs {
		list = append(list, j)
	}
	jobsMu.Unlock()
	var wg sync.WaitGroup
	for _, j := range list {
		wg.Add(1)
		go func() { defer wg.Done(); j.Stop() }()
	}
	wg.Wait()
}
