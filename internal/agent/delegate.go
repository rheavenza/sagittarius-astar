package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/tools"
	"github.com/clitorhea/sagittarius-astar.git/internal/workspace"
)

// Lead mode splits the work between the main agent and coding workers. The
// main agent acts as a tech lead: it investigates, breaks the task into
// small self-contained pieces, hands each to a worker with the delegate
// tool, and verifies the result (it reads the diff the worker produced and
// runs the build and tests). It may still make tiny edits itself (at most
// leadEditMaxLines lines); anything larger is refused with a pointer to
// delegate. Each worker is a subagent with a fresh context, on the
// subagent client (its own key and model when configured), that may change
// only the files the lead assigned to it.

const (
	// leadEditMaxLines is the largest edit the lead may make itself, in
	// changed lines (the larger of lines added and lines removed).
	leadEditMaxLines = 5
	// workerMaxRounds bounds a worker's tool rounds; after that it must
	// report what it did.
	workerMaxRounds = 30
	// maxDelegateFiles caps the files one worker may own.
	maxDelegateFiles = 12
	// maxParallelWorkers caps how many delegate calls of one batch run at
	// once.
	maxParallelWorkers = 3
)

// workerClient is one client workers can run on.
type workerClient struct {
	provider llm.Provider
	own      bool   // not the main client: its usage doesn't calibrate the budget
	label    string // "provider:model", for notices
	model    string // for pricing its usage
}

// SetWorkerProviders adds clients with keys of their own for coding
// workers (config subagent.worker_keys), labelled like the subagent
// client. Parallel workers spread over the subagent client and these, so
// each key stays under its own rate limit. nil removes them.
func (a *Agent) SetWorkerProviders(ps []llm.Provider, label string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.workerExtra = a.workerExtra[:0]
	_, model, _ := strings.Cut(label, ":")
	for i, p := range ps {
		a.workerExtra = append(a.workerExtra, workerClient{provider: p, own: true, label: fmt.Sprintf("%s (worker key %d)", label, i+1), model: model})
	}
	a.workerBusy = make([]int, len(a.workerExtra)+1)
}

// acquireWorkerClient picks the least busy client for a worker: the
// subagent client (index 0) or one with a worker key. release frees it.
func (t *turn) acquireWorkerClient() (c workerClient, release func()) {
	p, own := t.subagentProvider()
	base := workerClient{provider: p, own: own}
	if own {
		base.label = t.a.subagentClient().label
		_, base.model, _ = strings.Cut(base.label, ":")
	}
	a := t.a
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.workerBusy) != len(a.workerExtra)+1 {
		a.workerBusy = make([]int, len(a.workerExtra)+1)
	}
	pick := 0
	for i := 1; i < len(a.workerBusy); i++ {
		if a.workerBusy[i] < a.workerBusy[pick] {
			pick = i
		}
	}
	a.workerBusy[pick]++
	busy := a.workerBusy
	if pick > 0 {
		c = a.workerExtra[pick-1]
	} else {
		c = base
	}
	return c, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if len(a.workerBusy) == len(busy) {
			a.workerBusy[pick]--
		}
	}
}

// fileLocks gives each file to one running worker at a time. A worker
// takes all its files at once or waits, so two workers never deadlock.
type fileLocks struct {
	mu      sync.Mutex
	held    map[string]string // pathKey → tag of the worker holding it
	changed chan struct{}     // closed (and replaced) on every release
}

// acquire takes keys for tag, waiting while another worker holds any of
// them; waiting is called once with the first blocker.
func (l *fileLocks) acquire(ctx context.Context, keys []string, tag string, waiting func(owner, key string)) error {
	notified := false
	for {
		l.mu.Lock()
		if l.held == nil {
			l.held = map[string]string{}
		}
		if l.changed == nil {
			l.changed = make(chan struct{})
		}
		blocker, owner := "", ""
		for _, k := range keys {
			if o, ok := l.held[k]; ok {
				blocker, owner = k, o
				break
			}
		}
		if blocker == "" {
			for _, k := range keys {
				l.held[k] = tag
			}
			l.mu.Unlock()
			return nil
		}
		ch := l.changed
		l.mu.Unlock()
		if !notified && waiting != nil {
			notified = true
			waiting(owner, blocker)
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (l *fileLocks) release(keys []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, k := range keys {
		delete(l.held, k)
	}
	if l.changed != nil {
		close(l.changed)
	}
	l.changed = make(chan struct{})
}

// SetLeadMode toggles lead mode (applies from the next turn).
func (a *Agent) SetLeadMode(on bool) { a.leadMode.Store(on) }

// LeadMode reports whether lead mode is on.
func (a *Agent) LeadMode() bool { return a.leadMode.Load() }

// SetWorkersAsk chooses how workers are approved. By default (false) a
// worker's edits to the files it owns and its check command run without
// asking, whatever the permission mode: the lead chose both, the files are
// checkpointed, and destructive commands still ask. Anything else a worker
// does follows the permission mode. true makes workers follow the
// permission mode for everything.
func (a *Agent) SetWorkersAsk(on bool) { a.workersAsk.Store(on) }

// leadDirective is sent as a trailing note on every request in lead mode,
// like planDirective, so toggling it keeps the prompt prefix cacheable.
const leadDirective = `# Lead mode (active)
You are the tech lead. Coding workers write the code; you plan, delegate and verify.
- Investigate just enough to split the task (repo_map, find_symbol, search_regex, explore). Don't read whole files you won't edit.
- Hand each piece of work to a worker with delegate: one focused goal, the exact files it may change, pointers to the code it needs (path:line, symbol names, the signatures to follow), and a check command that proves it works. A worker has not seen this conversation: the task must stand on its own.
- Independent pieces can be separate delegate calls in the same response: they run in parallel (up to 3). Give parallel workers different files; a worker whose files another one holds waits until that one finishes.
- When pieces depend on each other, delegate the shared part first (types, interfaces, signatures), then the parts that use it.
- Verify every result: read the diff in the worker's report, and run the build or tests yourself. If something is wrong, delegate a fix with the failure output and what to change. After two failed fixes of the same piece, stop and tell the user what is blocking.
- You may make tiny edits yourself (at most 5 changed lines, e.g. a typo, an import, a constant). Larger edits are refused: delegate them.
- Finish with a short summary for the user: what changed, how you verified it, and anything left open.`

// delegateDefinition is the lead's tool for handing work to a worker.
func delegateDefinition() llm.Tool {
	return llm.Tool{
		Name: "delegate",
		Description: "Hand one coding task to a worker subagent, which writes the code and returns a report with the diff of its files. " +
			"The worker starts with a fresh context and has not seen this conversation, so make the task self-contained: the goal, the exact files it may create or change, pointers to the relevant code (path:line, symbols, signatures to follow) and how to check the result. " +
			"It can only change the files you list. Verify its work before relying on it.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"task": map[string]any{
					"type":        "string",
					"description": "What to implement or fix, and the expected behaviour. Self-contained.",
				},
				"files": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "The files the worker may create or change (workspace-relative paths). It cannot write anywhere else.",
				},
				"context": map[string]any{
					"type":        "string",
					"description": "Pointers the worker needs: path:line, symbol names, signatures and conventions to follow, pitfalls. Point at code rather than pasting it.",
				},
				"check": map[string]any{
					"type":        "string",
					"description": "A command that shows the work is done, e.g. go test ./internal/agent -run TestFoo. The worker runs it before reporting.",
				},
			},
			"required": []string{"task", "files"},
		},
	}
}

// workerPrompt is a worker's system prompt. Its report goes to the lead,
// not to the user.
const workerPrompt = `You are a coding worker inside aig, a coding agent. The tech lead gave you one task. Do it, check it, and report back.

# Rules
- You may only create or change the files listed under "Files you own". Writes to other files are refused; if the task truly needs another file changed, say so in your report instead.
- Read only what you need: read_file with symbol ("Type.Method") or a line range, find_symbol, search_regex. Don't read whole large files.
- Follow the conventions of the surrounding code. Make the smallest change that does the task well; don't refactor beyond it.
- Make edits with edit_file or multi_edit; use write_file only for new files.
- Run the check command when one is given (run_command), fix what fails, and run it again. Don't start background jobs.
- You cannot ask anyone anything. If something is ambiguous, choose the most reasonable reading and say so in the report.

# Report
Your report is read by the lead, who will also see the diff of your files, so don't repeat the code:
- First line: done, partly done, or blocked.
- What you changed and why, in a few lines.
- The check you ran and its result (pass/fail, with the key error lines if it failed).
- Anything you assumed, could not do, or think the lead should look at.
Keep it under 200 words.`

const workerLimitMsg = "You have reached the step limit. Do not call more tools: write your report now, and say what is unfinished."

// workerScope is what a worker may write.
type workerScope struct {
	owned map[string]string // pathKey → path as the lead gave it (made absolute)
	// check is the lead's check command; with trust set, it and the
	// worker's edits to owned files run without asking.
	check string
	trust bool
}

// trusted reports whether the worker's owned-file edits skip approval
// (false on a nil scope: not a worker).
func (s *workerScope) trusted() bool { return s != nil && s.trust }

// trustedCommand reports whether call is the worker running its check:
// the lead's check command exactly, or the project checks.
func (s *workerScope) trustedCommand(call llm.ToolCall) bool {
	if !s.trusted() {
		return false
	}
	if call.Name == "run_checks" {
		return true
	}
	if bg, _ := call.Args["background"].(bool); bg {
		return false
	}
	cmd, _ := call.Args["command"].(string)
	return s.check != "" && strings.TrimSpace(cmd) == s.check
}

// pathKey normalizes a path for ownership comparisons.
func pathKey(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		p = strings.ToLower(p)
	}
	return p
}

func (s *workerScope) owns(path string) bool {
	_, ok := s.owned[pathKey(path)]
	return ok
}

// workerAllowed reports whether a worker may call the named tool (approval
// still applies to writes and commands).
func workerAllowed(name string, args map[string]any) (bool, string) {
	switch name {
	case "explore", "delegate", "todo_write", "job", moreToolsName:
		return false, "Workers can't use " + name + "."
	case "run_command":
		if bg, _ := args["background"].(bool); bg {
			return false, "Workers can't start background jobs: run the command in the foreground."
		}
		return true, ""
	case "run_checks":
		return true, ""
	}
	risk, ok := tools.RiskOf(name)
	if !ok {
		return false, "Workers can't use " + name + "."
	}
	switch risk {
	case tools.RiskRead, tools.RiskWrite:
		return true, ""
	}
	return false, "Workers can only read files, edit their own files and run commands."
}

// workerDefs are a worker's tools: local reads, file edits and commands.
func (t *turn) workerDefs() []llm.Tool {
	a := t.a
	defs := append(tools.Definitions(), a.indexDefs()...)
	if len(a.projectChecks.Checks) > 0 {
		defs = append(defs, tools.RunChecksDefinition(a.projectChecks))
	}
	if !a.outputs.empty() {
		defs = append(defs, readOutputDefinition())
	}
	lean := a.Lean()
	var out []llm.Tool
	for _, d := range defs {
		if ok, _ := workerAllowed(d.Name, nil); !ok {
			continue
		}
		if lean {
			if _, optional := optionalTools[d.Name]; optional && d.Name != "repo_map" {
				continue
			}
			d = shortenTool(d)
		}
		out = append(out, d)
	}
	return out
}

// stringList reads an array-of-strings argument (a lone string counts).
func stringList(v any) []string {
	var out []string
	switch x := v.(type) {
	case string:
		if s := strings.TrimSpace(x); s != "" {
			out = append(out, s)
		}
	case []any:
		for _, e := range x {
			if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case []string:
		for _, s := range x {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// fileState is an owned file's content before or after the worker ran.
type fileState struct {
	content string
	exists  bool
}

func readState(path string) fileState {
	data, err := os.ReadFile(path)
	if err != nil {
		return fileState{}
	}
	return fileState{content: string(data), exists: true}
}

// delegate runs a coding worker on one task and returns its report with
// the diff of the files it owns.
func (t *turn) delegate(ctx context.Context, call llm.ToolCall) outcome {
	a := t.a
	task, _ := call.Args["task"].(string)
	task = strings.TrimSpace(task)
	if task == "" {
		return outcome{err: fmt.Errorf("delegate: missing 'task' argument")}
	}
	files := stringList(call.Args["files"])
	if len(files) == 0 {
		return outcome{err: fmt.Errorf("delegate: list the files the worker may change in 'files'")}
	}
	if len(files) > maxDelegateFiles {
		return outcome{err: fmt.Errorf("delegate: %d files is too many for one worker (max %d): split the task", len(files), maxDelegateFiles)}
	}

	// Resolve and check ownership: every file inside the workspace.
	scope := &workerScope{owned: map[string]string{}}
	var paths []string // absolute, in the lead's order, deduplicated
	for _, f := range files {
		p := f
		if !filepath.IsAbs(p) && a.workspaceRoot != "" {
			p = filepath.Join(a.workspaceRoot, p)
		}
		if a.workspaceRoot == "" || !workspace.IsInside(a.workspaceRoot, p) {
			return outcome{err: fmt.Errorf("delegate: %s is outside the workspace; workers may only change workspace files", f)}
		}
		k := pathKey(p)
		if _, dup := scope.owned[k]; dup {
			continue
		}
		scope.owned[k] = p
		paths = append(paths, p)
	}

	var brief strings.Builder
	brief.WriteString("# Task\n" + task + "\n\n# Files you own\n")
	for _, p := range paths {
		brief.WriteString("- " + a.relPath(p) + "\n")
	}
	if c, _ := call.Args["context"].(string); strings.TrimSpace(c) != "" {
		brief.WriteString("\n# Context from the lead\n" + strings.TrimSpace(c) + "\n")
	}
	check, _ := call.Args["check"].(string)
	check = strings.TrimSpace(check)
	if check != "" {
		brief.WriteString("\n# Check\nRun this exact command before reporting: " + check + "\n")
	}
	scope.check = check
	scope.trust = !a.workersAsk.Load()

	tag := subagentTag(ctx, "worker")
	t.emit(ToolStartEvent{Call: call, Auto: true})

	keys := make([]string, 0, len(paths))
	for _, p := range paths {
		keys = append(keys, pathKey(p))
	}
	err := a.locks.acquire(ctx, keys, tag, func(owner, key string) {
		t.emit(NoticeEvent{Level: NoticeInfo, Text: fmt.Sprintf("  ↳ %s: waiting for %s, which is changing %s", tag, owner, a.relPath(scope.owned[key]))})
	})
	if err != nil {
		return outcome{err: fmt.Errorf("delegate: aborted by user")}
	}
	defer a.locks.release(keys)

	client, releaseClient := t.acquireWorkerClient()
	defer releaseClient()
	if client.own {
		t.emit(NoticeEvent{Level: NoticeInfo, Text: "  ↳ " + tag + " on " + client.label})
	}

	before := make([]fileState, len(paths))
	for i, p := range paths {
		before[i] = readState(p)
	}
	// One checkpoint covers the lead's turn, the workers' writes included.
	t.ensureCheckpoint()

	ch := make(chan Event, 64)
	sub := &turn{
		a:            a,
		provider:     client.provider,
		ownProvider:  client.own,
		subModel:     client.model,
		contextBlock: a.contextBlockSnapshot(),
		history: []llm.Message{
			{Role: llm.RoleSystem, Content: workerPrompt},
			{Role: llm.RoleUser, Content: brief.String()},
		},
		ch:           ch,
		sub:          true,
		worker:       scope,
		checkpointed: true,
		maxRounds:    workerMaxRounds,
		limitMsg:     workerLimitMsg,
	}
	sub.toolDefs = sub.workerDefs()

	type result struct {
		report       string
		rounds, uses int
		err          error
	}
	done := make(chan result, 1)
	go func() {
		defer close(ch)
		rep, rounds, uses, err := sub.runSub(ctx)
		done <- result{rep, rounds, uses, err}
	}()
	for ev := range ch {
		switch e := ev.(type) {
		case ToolStartEvent:
			t.emit(NoticeEvent{Level: NoticeInfo, Text: "  ↳ " + tag + ": " + describeCall(e.Call)})
		case UsageEvent:
			t.emit(e)
		case NoticeEvent:
			if strings.HasPrefix(e.Text, "📌") {
				continue
			}
			e.Text = "  ↳ " + tag + ": " + e.Text
			t.emit(e)
		case ApprovalEvent:
			// The user approves a worker's writes and commands like the
			// lead's own (per the permission mode).
			e.Req.Title = tag + " · " + e.Req.Title
			t.emit(e)
		}
	}
	res := <-done

	changes := t.workerChanges(paths, before)
	if res.err != nil {
		if ctx.Err() != nil {
			return outcome{err: fmt.Errorf("delegate: aborted by user%s", changes)}
		}
		return outcome{err: fmt.Errorf("delegate: worker failed: %w%s", res.err, changes)}
	}
	report := strings.TrimSpace(res.report)
	if report == "" {
		report = "(the worker returned no report)"
	}
	return outcome{result: fmt.Sprintf("Worker report:\n%s%s\n\n(worker: %d tool calls in %d rounds. Verify before relying on it: run the build or tests.)",
		report, changes, res.uses, res.rounds)}
}

// workerChanges describes what changed in the owned files, with a diff
// capped to the window.
func (t *turn) workerChanges(paths []string, before []fileState) string {
	var list, diffs strings.Builder
	changed := 0
	for i, p := range paths {
		after := readState(p)
		rel := t.a.relPath(p)
		b := before[i]
		switch {
		case !b.exists && !after.exists:
			fmt.Fprintf(&list, "- %s: not created\n", rel)
			continue
		case b.exists && !after.exists:
			fmt.Fprintf(&list, "- %s: deleted\n", rel)
			changed++
			continue
		case b.exists == after.exists && b.content == after.content:
			fmt.Fprintf(&list, "- %s: unchanged\n", rel)
			continue
		}
		changed++
		d := unifiedDiff(b.content, after.content)
		add, del := diffCounts(d)
		if !b.exists {
			fmt.Fprintf(&list, "- %s: created (%d lines)\n", rel, add)
		} else {
			fmt.Fprintf(&list, "- %s: +%d −%d\n", rel, add, del)
		}
		fmt.Fprintf(&diffs, "--- %s\n%s\n", rel, d)
	}
	out := "\n\nFiles:\n" + strings.TrimRight(list.String(), "\n")
	if changed == 0 {
		return out + "\n(no changes)"
	}
	limit := t.a.toolLimits().ReadBytes
	d := diffs.String()
	if len(d) > limit {
		d = tools.TruncateUTF8(d, limit) + "\n… (diff truncated: read the files for the rest)"
	}
	return out + "\n\nDiff:\n" + strings.TrimRight(d, "\n")
}

// relPath shows p relative to the workspace when it is inside it.
func (a *Agent) relPath(p string) string {
	if a.workspaceRoot != "" {
		if r, err := filepath.Rel(a.workspaceRoot, p); err == nil && !strings.HasPrefix(r, "..") {
			return filepath.ToSlash(r)
		}
	}
	return p
}

// leadEditTooLarge reports whether a lead's own write is over the tiny
// edit limit, with the size.
func leadEditTooLarge(original, content string) (bool, int) {
	add, del := diffCounts(unifiedDiff(original, content))
	n := max(add, del)
	return n > leadEditMaxLines, n
}

// diffCounts counts added and removed lines in a unifiedDiff result.
func diffCounts(d string) (add, del int) {
	for _, l := range strings.Split(d, "\n") {
		switch {
		case strings.HasPrefix(l, "+"):
			add++
		case strings.HasPrefix(l, "-"):
			del++
		}
	}
	return add, del
}

// unifiedDiff is a line diff of a and b in hunks with 2 lines of context:
// "@@ -l,n +l,n @@" headers, then " ", "-" and "+" lines.
func unifiedDiff(a, b string) string {
	if a == b {
		return ""
	}
	al, bl := splitLines(a), splitLines(b)
	ops := diffOps(al, bl)

	const ctxLines = 2
	var out strings.Builder
	// Group ops into hunks: changes plus up to ctxLines of context around
	// them, merging hunks whose context would touch.
	type span struct{ lo, hi int } // op indexes [lo, hi)
	var spans []span
	for i := 0; i < len(ops); i++ {
		if ops[i].kind == ' ' {
			continue
		}
		lo := max(i-ctxLines, 0)
		j := i
		for j < len(ops) {
			if ops[j].kind != ' ' {
				j++
				continue
			}
			k := j
			for k < len(ops) && ops[k].kind == ' ' {
				k++
			}
			if k < len(ops) && k-j <= 2*ctxLines {
				j = k
				continue
			}
			break
		}
		hi := min(j+ctxLines, len(ops))
		spans = append(spans, span{lo, hi})
		i = hi - 1
	}
	for _, s := range spans {
		aStart, bStart := ops[s.lo].ai, ops[s.lo].bi
		var an, bn int
		var body strings.Builder
		for _, o := range ops[s.lo:s.hi] {
			switch o.kind {
			case ' ':
				an++
				bn++
				body.WriteString(" " + al[o.ai] + "\n")
			case '-':
				an++
				body.WriteString("-" + al[o.ai] + "\n")
			case '+':
				bn++
				body.WriteString("+" + bl[o.bi] + "\n")
			}
		}
		fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n%s", aStart+1, an, bStart+1, bn, body.String())
	}
	return strings.TrimRight(out.String(), "\n")
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// diffOp is one line of an edit script: kind ' ' (both), '-' (a only) or
// '+' (b only); ai and bi are the line indexes in a and b where it sits.
type diffOp struct {
	kind   byte
	ai, bi int
}

// maxLCSCells bounds the LCS table; beyond it the middle of the two texts
// is reported as one replaced block.
const maxLCSCells = 4_000_000

// diffOps returns an edit script from a to b: common prefix and suffix
// are trimmed, and the middle is diffed by longest common subsequence.
func diffOps(a, b []string) []diffOp {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	var ops []diffOp
	for i := 0; i < pre; i++ {
		ops = append(ops, diffOp{' ', i, i})
	}
	ma, mb := a[pre:len(a)-suf], b[pre:len(b)-suf]
	n, m := len(ma), len(mb)
	if n*m > maxLCSCells {
		for i := 0; i < n; i++ {
			ops = append(ops, diffOp{'-', pre + i, pre})
		}
		for j := 0; j < m; j++ {
			ops = append(ops, diffOp{'+', pre + n, pre + j})
		}
	} else {
		// lcs[i][j] = LCS length of ma[i:] and mb[j:].
		lcs := make([][]int32, n+1)
		for i := range lcs {
			lcs[i] = make([]int32, m+1)
		}
		for i := n - 1; i >= 0; i-- {
			for j := m - 1; j >= 0; j-- {
				if ma[i] == mb[j] {
					lcs[i][j] = lcs[i+1][j+1] + 1
				} else {
					lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
				}
			}
		}
		i, j := 0, 0
		for i < n || j < m {
			switch {
			case i < n && j < m && ma[i] == mb[j]:
				ops = append(ops, diffOp{' ', pre + i, pre + j})
				i++
				j++
			case i < n && (j == m || lcs[i+1][j] >= lcs[i][j+1]):
				ops = append(ops, diffOp{'-', pre + i, pre + j})
				i++
			default:
				ops = append(ops, diffOp{'+', pre + i, pre + j})
				j++
			}
		}
	}
	for k := 0; k < suf; k++ {
		ops = append(ops, diffOp{' ', len(a) - suf + k, len(b) - suf + k})
	}
	return ops
}

// ownedList names a worker's files, for refusals.
func (s *workerScope) ownedList(a *Agent) string {
	var names []string
	for _, p := range s.owned {
		names = append(names, a.relPath(p))
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}
