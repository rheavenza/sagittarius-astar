package agent

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/sandbox"
	"github.com/clitorhea/sagittarius-astar.git/internal/tools"
)

// Background jobs: run_command with background: true starts a command that
// keeps running across tool calls and turns (a dev server, a watcher, a long
// build); the job tool reads its output and stops it. Jobs end with the
// session (sandbox.StopAllJobs at exit).

const (
	// maxJobs bounds concurrently running jobs.
	maxJobs = 8
	// jobStartWait: how long starting a job waits for early output or exit,
	// so an immediate failure is reported with the start.
	jobStartWait = 3 * time.Second
	// maxJobRead is the most output one job call returns (the newest part).
	maxJobRead = 12 * 1024
	// maxJobWait caps the job tool's wait_seconds.
	maxJobWait = 120
)

type jobEntry struct {
	id     string
	job    *sandbox.Job
	offset int64 // output already returned to the model
}

type jobTable struct {
	mu   sync.Mutex
	seq  int
	jobs map[string]*jobEntry
}

func (t *jobTable) add(j *sandbox.Job) *jobEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.jobs == nil {
		t.jobs = map[string]*jobEntry{}
	}
	t.seq++
	e := &jobEntry{id: fmt.Sprintf("job-%d", t.seq), job: j}
	t.jobs[e.id] = e
	return e
}

func (t *jobTable) get(id string) (*jobEntry, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.jobs[strings.TrimSpace(id)]
	return e, ok
}

func (t *jobTable) list() []*jobEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]*jobEntry, 0, len(t.jobs))
	for _, e := range t.jobs {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].job.Started.Before(out[j].job.Started) })
	return out
}

func (t *jobTable) running() int {
	n := 0
	for _, e := range t.list() {
		if r, _, _, _, _ := e.job.State(); r {
			n++
		}
	}
	return n
}

func jobDefinition() llm.Tool {
	return llm.Tool{
		Name: "job",
		Description: "Manage background commands started with run_command background: true. " +
			"output (default): the job's new output since you last read it, and whether it is still running; wait_seconds waits for it to exit (or for that long) first. " +
			"stop: kill it. list: all jobs with their status.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"action":       map[string]any{"type": "string", "enum": []string{"output", "stop", "list"}},
				"id":           map[string]any{"type": "string", "description": "The job id, like \"job-1\""},
				"wait_seconds": map[string]any{"type": "integer", "description": "output: wait up to this long (max 120) for the job to exit before reading"},
			},
		},
	}
}

// startJob runs an approved background command.
func (t *turn) startJob(ctx context.Context, run llm.ToolCall, command string, auto bool) outcome {
	a := t.a
	if a.jobs.running() >= maxJobs {
		return outcome{err: fmt.Errorf("run_command: %d background jobs are already running; stop one with the job tool first", maxJobs)}
	}
	workingDir, _ := run.Args["working_dir"].(string)
	t.ensureCheckpoint()
	t.emit(ToolStartEvent{Call: run, Command: command, Auto: auto})
	j, err := sandbox.StartBackground(ctx, command, sandbox.Options{WorkingDir: workingDir})
	if err != nil {
		return outcome{err: fmt.Errorf("run_command: %w", err)}
	}
	e := a.jobs.add(j)
	select {
	case <-j.Done():
	case <-time.After(jobStartWait):
	}
	return outcome{result: fmt.Sprintf("Started background job %s: %s\n%s\nIt keeps running; read its output with job (id %q), stop it with job action \"stop\".",
		e.id, command, e.read(0), e.id)}
}

// read returns the job's status and its output since the last read.
func (e *jobEntry) read(wait time.Duration) string {
	if wait > 0 {
		select {
		case <-e.job.Done():
		case <-time.After(wait):
		}
	}
	running, code, err, ended, stopped := e.job.State()
	out, next, dropped := e.job.Read(e.offset)
	e.offset = next

	var b strings.Builder
	switch {
	case running:
		fmt.Fprintf(&b, "[%s running for %s]", e.id, time.Since(e.job.Started).Round(time.Second))
	case stopped:
		fmt.Fprintf(&b, "[%s stopped after %s]", e.id, ended.Sub(e.job.Started).Round(time.Second))
	case err != nil:
		fmt.Fprintf(&b, "[%s failed: %v]", e.id, err)
	default:
		fmt.Fprintf(&b, "[%s exited with code %d after %s]", e.id, code, ended.Sub(e.job.Started).Round(time.Second))
	}
	if len(out) > maxJobRead {
		dropped += int64(len(out) - maxJobRead)
		out = out[len(out)-maxJobRead:]
		for len(out) > 0 && out[0]&0xC0 == 0x80 {
			out = out[1:]
		}
	}
	if dropped > 0 {
		fmt.Fprintf(&b, "\n(… %d earlier bytes not shown)", dropped)
	}
	out = strings.TrimRight(out, "\n")
	if out == "" {
		b.WriteString("\n(no new output)")
	} else {
		b.WriteString("\n" + out)
	}
	return b.String()
}

// runJobTool runs the job tool.
func (a *Agent) runJobTool(call llm.ToolCall) outcome {
	action, _ := call.Args["action"].(string)
	id, _ := call.Args["id"].(string)
	if action == "" {
		action = "output"
	}
	if action == "list" {
		list := a.jobs.list()
		if len(list) == 0 {
			return outcome{result: "No background jobs in this session."}
		}
		var b strings.Builder
		for _, e := range list {
			running, code, _, _, stopped := e.job.State()
			status := "running"
			switch {
			case stopped:
				status = "stopped"
			case !running:
				status = fmt.Sprintf("exited %d", code)
			}
			fmt.Fprintf(&b, "%s  %-10s  %s\n", e.id, status, tools.TruncateUTF8(e.job.Command, 120))
		}
		return outcome{result: strings.TrimRight(b.String(), "\n")}
	}
	e, ok := a.jobs.get(id)
	if !ok {
		return outcome{err: fmt.Errorf("job: no job %q in this session (use action \"list\")", id)}
	}
	switch action {
	case "output":
		wait := 0
		if v, ok := call.Args["wait_seconds"].(float64); ok && v > 0 {
			wait = min(int(v), maxJobWait)
		}
		return outcome{result: e.read(time.Duration(wait) * time.Second)}
	case "stop":
		e.job.Stop()
		return outcome{result: e.read(0)}
	default:
		return outcome{err: fmt.Errorf("job: unknown action %q (use output, stop or list)", action)}
	}
}
