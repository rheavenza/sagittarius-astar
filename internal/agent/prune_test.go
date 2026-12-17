package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

func toolTurn(id, name string, args map[string]any, result string) []llm.Message {
	return []llm.Message{
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: id, Name: name, Args: args}}},
		{Role: llm.RoleTool, ToolCallID: id, ToolName: name, Content: result},
	}
}

func TestPruneHistorySupersedesAndMasks(t *testing.T) {
	big := strings.Repeat("x", 4000)
	var h []llm.Message
	h = append(h, llm.Message{Role: llm.RoleSystem, Content: "sys"})
	h = append(h, llm.Message{Role: llm.RoleUser, Content: "turn 1"})
	h = append(h, toolTurn("r1", "read_file", map[string]any{"path": "a.go"}, "A1"+big)...)    // edited later → superseded
	h = append(h, toolTurn("r2", "read_file", map[string]any{"path": "b.go"}, "B1"+big)...)    // re-read later → superseded
	h = append(h, toolTurn("s1", "search_regex", map[string]any{"pattern": "x"}, "S1"+big)...) // old → masked
	h = append(h, toolTurn("e1", "explore", map[string]any{"question": "q"}, "E1"+big)...)     // explore kept
	h = append(h, toolTurn("w1", "edit_file", map[string]any{"path": "./a.go"}, "ok")...)
	h = append(h, llm.Message{Role: llm.RoleUser, Content: "turn 2"})
	h = append(h, llm.Message{Role: llm.RoleUser, Content: "turn 3"})
	h = append(h, toolTurn("r3", "read_file", map[string]any{"path": "b.go"}, "B2"+big)...) // recent, kept
	h = append(h, toolTurn("s2", "search_regex", map[string]any{"pattern": "y"}, "S2"+big)...)

	out, sup, mask := pruneHistory(h, 0)
	if sup != 2 || mask != 1 {
		t.Fatalf("superseded %d, masked %d; want 2, 1", sup, mask)
	}
	if !strings.HasPrefix(out[3].Content, supersededPrefix) || !strings.Contains(out[3].Content, "edited later") {
		t.Errorf("a.go read: %.120s", out[3].Content)
	}
	if !strings.HasPrefix(out[5].Content, supersededPrefix) || !strings.Contains(out[5].Content, "repeated later") {
		t.Errorf("b.go read: %.120s", out[5].Content)
	}
	if !strings.HasPrefix(out[7].Content, elidedPrefix) || !strings.Contains(out[7].Content, `search_regex x`) {
		t.Errorf("old search: %.160s", out[7].Content)
	}
	if !strings.HasPrefix(out[9].Content, "E1") || !strings.HasPrefix(out[15].Content, "B2") || !strings.HasPrefix(out[17].Content, "S2") {
		t.Error("explore or recent outputs were changed")
	}
	if !strings.HasPrefix(h[3].Content, "A1") {
		t.Error("input history was modified")
	}

	// Under the target nothing is masked; identical re-reads still go.
	_, sup, mask = pruneHistory(h, 1<<30)
	if sup != 2 || mask != 0 {
		t.Fatalf("with room: superseded %d, masked %d", sup, mask)
	}
}

func TestRunPrunesOldOutputBeforeCompacting(t *testing.T) {
	big := strings.Repeat("y", 3000)
	h := []llm.Message{{Role: llm.RoleSystem, Content: "sys"}, {Role: llm.RoleUser, Content: "one"}}
	h = append(h, toolTurn("s1", "search_regex", map[string]any{"pattern": "a"}, big)...)
	h = append(h, toolTurn("s2", "search_regex", map[string]any{"pattern": "b"}, big)...)
	h = append(h, llm.Message{Role: llm.RoleAssistant, Content: "found"},
		llm.Message{Role: llm.RoleUser, Content: "two"}, llm.Message{Role: llm.RoleAssistant, Content: "ok"},
		llm.Message{Role: llm.RoleUser, Content: "three"})

	p := &fakeProvider{replies: []reply{{tokens: []string{"answer"}}}}
	// ~1.6k tokens of history in a 2.6k window: past pruneAt, under compactAt.
	a := New(Options{Provider: p, MaxContextTokens: 2600})
	evs, _ := collect(t, a.Run(context.Background(), h), nil)
	if d := done(t, evs); d.Err != nil {
		t.Fatal(d.Err)
	}
	if len(p.requests) != 1 {
		t.Fatalf("%d requests: pruning should have avoided a summary request", len(p.requests))
	}
	pruned := false
	for _, ev := range evs {
		if e, ok := ev.(HistoryEvent); ok && e.Reason == "pruned" {
			pruned = true
		}
	}
	sent := p.requests[0]
	if !pruned || !strings.HasPrefix(sent[3].Content, elidedPrefix) {
		t.Fatalf("pruned=%v, first output sent as %.80q", pruned, sent[3].Content)
	}
}
