//go:build !windows

package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/sandbox"
)

func TestBackgroundCommandAndJobTool(t *testing.T) {
	defer sandbox.StopAllJobs()
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{{ID: "c1", Name: "run_command", Args: map[string]any{"command": "echo ready; sleep 30", "background": true}}}},
		{calls: []llm.ToolCall{{ID: "j1", Name: "job", Args: map[string]any{"action": "list"}}}},
		{calls: []llm.ToolCall{{ID: "j2", Name: "job", Args: map[string]any{"action": "stop", "id": "job-1"}}}},
		{tokens: []string{"done"}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: t.TempDir()})
	var asked []string
	evs, msgs := collect(t, a.Run(context.Background(), user("start the server")), func(r *ApprovalRequest) {
		asked = append(asked, r.Title)
		r.Approve("")
	})
	if d := done(t, evs); d.Err != nil {
		t.Fatal(d.Err)
	}
	if len(asked) != 1 || asked[0] != "run_command in the background" {
		t.Fatalf("approvals = %v", asked)
	}
	res := map[string]string{}
	for _, m := range msgs {
		if m.Role == llm.RoleTool {
			res[m.ToolCallID] = m.Content
		}
	}
	if !strings.Contains(res["c1"], "Started background job job-1") || !strings.Contains(res["c1"], "ready") || !strings.Contains(res["c1"], "[job-1 running for") {
		t.Fatalf("start: %s", res["c1"])
	}
	if !strings.Contains(res["j1"], "job-1  running") {
		t.Fatalf("list: %s", res["j1"])
	}
	if !strings.Contains(res["j2"], "[job-1 stopped after") {
		t.Fatalf("stop: %s", res["j2"])
	}
	// The job tool is offered once a job exists.
	has := func(names []string) bool {
		for _, n := range names {
			if n == "job" {
				return true
			}
		}
		return false
	}
	if has(p.toolSets[0]) || !has(p.toolSets[1]) {
		t.Fatalf("tool sets: %v / %v", p.toolSets[0], p.toolSets[1])
	}
}

func TestBackgroundSudoRefused(t *testing.T) {
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{{ID: "c1", Name: "run_command", Args: map[string]any{"command": "sudo whoami", "background": true}}}},
		{tokens: []string{"ok"}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: t.TempDir()})
	_, msgs := collect(t, a.Run(context.Background(), user("go")), func(r *ApprovalRequest) { t.Fatalf("asked: %+v", r) })
	if !strings.Contains(msgs[1].Content, "can't use sudo") {
		t.Fatalf("result: %s", msgs[1].Content)
	}
}
