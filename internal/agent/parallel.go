package agent

import (
	"context"
	"sync"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/tools"
)

// parallelReads are the local read-only tools whose calls in one batch may
// run concurrently: they only read files and the output store.
var parallelReads = map[string]bool{
	"read_file":        true,
	"list_directory":   true,
	"search_regex":     true,
	"find_files":       true,
	"map_workspace":    true,
	"repo_map":         true,
	"find_symbol":      true,
	"git":              true,
	"project_overview": true,
	"read_output":      true,
}

// maxParallelReads caps how many read calls of a batch run at once.
const maxParallelReads = 8

// startParallelReads runs the batch's read calls that need no approval in
// the background, when there are at least two. A read is only started early
// if every call before it in the batch is read-only too, so a read never
// sees a file before an earlier write in the same batch has changed it.
// runCalls emits each one's ToolStartEvent and takes its outcome from
// reads[i] in order, so the user sees calls and results in batch order.
// wait cancels the unused ones and blocks until all have stopped.
func (t *turn) startParallelReads(ctx context.Context, calls []llm.ToolCall) (reads map[int]chan outcome, wait func()) {
	var idx []int
	for i, c := range calls {
		if c.Name == "explore" {
			continue // read-only, started by startParallelExplores
		}
		if !t.directRead(c) {
			break
		}
		idx = append(idx, i)
	}
	if len(idx) < 2 {
		return nil, func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	sem := make(chan struct{}, maxParallelReads)
	var wg sync.WaitGroup
	reads = make(map[int]chan outcome, len(idx))
	for _, i := range idx {
		ch := make(chan outcome, 1)
		reads[i] = ch
		wg.Add(1)
		go func(call llm.ToolCall) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				ch <- outcome{err: ctx.Err()}
				return
			}
			ch <- t.runRead(ctx, call)
		}(calls[i])
	}
	return reads, func() {
		cancel()
		wg.Wait()
	}
}

// directRead reports whether call is a local read that execute would run
// without asking (no approval, not an MCP tool).
func (t *turn) directRead(call llm.ToolCall) bool {
	if !parallelReads[call.Name] {
		return false
	}
	a := t.a
	if a.mcp != nil && a.mcp.IsMCPTool(call.Name) {
		return false
	}
	if risk, ok := tools.RiskOf(call.Name); !ok || risk != tools.RiskRead {
		return false
	}
	if a.AutoApprove() && !t.sub {
		return true
	}
	need, _ := tools.NeedsApproval(call, a.workspaceRoot)
	return !need
}

// runRead runs a read call the way execute does, without its events.
func (t *turn) runRead(ctx context.Context, call llm.ToolCall) outcome {
	if call.Name == "read_output" {
		return t.a.readOutput(call)
	}
	res, _, err := tools.Execute(ctx, call)
	return outcome{result: res, err: err}
}
