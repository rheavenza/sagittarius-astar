package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

func todoArgs(items ...string) map[string]any {
	var list []any
	for i := 0; i+1 < len(items); i += 2 {
		list = append(list, map[string]any{"content": items[i], "status": items[i+1]})
	}
	return map[string]any{"todos": list}
}

func TestTodoWriteRunsAndIsOffered(t *testing.T) {
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{{ID: "t1", Name: "todo_write", Args: todoArgs("read code", "done", "add flag", "in_progress", "tests", "pending")}}},
		{tokens: []string{"ok"}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: t.TempDir()})
	evs, msgs := collect(t, a.Run(context.Background(), user("go")), func(r *ApprovalRequest) { t.Fatalf("todo_write asked: %+v", r) })
	if d := done(t, evs); d.Err != nil {
		t.Fatal(d.Err)
	}
	want := "Todo list updated (1/3 done):\n[x] read code\n[~] add flag\n[ ] tests"
	if msgs[1].Content != want {
		t.Fatalf("result = %q", msgs[1].Content)
	}
	found := false
	for _, n := range p.toolSets[0] {
		found = found || n == "todo_write"
	}
	if !found {
		t.Fatalf("todo_write not offered: %v", p.toolSets[0])
	}
	if got := TodoSummary(todoArgs("a", "done", "b", "in_progress")); got != "1/2 done · now: b" {
		t.Errorf("summary = %q", got)
	}
	if _, err := parseTodos(todoArgs("a", "maybe")); err == nil {
		t.Error("bad status accepted")
	}
}

func TestCompactionKeepsTodoList(t *testing.T) {
	h := longHistory(4, 1200)
	// The todo call happens in the oldest turn, which gets summarized.
	h = append(h[:3:3], append([]llm.Message{
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "t1", Name: "todo_write", Args: todoArgs("step one", "done", "step two", "in_progress")}}},
		{Role: llm.RoleTool, ToolCallID: "t1", ToolName: "todo_write", Content: "Todo list updated"},
		{Role: llm.RoleAssistant, Content: "working"},
	}, h[3:]...)...)

	p := &fakeProvider{replies: []reply{{tokens: []string{"SUMMARY"}}, {tokens: []string{"final"}}}}
	a := New(Options{Provider: p, MaxContextTokens: 2000})
	evs, _ := collect(t, a.Run(context.Background(), h), nil)
	if d := done(t, evs); d.Err != nil {
		t.Fatal(d.Err)
	}
	main := p.requests[1]
	if !strings.HasPrefix(main[1].Content, CompactedPrefix) || !strings.HasSuffix(main[1].Content, todoMarker+"[x] step one\n[~] step two") {
		t.Fatalf("summary message = %q", main[1].Content)
	}
	for _, m := range main[2:] {
		for _, c := range m.ToolCalls {
			if c.Name == "todo_write" {
				t.Fatal("the todo call was expected to be summarized away")
			}
		}
	}
	// A later compaction still finds the list in the summary.
	if got := currentTodos(main); got != "[x] step one\n[~] step two" {
		t.Errorf("currentTodos = %q", got)
	}
}

func TestExploreCannotWriteTodos(t *testing.T) {
	a := New(Options{Provider: &fakeProvider{}, WorkspaceRoot: t.TempDir()})
	tr := &turn{a: a, sub: true}
	out := tr.execute(context.Background(), llm.ToolCall{ID: "x", Name: "todo_write", Args: todoArgs("a", "pending")})
	if !out.denied {
		t.Fatalf("subagent todo_write not denied: %+v", out)
	}
}
