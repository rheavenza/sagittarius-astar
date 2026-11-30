package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/clitorhea/sagittarius-astar.git/internal/agent"
	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

// trimmed is output() with trailing padding removed from every line.
func trimmed(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return strings.Join(lines, "\n") + "\n"
}

func TestDescribeTool(t *testing.T) {
	d := newDriver(t, nil)
	root := d.m.agentRootForTest()
	cases := []struct {
		call llm.ToolCall
		want string
	}{
		{llm.ToolCall{Name: "read_file", Args: map[string]any{"path": filepath.Join(root, "a", "b.go"), "start_line": 10.0, "end_line": 40.0}}, "📖 read a/b.go:10-40"},
		{llm.ToolCall{Name: "read_file", Args: map[string]any{"path": "/etc/os-release"}}, "📖 read /etc/os-release"},
		{llm.ToolCall{Name: "search_regex", Args: map[string]any{"pattern": "func main", "file_glob": "*.go"}}, `🔍 search "func main" (*.go)`},
		{llm.ToolCall{Name: "find_files", Args: map[string]any{"pattern": "**/*.md", "dir": filepath.Join(root, "docs")}}, "🔍 find **/*.md in docs"},
		{llm.ToolCall{Name: "web_fetch", Args: map[string]any{"url": "https://example.com/a/b/?q=1"}}, "🌐 fetch example.com/a/b"},
		{llm.ToolCall{Name: "web_search", Args: map[string]any{"query": "bubbletea windows"}}, `🌐 search the web for "bubbletea windows"`},
		{llm.ToolCall{Name: "mcp__github__list_issues"}, "🔌 github › list_issues"},
		{llm.ToolCall{Name: "list_directory", Args: map[string]any{}}, "📂 list ."},
		{llm.ToolCall{Name: "search_regex", Args: map[string]any{"pattern": "x", "dir": root}}, `🔍 search "x"`},
	}
	for _, c := range cases {
		if runtime.GOOS == "windows" && strings.Contains(c.want, "/etc") {
			continue
		}
		icon, desc := d.m.describeTool(c.call)
		if got := icon + " " + desc; got != c.want {
			t.Errorf("%s: got %q, want %q", c.call.Name, got, c.want)
		}
	}
}

func TestReadToolShowsOneLine(t *testing.T) {
	d := newDriver(t, nil)
	p := filepath.Join(d.m.agentRootForTest(), "x.txt")
	if err := os.WriteFile(p, []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d.m.agent.SetProvider(&fakeProvider{replies: []scripted{
		{calls: []llm.ToolCall{{ID: "r", Name: "read_file", Args: map[string]any{"path": p}}}},
		{tokens: []string{"ok"}},
	}})
	d.submit("read")
	d.runUntil("idle", idle)
	out := output(d.m)
	if !strings.Contains(out, "📖 read x.txt") || strings.Contains(out, "Tool read_file done") {
		t.Errorf("read tool output:\n%s", out)
	}
}

func TestLongCommandOutputCollapsesAndExpands(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses seq")
	}
	d := newDriver(t, &fakeProvider{replies: []scripted{
		{calls: []llm.ToolCall{{ID: "c", Name: "run_command", Args: map[string]any{"command": "seq 1 100"}}}},
		{tokens: []string{"ok"}},
	}})
	d.m.agent.SetMode(agent.ModeAuto)
	d.submit("count")
	d.runUntil("idle", idle)
	out := trimmed(output(d.m))
	if !strings.Contains(out, "earlier lines hidden · Ctrl+O to expand") {
		t.Fatalf("not collapsed:\n%s", out)
	}
	if !strings.Contains(out, "│ 100") || strings.Contains(out, "│ 1\n") {
		t.Errorf("collapsed view should keep only the last %d lines:\n%s", collapsedTail, out)
	}

	d.send(tea.KeyMsg{Type: tea.KeyCtrlO})
	out = trimmed(output(d.m))
	if strings.Contains(out, "hidden") || !strings.Contains(out, "│ 1\n") {
		t.Errorf("Ctrl+O should show everything:\n%s", out)
	}
	d.send(tea.KeyMsg{Type: tea.KeyCtrlO})
	if !strings.Contains(output(d.m), "earlier lines hidden") {
		t.Error("second Ctrl+O should collapse again")
	}
}

func TestExploreOutputKeepsHead(t *testing.T) {
	d := newDriver(t, nil)
	var lines []string
	for i := 1; i <= 30; i++ {
		lines = append(lines, fmt.Sprintf("finding %d", i))
	}
	out := d.m.outputBlock(execResultStyle, "explore", strings.Join(lines, "\n"))
	plain := trimmed(reANSI.ReplaceAllString(out, ""))
	if !strings.Contains(plain, "finding 1\n") || strings.Contains(plain, "finding 30") || !strings.Contains(plain, "⋯ 15 more lines") {
		t.Errorf("explore collapse:\n%s", plain)
	}
}
