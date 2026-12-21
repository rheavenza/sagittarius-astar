package agent

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

func delegateCall(task string, files ...string) llm.ToolCall {
	fs := make([]any, len(files))
	for i, f := range files {
		fs[i] = f
	}
	return llm.ToolCall{ID: "d1", Name: "delegate", Args: map[string]any{
		"task": task, "files": fs, "context": "see util.go:1", "check": "go test ./...",
	}}
}

func toolResults(msgs []llm.Message) []string {
	var out []string
	for _, m := range msgs {
		if m.Role == llm.RoleTool {
			out = append(out, m.Content)
		}
	}
	return out
}

func TestDelegateWorkerEditsOnlyOwnedFiles(t *testing.T) {
	dir := t.TempDir()
	owned := filepath.Join(dir, "util.go")
	other := filepath.Join(dir, "other.go")
	os.WriteFile(owned, []byte("package x\n\nfunc A() int { return 1 }\n"), 0o644)
	os.WriteFile(other, []byte("package x\n"), 0o644)

	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{delegateCall("make A return 2", "util.go")}}, // lead
		{calls: []llm.ToolCall{ // worker
			{ID: "w1", Name: "edit_file", Args: map[string]any{"path": owned, "old_content": "return 1", "new_content": "return 2"}},
			{ID: "w2", Name: "write_file", Args: map[string]any{"path": other, "content": "package y\n"}},
		}},
		{tokens: []string{"done. A returns 2; other.go needs no change."}}, // worker report
		{tokens: []string{"Verified."}},                                    // lead
	}}
	a := New(Options{Provider: p, WorkspaceRoot: dir})
	a.SetLeadMode(true)
	a.SetMode(ModeAcceptEdits)
	evs, msgs := collect(t, a.Run(context.Background(), user("change A")), func(r *ApprovalRequest) {
		t.Fatalf("accept-edits worker write inside the workspace must not ask: %+v", r)
	})
	if d := done(t, evs); d.Err != nil {
		t.Fatal(d.Err)
	}
	assertAllCallsAnswered(t, msgs)

	if b, _ := os.ReadFile(owned); !strings.Contains(string(b), "return 2") {
		t.Errorf("owned file = %q", b)
	}
	if b, _ := os.ReadFile(other); string(b) != "package x\n" {
		t.Errorf("worker changed a file it doesn't own: %q", b)
	}

	// The lead was offered delegate; the worker got edit tools but not
	// delegate or explore.
	if !slices.Contains(p.toolSets[0], "delegate") {
		t.Errorf("lead tools = %v", p.toolSets[0])
	}
	for _, name := range []string{"delegate", "explore", "todo_write"} {
		if slices.Contains(p.toolSets[1], name) {
			t.Errorf("worker was offered %s", name)
		}
	}
	if !slices.Contains(p.toolSets[1], "edit_file") || !slices.Contains(p.toolSets[1], "run_command") {
		t.Errorf("worker tools = %v", p.toolSets[1])
	}

	// The worker got a fresh brief: its prompt, the task, the files, the
	// lead's context and the check.
	brief := p.requests[1]
	if len(brief) != 2 || !strings.Contains(brief[0].Content, "coding worker") {
		t.Fatalf("worker request = %+v", brief)
	}
	for _, want := range []string{"make A return 2", "- util.go", "see util.go:1", "go test ./..."} {
		if !strings.Contains(brief[1].Content, want) {
			t.Errorf("brief misses %q:\n%s", want, brief[1].Content)
		}
	}
	// The refusal told the worker which files it owns.
	workerResults := toolResults(p.requests[2])
	if len(workerResults) != 2 || !strings.Contains(workerResults[1], "You don't own other.go") {
		t.Errorf("worker results = %q", workerResults)
	}

	// The lead's history holds the delegate call and the report with the
	// diff, not the worker's own calls.
	if len(msgs) != 3 {
		t.Fatalf("lead history = %+v", msgs)
	}
	rep := msgs[1].Content
	for _, want := range []string{"Worker report:", "A returns 2", "- util.go: +1 −1", "-func A() int { return 1 }", "+func A() int { return 2 }"} {
		if !strings.Contains(rep, want) {
			t.Errorf("report misses %q:\n%s", want, rep)
		}
	}
	if !strings.Contains(p.requests[0][len(p.requests[0])-1].Content, "Lead mode (active)") {
		t.Error("lead directive not sent")
	}
}

func TestDelegateForwardsWorkerApprovals(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "new.go")
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{delegateCall("create new.go", "new.go")}},
		{calls: []llm.ToolCall{{ID: "w1", Name: "write_file", Args: map[string]any{"path": f, "content": "package x\n"}}}},
		{tokens: []string{"done"}},
		{tokens: []string{"ok"}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: dir})
	a.SetLeadMode(true)
	a.SetWorkersAsk(true)
	var titles []string
	evs, msgs := collect(t, a.Run(context.Background(), user("go")), func(r *ApprovalRequest) {
		titles = append(titles, r.Title)
		r.Approve("")
	})
	done(t, evs)
	if len(titles) != 1 || !strings.HasPrefix(titles[0], "worker · write_file") {
		t.Fatalf("approvals = %q", titles)
	}
	if _, err := os.Stat(f); err != nil {
		t.Fatal("approved worker write was not applied")
	}
	if !strings.Contains(msgs[1].Content, "- new.go: created (1 lines)") {
		t.Errorf("report = %s", msgs[1].Content)
	}
}

func TestLeadMayOnlyMakeTinyEdits(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a.txt")
	os.WriteFile(f, []byte("one\ntwo\nthree\n"), 0o644)
	big := strings.Repeat("line\n", leadEditMaxLines+1)
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{
			{ID: "1", Name: "edit_file", Args: map[string]any{"path": f, "old_content": "two", "new_content": "TWO"}},
			{ID: "2", Name: "edit_file", Args: map[string]any{"path": f, "old_content": "three", "new_content": big}},
		}},
		{tokens: []string{"ok"}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: dir})
	a.SetLeadMode(true)
	a.SetMode(ModeAcceptEdits)
	evs, msgs := collect(t, a.Run(context.Background(), user("go")), nil)
	done(t, evs)
	res := toolResults(msgs)
	if len(res) != 2 || !strings.HasPrefix(res[0], "Successfully wrote") || !strings.Contains(res[1], "Delegate it") {
		t.Fatalf("results = %q", res)
	}
	if b, _ := os.ReadFile(f); string(b) != "one\nTWO\nthree\n" {
		t.Errorf("file = %q", b)
	}
}

func TestDelegateRejectsFilesOutsideWorkspace(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "x.go")
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{delegateCall("x", outside)}},
		{tokens: []string{"ok"}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: dir})
	a.SetLeadMode(true)
	evs, msgs := collect(t, a.Run(context.Background(), user("go")), nil)
	done(t, evs)
	if res := toolResults(msgs); len(res) != 1 || !strings.Contains(res[0], "outside the workspace") {
		t.Fatalf("results = %q", res)
	}
	if len(p.requests) != 2 {
		t.Errorf("a worker ran: %d requests", len(p.requests))
	}
}

func TestDelegateOnlyInLeadMode(t *testing.T) {
	dir := t.TempDir()
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{delegateCall("x", "a.go")}},
		{tokens: []string{"ok"}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: dir})
	evs, msgs := collect(t, a.Run(context.Background(), user("go")), nil)
	done(t, evs)
	if slices.Contains(p.toolSets[0], "delegate") {
		t.Error("delegate offered outside lead mode")
	}
	if res := toolResults(msgs); len(res) != 1 || !strings.Contains(res[0], "only available in lead mode") {
		t.Fatalf("results = %q", res)
	}

	// Plan mode wins over lead mode: no delegate, plan directive.
	p2 := &fakeProvider{replies: []reply{{tokens: []string{"plan"}}}}
	a2 := New(Options{Provider: p2, WorkspaceRoot: dir})
	a2.SetLeadMode(true)
	a2.SetPlanMode(true)
	evs, _ = collect(t, a2.Run(context.Background(), user("go")), nil)
	done(t, evs)
	if slices.Contains(p2.toolSets[0], "delegate") {
		t.Error("delegate offered in plan mode")
	}
}

func TestUnifiedDiff(t *testing.T) {
	a := "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n"
	b := "1\nTWO\n3\n4\n5\n6\n7\n8\nNINE\n10\n11\n"
	got := unifiedDiff(a, b)
	want := "@@ -1,4 +1,4 @@\n 1\n-2\n+TWO\n 3\n 4\n" +
		"@@ -7,4 +7,5 @@\n 7\n 8\n-9\n+NINE\n 10\n+11"
	if got != want {
		t.Errorf("diff =\n%s\nwant\n%s", got, want)
	}
	if add, del := diffCounts(got); add != 3 || del != 2 {
		t.Errorf("counts = +%d -%d", add, del)
	}
	if unifiedDiff(a, a) != "" {
		t.Error("equal texts should give an empty diff")
	}
	if d := unifiedDiff("", "x\ny\n"); d != "@@ -1,0 +1,2 @@\n+x\n+y" {
		t.Errorf("new file diff = %q", d)
	}
}

func TestWorkerOwnEditsAndCheckRunWithoutAsking(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a.txt")
	os.WriteFile(f, []byte("old\n"), 0o644)
	call := llm.ToolCall{ID: "d1", Name: "delegate", Args: map[string]any{
		"task": "change a.txt", "files": []any{"a.txt"}, "check": "echo checked",
	}}
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{call}},
		{calls: []llm.ToolCall{
			{ID: "w1", Name: "edit_file", Args: map[string]any{"path": f, "old_content": "old", "new_content": "new"}},
			{ID: "w2", Name: "run_command", Args: map[string]any{"command": "echo checked"}},
			{ID: "w3", Name: "run_command", Args: map[string]any{"command": "echo other"}},
		}},
		{tokens: []string{"done"}},
		{tokens: []string{"ok"}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: dir}) // ask mode
	a.SetLeadMode(true)
	var asked []string
	evs, _ := collect(t, a.Run(context.Background(), user("go")), func(r *ApprovalRequest) {
		asked = append(asked, r.Call.ID)
		r.Deny()
	})
	done(t, evs)
	if strings.Join(asked, ",") != "w3" {
		t.Fatalf("asked for %v, want only the command that isn't the check (w3)", asked)
	}
	if b, _ := os.ReadFile(f); string(b) != "new\n" {
		t.Errorf("file = %q", b)
	}
	res := toolResults(p.requests[2])
	if len(res) != 3 || !strings.Contains(res[1], "checked") {
		t.Errorf("worker results = %q", res)
	}
}

// scriptProvider answers each conversation from its own script, chosen by
// the first user message (a worker's brief names its task; anything else is
// the lead), so parallel workers get the right replies in any order.
type scriptProvider struct {
	mu      sync.Mutex
	scripts map[string][]reply // task marker → replies; "" = lead
	hooks   map[string]func()  // run before a script's first reply
	used    map[string]int
	reqs    int
}

func (s *scriptProvider) StreamChat(ctx context.Context, msgs []llm.Message, defs []llm.Tool, ch chan<- string) ([]llm.ToolCall, string, error) {
	defer close(ch)
	key := ""
	for _, m := range msgs {
		if m.Role == llm.RoleUser {
			for k := range s.scripts {
				if k != "" && strings.Contains(m.Content, "# Task\n"+k) {
					key = k
				}
			}
			break
		}
	}
	s.mu.Lock()
	s.reqs++
	if s.used == nil {
		s.used = map[string]int{}
	}
	n := s.used[key]
	s.used[key]++
	hook := s.hooks[key]
	script := s.scripts[key]
	s.mu.Unlock()
	if n == 0 && hook != nil {
		hook()
	}
	if n >= len(script) {
		return nil, "", nil
	}
	r := script[n]
	for _, tok := range r.tokens {
		ch <- tok
	}
	return r.calls, "", r.err
}

func delegateTo(id, task, file string) llm.ToolCall {
	return llm.ToolCall{ID: id, Name: "delegate", Args: map[string]any{"task": task, "files": []any{file}}}
}

func TestParallelWorkersRunConcurrently(t *testing.T) {
	dir := t.TempDir()
	// Each worker's first request waits until the other has started: only
	// concurrent workers get past it.
	var started sync.WaitGroup
	started.Add(2)
	barrier := func() {
		started.Done()
		ok := make(chan struct{})
		go func() { started.Wait(); close(ok) }()
		select {
		case <-ok:
		case <-time.After(3 * time.Second):
			t.Error("workers did not run in parallel")
		}
	}
	write := func(id, name string) reply {
		return reply{calls: []llm.ToolCall{{ID: id, Name: "write_file", Args: map[string]any{"path": filepath.Join(dir, name), "content": name}}}}
	}
	p := &scriptProvider{
		scripts: map[string][]reply{
			"":      {{calls: []llm.ToolCall{delegateTo("d1", "taskA", "a.go"), delegateTo("d2", "taskB", "b.go")}}, {tokens: []string{"both done"}}},
			"taskA": {write("wa", "a.go"), {tokens: []string{"A done"}}},
			"taskB": {write("wb", "b.go"), {tokens: []string{"B done"}}},
		},
		hooks: map[string]func(){"taskA": barrier, "taskB": barrier},
	}
	a := New(Options{Provider: p, WorkspaceRoot: dir})
	a.SetLeadMode(true)
	evs, msgs := collect(t, a.Run(context.Background(), user("go")), nil)
	if d := done(t, evs); d.Err != nil {
		t.Fatal(d.Err)
	}
	assertAllCallsAnswered(t, msgs)
	res := toolResults(msgs)
	if len(res) != 2 || !strings.Contains(res[0], "A done") || !strings.Contains(res[1], "B done") {
		t.Fatalf("results (in call order) = %q", res)
	}
	var notes []string
	for _, ev := range evs {
		if n, ok := ev.(NoticeEvent); ok {
			notes = append(notes, n.Text)
		}
	}
	for _, want := range []string{"worker 1: write_file", "worker 2: write_file"} {
		if !slices.ContainsFunc(notes, func(s string) bool { return strings.Contains(s, want) }) {
			t.Errorf("no notice %q in %q", want, notes)
		}
	}
}

func TestWorkersOnSameFileTakeTurns(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a.go")
	os.WriteFile(f, []byte("x\n"), 0o644)
	var active, peak atomic.Int32
	enter := func() {
		n := active.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
		active.Add(-1)
	}
	p := &scriptProvider{
		scripts: map[string][]reply{
			"":      {{calls: []llm.ToolCall{delegateTo("d1", "taskA", "a.go"), delegateTo("d2", "taskB", "a.go")}}, {tokens: []string{"ok"}}},
			"taskA": {{tokens: []string{"A done"}}},
			"taskB": {{tokens: []string{"B done"}}},
		},
		hooks: map[string]func(){"taskA": enter, "taskB": enter},
	}
	a := New(Options{Provider: p, WorkspaceRoot: dir})
	a.SetLeadMode(true)
	evs, _ := collect(t, a.Run(context.Background(), user("go")), nil)
	done(t, evs)
	if peak.Load() != 1 {
		t.Errorf("workers on the same file overlapped (peak %d)", peak.Load())
	}
	waited := false
	for _, ev := range evs {
		if n, ok := ev.(NoticeEvent); ok && strings.Contains(n.Text, "waiting for worker") && strings.Contains(n.Text, "a.go") {
			waited = true
		}
	}
	if !waited {
		t.Error("no waiting notice")
	}
}

func TestParallelWorkersAskOneAtATime(t *testing.T) {
	dir := t.TempDir()
	write := func(id, name string) reply {
		return reply{calls: []llm.ToolCall{{ID: id, Name: "write_file", Args: map[string]any{"path": filepath.Join(dir, name), "content": name}}}}
	}
	p := &scriptProvider{scripts: map[string][]reply{
		"":      {{calls: []llm.ToolCall{delegateTo("d1", "taskA", "a.go"), delegateTo("d2", "taskB", "b.go")}}, {tokens: []string{"ok"}}},
		"taskA": {write("wa", "a.go"), {tokens: []string{"A"}}},
		"taskB": {write("wb", "b.go"), {tokens: []string{"B"}}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: dir})
	a.SetLeadMode(true)
	a.SetWorkersAsk(true)
	var pending atomic.Int32
	var titles []string
	evs, _ := collect(t, a.Run(context.Background(), user("go")), func(r *ApprovalRequest) {
		if pending.Add(1) > 1 {
			t.Error("two approval requests at once")
		}
		titles = append(titles, r.Title)
		go func() {
			time.Sleep(30 * time.Millisecond)
			pending.Add(-1)
			r.Approve("")
		}()
	})
	done(t, evs)
	if len(titles) != 2 {
		t.Fatalf("approvals = %q", titles)
	}
	slices.Sort(titles)
	if !strings.HasPrefix(titles[0], "worker 1 · ") || !strings.HasPrefix(titles[1], "worker 2 · ") {
		t.Errorf("titles = %q", titles)
	}
}

func TestWorkersSpreadOverWorkerKeys(t *testing.T) {
	dir := t.TempDir()
	lead := &scriptProvider{scripts: map[string][]reply{
		"": {{calls: []llm.ToolCall{delegateTo("d1", "taskA", "a.go"), delegateTo("d2", "taskB", "b.go")}}, {tokens: []string{"ok"}}},
	}}
	var started sync.WaitGroup
	started.Add(2)
	hold := func() { started.Done(); started.Wait() } // both busy at once
	mk := func() *scriptProvider {
		return &scriptProvider{
			scripts: map[string][]reply{"taskA": {{tokens: []string{"A"}}}, "taskB": {{tokens: []string{"B"}}}},
			hooks:   map[string]func(){"taskA": hold, "taskB": hold},
		}
	}
	sub, extra := mk(), mk()
	a := New(Options{Provider: lead, WorkspaceRoot: dir})
	a.SetLeadMode(true)
	a.SetSubagentProvider(sub, "nim:m", nil)
	a.SetWorkerProviders([]llm.Provider{extra}, "nim:m")
	evs, _ := collect(t, a.Run(context.Background(), user("go")), nil)
	done(t, evs)
	if sub.reqs != 1 || extra.reqs != 1 {
		t.Errorf("requests: subagent key %d, worker key %d; want one worker on each", sub.reqs, extra.reqs)
	}
}

func TestFileLocks(t *testing.T) {
	var l fileLocks
	ctx := context.Background()
	if err := l.acquire(ctx, []string{"a", "b"}, "w1", nil); err != nil {
		t.Fatal(err)
	}
	if err := l.acquire(ctx, []string{"c"}, "w2", nil); err != nil {
		t.Fatal("disjoint files must not wait")
	}
	got := make(chan string, 1)
	go func() {
		owner := ""
		l.acquire(ctx, []string{"b", "d"}, "w3", func(o, _ string) { owner = o })
		got <- owner
	}()
	select {
	case <-got:
		t.Fatal("acquired a held file")
	case <-time.After(30 * time.Millisecond):
	}
	l.release([]string{"a", "b"})
	select {
	case o := <-got:
		if o != "w1" {
			t.Errorf("waited for %q", o)
		}
	case <-time.After(time.Second):
		t.Fatal("not woken by release")
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := l.acquire(cctx, []string{"d"}, "w4", nil); err == nil {
		t.Error("cancelled acquire of a held file succeeded")
	}
}
