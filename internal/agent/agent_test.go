package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/tools"
	openai "github.com/sashabaranov/go-openai"
	"google.golang.org/genai"
)

// ── fake provider ────────────────────────────────────────────────────────────

type reply struct {
	tokens    []string
	calls     []llm.ToolCall
	reasoning string
	err       error
	block     bool // wait for ctx cancellation
	usage     llm.Usage
}

type fakeProvider struct {
	mu       sync.Mutex
	replies  []reply
	requests [][]llm.Message
	toolSets [][]string // tool names offered with each request
}

func (f *fakeProvider) StreamChat(ctx context.Context, msgs []llm.Message, defs []llm.Tool, ch chan<- string) ([]llm.ToolCall, string, error) {
	defer close(ch)
	f.mu.Lock()
	f.requests = append(f.requests, append([]llm.Message(nil), msgs...))
	var names []string
	for _, d := range defs {
		names = append(names, d.Name)
	}
	f.toolSets = append(f.toolSets, names)
	if len(f.replies) == 0 {
		f.mu.Unlock()
		return nil, "", nil
	}
	r := f.replies[0]
	f.replies = f.replies[1:]
	f.mu.Unlock()

	if r.block {
		<-ctx.Done()
		return nil, "", ctx.Err()
	}
	for _, tok := range r.tokens {
		ch <- tok
	}
	llm.ReportUsage(ctx, r.usage)
	return r.calls, r.reasoning, r.err
}

// ── harness ──────────────────────────────────────────────────────────────────

// collect drains events, answering approvals with answer (nil = approve).
func collect(t *testing.T, events <-chan Event, answer func(*ApprovalRequest)) ([]Event, []llm.Message) {
	t.Helper()
	var all []Event
	var msgs []llm.Message
	timeout := time.After(10 * time.Second)
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return all, msgs
			}
			all = append(all, ev)
			switch e := ev.(type) {
			case MessageEvent:
				msgs = append(msgs, e.Msg)
			case ApprovalEvent:
				if answer != nil {
					answer(e.Req)
				} else {
					e.Req.Approve("")
				}
			}
		case <-timeout:
			t.Fatal("turn did not finish")
		}
	}
}

func done(t *testing.T, evs []Event) DoneEvent {
	t.Helper()
	d, ok := evs[len(evs)-1].(DoneEvent)
	if !ok {
		t.Fatalf("last event is %T, want DoneEvent", evs[len(evs)-1])
	}
	return d
}

// assertAllCallsAnswered checks the invariant providers rely on.
func assertAllCallsAnswered(t *testing.T, msgs []llm.Message) {
	t.Helper()
	answered := map[string]bool{}
	for _, m := range msgs {
		if m.Role == llm.RoleTool {
			answered[m.ToolCallID] = true
		}
	}
	for _, m := range msgs {
		for _, c := range m.ToolCalls {
			if !answered[c.ID] {
				t.Errorf("tool call %s (%s) has no result", c.ID, c.Name)
			}
		}
	}
}

func user(s string) []llm.Message {
	return []llm.Message{{Role: llm.RoleSystem, Content: "sys"}, {Role: llm.RoleUser, Content: s}}
}

// ── tests ────────────────────────────────────────────────────────────────────

func TestTextAnswerWithInlineReasoning(t *testing.T) {
	p := &fakeProvider{replies: []reply{{tokens: []string{"<thi", "nk>hmm</think>Hel", "lo"}}}}
	a := New(Options{Provider: p, ContextBlock: "# Environment\n- x"})
	evs, msgs := collect(t, a.Run(context.Background(), user("hi")), nil)

	if d := done(t, evs); d.Err != nil || d.Aborted {
		t.Fatalf("unexpected done: %+v", d)
	}
	if len(msgs) != 1 || msgs[0].Content != "Hello" || msgs[0].ReasoningContent != "hmm" {
		t.Fatalf("assistant message = %+v", msgs)
	}
	// Context block goes to the provider but not into history.
	if !strings.Contains(p.requests[0][0].Content, "# Environment") {
		t.Error("context block not sent")
	}
}

func TestToolLoopReadThenAnswer(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a.txt")
	os.WriteFile(f, []byte("secret-value\n"), 0o644)

	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{{ID: "1", Name: "read_file", Args: map[string]any{"path": f}}}},
		{tokens: []string{"done"}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: dir})
	evs, msgs := collect(t, a.Run(context.Background(), user("read it")), func(r *ApprovalRequest) {
		t.Fatalf("read inside workspace must not ask: %+v", r)
	})
	done(t, evs)

	if len(msgs) != 3 || msgs[1].Role != llm.RoleTool || !strings.Contains(msgs[1].Content, "secret-value") {
		t.Fatalf("history = %+v", msgs)
	}
	// Second request includes the tool result.
	last := p.requests[1][len(p.requests[1])-1]
	if last.Role != llm.RoleTool || last.ToolCallID != "1" {
		t.Fatalf("tool result not sent back: %+v", last)
	}
}

func TestCommandApprovalDenyAndEdit(t *testing.T) {
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{
			{ID: "1", Name: "run_command", Args: map[string]any{"command": "echo original"}},
			{ID: "2", Name: "run_command", Args: map[string]any{"command": "echo second"}},
		}},
		{tokens: []string{"ok"}},
	}}
	a := New(Options{Provider: p})
	n := 0
	evs, msgs := collect(t, a.Run(context.Background(), user("go")), func(r *ApprovalRequest) {
		if r.Kind != ApproveCommand {
			t.Fatalf("unexpected approval kind %v", r.Kind)
		}
		n++
		if n == 1 {
			r.Approve("echo edited")
		} else {
			r.Deny()
		}
	})
	done(t, evs)
	assertAllCallsAnswered(t, msgs)

	if !strings.Contains(msgs[1].Content, "edited") || !strings.Contains(msgs[1].Content, "user edited the command") {
		t.Errorf("edited command not run/reported: %q", msgs[1].Content)
	}
	if msgs[0].ToolCalls[0].Args["command"] != "echo original" {
		t.Error("history must keep the model's original call")
	}
	if !strings.Contains(msgs[2].Content, "skipped by user") {
		t.Errorf("denied command result = %q", msgs[2].Content)
	}
}

func TestCancelDuringApprovalAnswersEverything(t *testing.T) {
	p := &fakeProvider{replies: []reply{{calls: []llm.ToolCall{
		{ID: "1", Name: "run_command", Args: map[string]any{"command": "echo a"}},
		{ID: "2", Name: "read_file", Args: map[string]any{"path": "x"}},
	}}}}
	a := New(Options{Provider: p})
	ctx, cancel := context.WithCancel(context.Background())
	evs, msgs := collect(t, a.Run(ctx, user("go")), func(r *ApprovalRequest) { cancel() })

	if d := done(t, evs); !d.Aborted {
		t.Fatalf("expected aborted, got %+v", d)
	}
	assertAllCallsAnswered(t, msgs)
	if len(p.requests) != 1 {
		t.Error("model must not be called again after abort")
	}
}

func TestCancelWhileStreaming(t *testing.T) {
	p := &fakeProvider{replies: []reply{{block: true}}}
	a := New(Options{Provider: p})
	ctx, cancel := context.WithCancel(context.Background())
	ch := a.Run(ctx, user("go"))
	time.AfterFunc(50*time.Millisecond, cancel)
	evs, msgs := collect(t, ch, nil)
	if d := done(t, evs); !d.Aborted || len(msgs) != 0 {
		t.Fatalf("done=%+v msgs=%v", d, msgs)
	}
}

func TestSameCallLoopBreaker(t *testing.T) {
	same := llm.ToolCall{Name: "list_directory", Args: map[string]any{"path": "."}}
	call := func(id string) llm.ToolCall { c := same; c.ID = id; return c }
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{call("1")}},
		{calls: []llm.ToolCall{call("2")}},
		{calls: []llm.ToolCall{call("3"), call("4")}},
		{tokens: []string{"giving up"}},
	}}
	dir := t.TempDir()
	a := New(Options{Provider: p, WorkspaceRoot: dir})
	t.Chdir(dir)
	evs, msgs := collect(t, a.Run(context.Background(), user("go")), nil)
	done(t, evs)
	assertAllCallsAnswered(t, msgs)

	var notices, notes int
	for _, e := range evs {
		if _, ok := e.(NoticeEvent); ok {
			notices++
		}
	}
	for _, m := range msgs {
		if m.Role == llm.RoleSystem && strings.Contains(m.Content, "Loop breaker") {
			notes++
		}
	}
	if notices != 1 || notes != 1 {
		t.Fatalf("expected one breaker notice and note, got %d/%d", notices, notes)
	}
}

func TestErrorLoopBreaker(t *testing.T) {
	bad := func(id string) llm.ToolCall {
		return llm.ToolCall{ID: id, Name: "read_file", Args: map[string]any{"path": "missing-" + id}}
	}
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{bad("1"), bad("2"), bad("3"), bad("4")}},
		{tokens: []string{"ok"}},
	}}
	dir := t.TempDir()
	t.Chdir(dir)
	a := New(Options{Provider: p, WorkspaceRoot: dir})
	evs, msgs := collect(t, a.Run(context.Background(), user("go")), nil)
	done(t, evs)
	assertAllCallsAnswered(t, msgs)
	if !strings.Contains(msgs[4].Content, "loop breaker") {
		t.Fatalf("4th call should be skipped by the breaker: %q", msgs[4].Content)
	}
}

func TestWriteAsksInDefaultMode(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "x.json")
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{{ID: "1", Name: "write_file", Args: map[string]any{"path": f, "content": `{"a":1}`}}}},
		{tokens: []string{"written"}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: dir})
	asked := false
	evs, msgs := collect(t, a.Run(context.Background(), user("write")), func(r *ApprovalRequest) {
		asked = true
		if r.Kind != ApproveWrite || r.Write == nil || r.Write.Path != f {
			t.Fatalf("bad write approval: %+v", r)
		}
		r.Approve("")
	})
	done(t, evs)
	if !asked {
		t.Fatal("writes must ask in the default mode")
	}
	if b, _ := os.ReadFile(f); string(b) != `{"a":1}` {
		t.Fatalf("file not written: %q", b)
	}
	if !strings.Contains(msgs[1].Content, "Post-edit check (JSON): OK") {
		t.Errorf("post-edit check missing: %q", msgs[1].Content)
	}
}

func TestOutsideWorkspaceReadAsksAndCanBeDenied(t *testing.T) {
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{{ID: "1", Name: "read_file", Args: map[string]any{"path": "/etc/hostname"}}}},
		{tokens: []string{"ok"}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: t.TempDir()})
	evs, msgs := collect(t, a.Run(context.Background(), user("go")), func(r *ApprovalRequest) {
		if r.Kind != ApproveTool {
			t.Fatalf("kind = %v", r.Kind)
		}
		r.Deny()
	})
	done(t, evs)
	if !strings.Contains(msgs[1].Content, "denied") {
		t.Fatalf("denied read result = %q", msgs[1].Content)
	}
}

func TestStreamErrorReported(t *testing.T) {
	p := &fakeProvider{replies: []reply{{err: context.DeadlineExceeded}}}
	evs, _ := collect(t, New(Options{Provider: p}).Run(context.Background(), user("x")), nil)
	if d := done(t, evs); d.Err == nil {
		t.Fatal("expected error")
	}
}

func TestWithContextBlock(t *testing.T) {
	h := []llm.Message{{Role: llm.RoleSystem, Content: "persona"}, {Role: llm.RoleUser, Content: "hi"}}
	out := WithContextBlock(h, "# Environment")
	if out[0].Content != "persona\n\n# Environment" || h[0].Content != "persona" {
		t.Fatalf("got %q (original %q)", out[0].Content, h[0].Content)
	}
	if out = WithContextBlock(h[1:], "# Env"); out[0].Role != llm.RoleSystem || len(out) != 2 {
		t.Fatalf("expected a new system message: %+v", out)
	}
}

// ── checkpoints & plan mode ──────────────────────────────────────────────────

type fakeCheckpointer struct {
	mu      sync.Mutex
	labels  []string
	records []string
}

func (f *fakeCheckpointer) Checkpoint(label string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.labels = append(f.labels, label)
	return nil
}

func (f *fakeCheckpointer) RecordWrite(path, _ string, _ bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.records = append(f.records, path)
}

func TestCheckpointOncePerTurnBeforeFirstChange(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a.txt")
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{{ID: "r", Name: "read_file", Args: map[string]any{"path": f}}}}, // no checkpoint for reads
		{calls: []llm.ToolCall{
			{ID: "w", Name: "write_file", Args: map[string]any{"path": f, "content": "x"}},
			{ID: "c", Name: "run_command", Args: map[string]any{"command": "true"}},
		}},
		{tokens: []string{"done"}},
	}}
	cp := &fakeCheckpointer{}
	a := New(Options{Provider: p, WorkspaceRoot: dir, Checkpoints: cp})
	evs, _ := collect(t, a.Run(context.Background(), user("change a.txt please")), nil)
	done(t, evs)

	if len(cp.labels) != 1 || cp.labels[0] != "change a.txt please" {
		t.Fatalf("checkpoints = %v, want exactly one labelled with the user message", cp.labels)
	}
	if len(cp.records) != 1 || cp.records[0] != f {
		t.Fatalf("recorded writes = %v", cp.records)
	}
}

func TestNoCheckpointForReadOnlyTurn(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{{ID: "1", Name: "list_directory", Args: map[string]any{}}}},
		{tokens: []string{"ok"}},
	}}
	cp := &fakeCheckpointer{}
	evs, _ := collect(t, New(Options{Provider: p, WorkspaceRoot: dir, Checkpoints: cp}).Run(context.Background(), user("look")), nil)
	done(t, evs)
	if len(cp.labels) != 0 {
		t.Fatalf("read-only turn must not checkpoint: %v", cp.labels)
	}
}

// recordingProvider captures the tool definitions offered to the model.
type recordingProvider struct {
	fakeProvider
	defs [][]string
}

func (r *recordingProvider) StreamChat(ctx context.Context, msgs []llm.Message, defs []llm.Tool, ch chan<- string) ([]llm.ToolCall, string, error) {
	var names []string
	for _, d := range defs {
		names = append(names, d.Name)
	}
	r.mu.Lock()
	r.defs = append(r.defs, names)
	r.mu.Unlock()
	return r.fakeProvider.StreamChat(ctx, msgs, defs, ch)
}

func TestPlanModeBlocksChangesAndOffersOnlyReadTools(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "a.txt")
	p := &recordingProvider{fakeProvider: fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{
			{ID: "w", Name: "write_file", Args: map[string]any{"path": f, "content": "x"}},
			{ID: "c", Name: "run_command", Args: map[string]any{"command": "touch " + f}},
		}},
		{tokens: []string{"1. Edit a.txt\n2. Run tests"}},
	}}}
	cp := &fakeCheckpointer{}
	a := New(Options{Provider: p, WorkspaceRoot: dir, Checkpoints: cp})
	a.SetPlanMode(true)
	evs, msgs := collect(t, a.Run(context.Background(), user("plan it")), func(r *ApprovalRequest) {
		t.Fatalf("plan mode must not ask for approvals: %+v", r)
	})
	done(t, evs)
	assertAllCallsAnswered(t, msgs)

	if _, err := os.Stat(f); !os.IsNotExist(err) {
		t.Fatal("plan mode allowed a change")
	}
	for _, m := range msgs[1:3] {
		if !strings.Contains(m.Content, "Plan mode is active") {
			t.Errorf("blocked call result = %q", m.Content)
		}
	}
	for _, name := range p.defs[0] {
		if r, _ := toolsRisk(name); r != "read" && r != "network" {
			t.Errorf("plan mode offered %s", name)
		}
	}
	req := p.requests[0]
	if last := req[len(req)-1]; last.Role != llm.RoleSystem || !strings.Contains(last.Content, "Plan mode (active)") {
		t.Error("plan directive not sent as the trailing note")
	}
	if strings.Contains(req[0].Content, "Plan mode") {
		t.Error("plan directive must not change the system prompt (prompt cache)")
	}
	if len(cp.labels) != 0 {
		t.Error("plan mode must not checkpoint")
	}

	// Leaving plan mode restores the full toolset.
	a.SetPlanMode(false)
	p.replies = []reply{{tokens: []string{"ok"}}}
	collect(t, a.Run(context.Background(), user("go")), nil)
	if len(p.defs[len(p.defs)-1]) <= len(p.defs[0]) {
		t.Error("full toolset not restored after plan mode")
	}
}

func toolsRisk(name string) (string, bool) {
	r, ok := tools.RiskOf(name)
	return r.String(), ok
}

func TestAcceptEditsModeWritesInsideWorkspaceWithoutAsking(t *testing.T) {
	dir := t.TempDir()
	inside := filepath.Join(dir, "in.txt")
	outside := filepath.Join(t.TempDir(), "out.txt")
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{
			{ID: "1", Name: "write_file", Args: map[string]any{"path": inside, "content": "a"}},
			{ID: "2", Name: "write_file", Args: map[string]any{"path": outside, "content": "b"}},
			{ID: "3", Name: "run_command", Args: map[string]any{"command": "true"}},
		}},
		{tokens: []string{"ok"}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: dir})
	a.SetMode(ModeAcceptEdits)
	var asked []string
	evs, _ := collect(t, a.Run(context.Background(), user("go")), func(r *ApprovalRequest) {
		asked = append(asked, r.Call.ID)
		r.Approve("")
	})
	done(t, evs)
	if strings.Join(asked, ",") != "2,3" {
		t.Fatalf("asked for %v, want only the outside write (2) and the command (3)", asked)
	}
}

func TestAutoModeStillAsksForDestructiveCommands(t *testing.T) {
	dir := t.TempDir()
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{
			{ID: "1", Name: "run_command", Args: map[string]any{"command": "echo safe"}},
			{ID: "2", Name: "run_command", Args: map[string]any{"command": "rm -rf " + filepath.Join(dir, "nothing")}},
			{ID: "3", Name: "write_file", Args: map[string]any{"path": filepath.Join(dir, "f.txt"), "content": "x"}},
		}},
		{tokens: []string{"ok"}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: dir})
	a.SetMode(ModeAuto)
	var asked []*ApprovalRequest
	evs, _ := collect(t, a.Run(context.Background(), user("go")), func(r *ApprovalRequest) {
		asked = append(asked, r)
		r.Deny()
	})
	done(t, evs)
	if len(asked) != 1 || asked[0].Call.ID != "2" || !strings.Contains(asked[0].Title, "destructive") {
		t.Fatalf("auto mode should ask only for rm -rf, asked: %+v", asked)
	}
	if !a.AutoApprove() {
		t.Error("AutoApprove should report true in auto mode")
	}
}

func TestAutoModeAsksBeforeReusingCachedSudoPassword(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sudo is not used on Windows")
	}
	// No graphical session: sudo goes through aig's cached password.
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	dir := t.TempDir()
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{{ID: "1", Name: "run_command", Args: map[string]any{"command": "sudo true"}}}},
		{tokens: []string{"ok"}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: dir})
	a.SetMode(ModeAuto)
	a.setSudoPassword("hunter2")
	var asked []*ApprovalRequest
	evs, msgs := collect(t, a.Run(context.Background(), user("go")), func(r *ApprovalRequest) {
		asked = append(asked, r)
		r.Deny()
	})
	done(t, evs)
	assertAllCallsAnswered(t, msgs)
	if len(asked) != 1 || asked[0].Kind != ApproveCommand || !strings.Contains(asked[0].Title, "sudo") {
		t.Fatalf("auto mode should confirm a sudo command that reuses the cached password, asked: %+v", asked)
	}
}

func TestAutoModeAsksBeforeFetchingPrivateAddresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<p>router admin</p>"))
	}))
	defer srv.Close()
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{{ID: "1", Name: "web_fetch", Args: map[string]any{"url": srv.URL}}}},
		{tokens: []string{"ok"}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: t.TempDir()})
	a.SetMode(ModeAuto)
	var asked []*ApprovalRequest
	evs, msgs := collect(t, a.Run(context.Background(), user("go")), func(r *ApprovalRequest) {
		asked = append(asked, r)
		r.Approve("")
	})
	done(t, evs)
	if len(asked) != 1 || !strings.Contains(asked[0].Title, "private address") {
		t.Fatalf("auto mode should confirm a fetch to %s, asked: %+v", srv.URL, asked)
	}
	var result string
	for _, m := range msgs {
		if m.Role == llm.RoleTool {
			result = m.Content
		}
	}
	if !strings.Contains(result, "router admin") {
		t.Fatalf("approved private fetch should run, got %q", result)
	}
}

func TestTransientProviderErrorIsRetried(t *testing.T) {
	old, oldRate := retryDelay, rateLimitDelay
	retryDelay = func(int) time.Duration { return time.Millisecond }
	rateLimitDelay = func(int) time.Duration { return time.Millisecond }
	defer func() { retryDelay, rateLimitDelay = old, oldRate }()

	p := &fakeProvider{replies: []reply{
		{err: genai.APIError{Code: 429, Message: "quota"}},
		{err: genai.APIError{Code: 503}},
		{tokens: []string{"ok"}},
	}}
	a := New(Options{Provider: p})
	evs, msgs := collect(t, a.Run(context.Background(), user("hi")), nil)
	if d := done(t, evs); d.Err != nil {
		t.Fatalf("turn should succeed after retries: %v", d.Err)
	}
	if len(p.requests) != 3 {
		t.Fatalf("requests = %d, want 3", len(p.requests))
	}
	notices := 0
	for _, ev := range evs {
		if n, ok := ev.(NoticeEvent); ok && strings.Contains(n.Text, "retrying") {
			notices++
		}
	}
	if notices != 2 {
		t.Errorf("retry notices = %d, want 2", notices)
	}
	if len(msgs) != 1 || msgs[0].Content != "ok" {
		t.Errorf("messages = %+v", msgs)
	}
}

func TestProviderErrorNotRetriedWhenPermanentOrAfterOutput(t *testing.T) {
	old := retryDelay
	retryDelay = func(int) time.Duration { return time.Millisecond }
	defer func() { retryDelay = old }()

	for name, r := range map[string]reply{
		"client error":         {err: genai.APIError{Code: 400}},
		"after streamed text":  {tokens: []string{"partial"}, err: genai.APIError{Code: 503}},
		"gives up after limit": {err: genai.APIError{Code: 503}},
	} {
		t.Run(name, func(t *testing.T) {
			replies := []reply{r}
			if name == "gives up after limit" {
				replies = []reply{r, r, r, r, {tokens: []string{"never"}}}
			}
			p := &fakeProvider{replies: replies}
			a := New(Options{Provider: p})
			evs, _ := collect(t, a.Run(context.Background(), user("hi")), nil)
			if d := done(t, evs); d.Err == nil {
				t.Fatal("turn should fail")
			}
			want := 1
			if name == "gives up after limit" {
				want = 1 + maxStreamRetries
			}
			if len(p.requests) != want {
				t.Fatalf("requests = %d, want %d", len(p.requests), want)
			}
		})
	}
}

func TestRateLimitIsRetriedLonger(t *testing.T) {
	old, oldRate := retryDelay, rateLimitDelay
	var rateWaits []int
	retryDelay = func(int) time.Duration { t.Error("a 429 used the short retry schedule"); return time.Millisecond }
	rateLimitDelay = func(n int) time.Duration { rateWaits = append(rateWaits, n); return time.Millisecond }
	defer func() { retryDelay, rateLimitDelay = old, oldRate }()

	// NIM's 429, as the OpenAI-compatible client wraps it.
	nim429 := fmt.Errorf("nim: failed to create stream: %w", &openai.RequestError{HTTPStatusCode: 429, HTTPStatus: "429 Too Many Requests"})
	var replies []reply
	for range maxRateLimitRetries {
		replies = append(replies, reply{err: nim429})
	}
	replies = append(replies, reply{tokens: []string{"ok"}})
	p := &fakeProvider{replies: replies}
	evs, _ := collect(t, New(Options{Provider: p}).Run(context.Background(), user("hi")), nil)
	if d := done(t, evs); d.Err != nil {
		t.Fatalf("turn should succeed after %d rate-limit retries: %v", maxRateLimitRetries, d.Err)
	}
	if len(rateWaits) != maxRateLimitRetries || rateWaits[0] != 0 || rateWaits[len(rateWaits)-1] != maxRateLimitRetries-1 {
		t.Errorf("rate-limit waits = %v", rateWaits)
	}

	// One more 429 than that fails the turn.
	replies = nil
	for range maxRateLimitRetries + 1 {
		replies = append(replies, reply{err: nim429})
	}
	p = &fakeProvider{replies: replies}
	evs, _ = collect(t, New(Options{Provider: p}).Run(context.Background(), user("hi")), nil)
	if d := done(t, evs); d.Err == nil || len(p.requests) != maxRateLimitRetries+1 {
		t.Errorf("err = %v, requests = %d", d.Err, len(p.requests))
	}
}

func TestRateLimitDelaySchedule(t *testing.T) {
	for n, want := range []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second, time.Minute, time.Minute} {
		if d := rateLimitDelay(n); d < want || d > want*5/4 {
			t.Errorf("rateLimitDelay(%d) = %s, want %s + up to 25%%", n, d, want)
		}
	}
}

func TestParseMode(t *testing.T) {
	for in, want := range map[string]Mode{"ask": ModeDefault, "edits": ModeAcceptEdits, "accept-edits": ModeAcceptEdits, "AUTO": ModeAuto, "yolo": ModeAuto} {
		if got, ok := ParseMode(in); !ok || got != want {
			t.Errorf("ParseMode(%q) = %v, %v", in, got, ok)
		}
	}
	if _, ok := ParseMode("bogus"); ok {
		t.Error("bogus mode accepted")
	}
}

func TestRunChecks(t *testing.T) {
	dir := t.TempDir()
	checks := tools.ProjectChecks{Root: dir, Checks: []tools.ProjectCheck{
		{Name: "ok", Command: "echo fine"},
		{Name: "fail", Command: "echo broken; exit 1"},
	}}
	call := func(args map[string]any) []reply {
		return []reply{{calls: []llm.ToolCall{{ID: "1", Name: "run_checks", Args: args}}}, {tokens: []string{"done"}}}
	}

	t.Run("asks in default mode and reports failures", func(t *testing.T) {
		p := &fakeProvider{replies: call(map[string]any{})}
		a := New(Options{Provider: p, ProjectChecks: checks})
		asked := 0
		evs, msgs := collect(t, a.Run(context.Background(), user("check")), func(r *ApprovalRequest) {
			asked++
			if r.Kind != ApproveTool || !strings.Contains(r.Command, "fail: echo broken") {
				t.Errorf("approval = %+v", r)
			}
			r.Approve("")
		})
		done(t, evs)
		if asked != 1 {
			t.Errorf("asked %d times, want once for all checks", asked)
		}
		if !strings.Contains(msgs[1].Content, "1 of 2 checks FAILED") || !strings.Contains(msgs[1].Content, "broken") {
			t.Errorf("result = %q", msgs[1].Content)
		}
	})

	t.Run("auto mode runs a subset without asking", func(t *testing.T) {
		p := &fakeProvider{replies: call(map[string]any{"names": []any{"ok"}})}
		a := New(Options{Provider: p, ProjectChecks: checks})
		a.SetMode(ModeAuto)
		evs, msgs := collect(t, a.Run(context.Background(), user("check")), func(r *ApprovalRequest) {
			t.Fatalf("auto mode asked: %+v", r)
		})
		done(t, evs)
		if !strings.Contains(msgs[1].Content, "All 1 checks passed") {
			t.Errorf("result = %q", msgs[1].Content)
		}
	})

	t.Run("destructive check still asks in auto mode", func(t *testing.T) {
		bad := tools.ProjectChecks{Root: dir, Checks: []tools.ProjectCheck{{Name: "clean", Command: "git clean -fdx"}}}
		p := &fakeProvider{replies: call(map[string]any{})}
		a := New(Options{Provider: p, ProjectChecks: bad})
		a.SetMode(ModeAuto)
		evs, msgs := collect(t, a.Run(context.Background(), user("check")), func(r *ApprovalRequest) { r.Deny() })
		done(t, evs)
		if !strings.Contains(msgs[1].Content, "skipped by user") {
			t.Errorf("result = %q", msgs[1].Content)
		}
	})

	t.Run("unknown name is an error", func(t *testing.T) {
		p := &fakeProvider{replies: call(map[string]any{"names": []any{"nope"}})}
		a := New(Options{Provider: p, ProjectChecks: checks})
		evs, msgs := collect(t, a.Run(context.Background(), user("check")), nil)
		done(t, evs)
		if !strings.Contains(msgs[1].Content, "unknown check") {
			t.Errorf("result = %q", msgs[1].Content)
		}
	})

	t.Run("blocked in plan mode", func(t *testing.T) {
		p := &fakeProvider{replies: call(map[string]any{})}
		a := New(Options{Provider: p, ProjectChecks: checks})
		a.SetPlanMode(true)
		evs, msgs := collect(t, a.Run(context.Background(), user("check")), nil)
		done(t, evs)
		if !strings.Contains(msgs[1].Content, "Plan mode is active") {
			t.Errorf("result = %q", msgs[1].Content)
		}
	})
}

// "Always allow" never covers private-network fetches or reads outside the
// workspace, even if the tool name was allowed.
func TestAllowToolKeepsAskingForPrivateFetchAndOutsideReads(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{
			{ID: "1", Name: "web_fetch", Args: map[string]any{"url": srv.URL}},
			{ID: "2", Name: "read_file", Args: map[string]any{"path": outside}},
		}},
		{tokens: []string{"ok"}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: t.TempDir()})
	a.AllowTool("web_fetch")
	a.AllowTool("read_file")
	var asked []*ApprovalRequest
	evs, msgs := collect(t, a.Run(context.Background(), user("go")), func(r *ApprovalRequest) {
		asked = append(asked, r)
		r.Deny()
	})
	done(t, evs)
	assertAllCallsAnswered(t, msgs)
	if len(asked) != 2 {
		t.Fatalf("both calls should still ask, asked %d", len(asked))
	}
	for _, r := range asked {
		if r.Allowable {
			t.Errorf("%s must not offer always-allow", r.Call.Name)
		}
	}
	a.ResetAllowedTools()
	if a.ToolAllowed("web_fetch") {
		t.Error("ResetAllowedTools kept web_fetch")
	}
}
