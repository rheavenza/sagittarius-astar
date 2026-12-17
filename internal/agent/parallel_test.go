package agent

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

func TestParallelReadsKeepOrderAndSeeEarlierWrites(t *testing.T) {
	root := t.TempDir()
	a1 := filepath.Join(root, "a.txt")
	b1 := filepath.Join(root, "b.txt")
	os.WriteFile(a1, []byte("old a\n"), 0o644)
	os.WriteFile(b1, []byte("b\n"), 0o644)
	read := func(id, path string) llm.ToolCall {
		return llm.ToolCall{ID: id, Name: "read_file", Args: map[string]any{"path": path}}
	}
	p := &fakeProvider{replies: []reply{
		{calls: []llm.ToolCall{
			read("r1", a1),
			read("r2", b1),
			{ID: "s1", Name: "search_regex", Args: map[string]any{"pattern": "old", "dir": root}},
			{ID: "w1", Name: "write_file", Args: map[string]any{"path": a1, "content": "new a\n"}},
			read("r3", a1),
		}},
		{tokens: []string{"done"}},
	}}
	a := New(Options{Provider: p, WorkspaceRoot: root})
	evs, msgs := collect(t, a.Run(context.Background(), user("go")), nil)
	if d := done(t, evs); d.Err != nil {
		t.Fatal(d.Err)
	}
	assertAllCallsAnswered(t, msgs)

	var ids []string
	results := map[string]string{}
	for _, m := range msgs {
		if m.Role == llm.RoleTool {
			ids = append(ids, m.ToolCallID)
			results[m.ToolCallID] = m.Content
		}
	}
	if strings.Join(ids, ",") != "r1,r2,s1,w1,r3" {
		t.Fatalf("results out of order: %v", ids)
	}
	if !strings.Contains(results["r1"], "old a") || !strings.Contains(results["r2"], "b") || !strings.Contains(results["s1"], "a.txt") {
		t.Fatalf("prefetched results wrong: %q", results)
	}
	if !strings.Contains(results["r3"], "new a") {
		t.Fatalf("a read after a write saw stale content: %q", results["r3"])
	}

	var starts []string
	for _, ev := range evs {
		if s, ok := ev.(ToolStartEvent); ok {
			starts = append(starts, s.Call.ID)
		}
	}
	if strings.Join(starts, ",") != "r1,r2,s1,w1,r3" {
		t.Fatalf("start events out of order: %v", starts)
	}
}

func TestParallelReadsSkipCallsNeedingApproval(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "x.txt")
	os.WriteFile(outside, []byte("x\n"), 0o644)
	in := filepath.Join(root, "in.txt")
	os.WriteFile(in, []byte("in\n"), 0o644)
	a := New(Options{Provider: &fakeProvider{}, WorkspaceRoot: root})
	tr := &turn{a: a}
	calls := []llm.ToolCall{
		{ID: "1", Name: "read_file", Args: map[string]any{"path": in}},
		{ID: "2", Name: "read_file", Args: map[string]any{"path": outside}},
		{ID: "3", Name: "read_file", Args: map[string]any{"path": in}},
	}
	reads, wait := tr.startParallelReads(context.Background(), calls)
	defer wait()
	if reads != nil {
		t.Fatalf("only one read before the approval-needing call; want no prefetch, got %d", len(reads))
	}
}
