package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/clitorhea/sagittarius-astar.git/internal/agent"
	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

func runeKey(r rune) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}} }

func writeTurn(t *testing.T, d *driver, name string) string {
	t.Helper()
	target := filepath.Join(d.m.agentRootForTest(), name)
	d.m.agent.SetProvider(&fakeProvider{replies: []scripted{
		{calls: []llm.ToolCall{{ID: "w1", Name: "write_file", Args: map[string]any{"path": target, "content": "data\n"}}}},
		{tokens: []string{"done"}},
	}})
	d.submit("write " + name)
	d.runUntil("write approval", func(m Model) bool { return m.appState == stateConfirmingWrite })
	return target
}

func TestApprovalSingleKeys(t *testing.T) {
	d := newDriver(t, nil)

	// Typing other keys does nothing; "n" rejects.
	target := writeTurn(t, d, "n.txt")
	d.send(runeKey('x'))
	if d.m.appState != stateConfirmingWrite {
		t.Fatal("an unrelated key answered the approval")
	}
	d.send(runeKey('n'))
	d.runUntil("turn done", idle)
	if _, err := os.Stat(target); err == nil {
		t.Fatal("'n' applied the write")
	}

	// "y" applies.
	target = writeTurn(t, d, "y.txt")
	d.send(runeKey('y'))
	d.runUntil("turn done", idle)
	if _, err := os.Stat(target); err != nil {
		t.Fatal("'y' did not apply the write")
	}

	// "a" applies and switches to accept-edits mode.
	target = writeTurn(t, d, "a.txt")
	if !strings.Contains(reANSI.ReplaceAllString(d.m.inputView(), ""), "accept all edits") {
		t.Errorf("'a' hint missing in ask mode:\n%s", d.m.inputView())
	}
	d.send(runeKey('a'))
	d.runUntil("turn done", idle)
	if _, err := os.Stat(target); err != nil {
		t.Fatal("'a' did not apply the write")
	}
	if d.m.agent.Mode() != agent.ModeAcceptEdits {
		t.Fatalf("mode = %v, want accept-edits", d.m.agent.Mode())
	}
}

func TestToolApprovalOffersAlwaysOnlyWhenAllowable(t *testing.T) {
	d := newDriver(t, nil)
	d.m.approval = &agent.ApprovalRequest{Kind: agent.ApproveTool, Call: llm.ToolCall{Name: "mcp__x__y"}, Allowable: true}
	if l, ok := d.m.canAllowAlways(); !ok || !strings.Contains(l, "mcp__x__y") {
		t.Errorf("allowable tool: %q %v", l, ok)
	}
	d.m.approval = &agent.ApprovalRequest{Kind: agent.ApproveTool, Call: llm.ToolCall{Name: "run_checks"}}
	if _, ok := d.m.canAllowAlways(); ok {
		t.Error("run_checks must not offer always-allow")
	}
	d.m.agent.SetMode(agent.ModeAcceptEdits)
	d.m.approval = &agent.ApprovalRequest{Kind: agent.ApproveWrite}
	if _, ok := d.m.canAllowAlways(); ok {
		t.Error("an outside-workspace write in accept-edits mode must not offer 'a'")
	}
}

func TestDiffBlockColorsAndFits(t *testing.T) {
	d := newDriver(t, nil)
	d.send(tea.WindowSizeMsg{Width: 50, Height: 30})
	diff := "  ctx\n- " + strings.Repeat("old ", 30) + "\n+ new\r\n+ \tx"
	out := d.m.diffBlock(diff)
	for _, l := range strings.Split(out, "\n") {
		if w := lipgloss.Width(l); w > d.m.viewport.Width {
			t.Errorf("diff line %d wide > %d: %q", w, d.m.viewport.Width, l)
		}
		if strings.ContainsAny(l, "\r\t") {
			t.Errorf("control char in %q", l)
		}
	}
	if got := diffStats(diff); got != " (+2 −1)" {
		t.Errorf("diffStats = %q", got)
	}
}

func TestPromptHistoryRecall(t *testing.T) {
	d := newDriver(t, &fakeProvider{replies: []scripted{{tokens: []string{"a"}}, {tokens: []string{"b"}}}})
	d.submit("first")
	d.runUntil("idle", idle)
	d.submit("second")
	d.runUntil("idle", idle)

	d.m.textarea.SetValue("draft")
	d.key(tea.KeyUp)
	if v := d.m.textarea.Value(); v != "second" {
		t.Fatalf("↑ = %q, want second", v)
	}
	d.key(tea.KeyUp)
	d.key(tea.KeyUp) // already at the oldest: stays
	if v := d.m.textarea.Value(); v != "first" {
		t.Fatalf("↑↑ = %q, want first", v)
	}
	d.key(tea.KeyDown)
	d.key(tea.KeyDown)
	if v := d.m.textarea.Value(); v != "draft" {
		t.Fatalf("↓ past newest = %q, want the draft back", v)
	}

	// A multi-line draft keeps ↑ for cursor movement.
	d.m.textarea.SetValue("line1\nline2")
	d.key(tea.KeyUp)
	if v := d.m.textarea.Value(); v != "line1\nline2" {
		t.Fatalf("↑ replaced a multi-line draft: %q", v)
	}

	// History persists for the next start.
	h := loadPromptHistory(promptHistoryPath())
	if len(h.entries) != 2 || h.entries[1] != "second" {
		t.Fatalf("persisted history = %q", h.entries)
	}
}

func TestPromptHistoryCapAndMultiline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.jsonl")
	h := loadPromptHistory(path)
	h.add("multi\nline")
	h.add("multi\nline") // consecutive duplicate
	for i := 0; i < maxPromptHistory+5; i++ {
		h.add(strings.Repeat("p", i%7+1) + string(rune('a'+i%26)))
	}
	got := loadPromptHistory(path)
	if len(got.entries) != maxPromptHistory {
		t.Fatalf("len = %d, want %d", len(got.entries), maxPromptHistory)
	}
	h2 := loadPromptHistory(filepath.Join(t.TempDir(), "x.jsonl"))
	h2.add("multi\nline")
	if e := loadPromptHistory(h2.path).entries; len(e) != 1 || e[0] != "multi\nline" {
		t.Fatalf("multi-line entry = %q", e)
	}
}

func TestCopyCommand(t *testing.T) {
	var copied string
	old := writeClipboard
	writeClipboard = func(s string) (string, error) { copied = s; return "clipboard", nil }
	defer func() { writeClipboard = old }()

	d := newDriver(t, &fakeProvider{replies: []scripted{{tokens: []string{"Here:\n\n```go\nfmt.Println(1)\n```\n\nand\n\n```sh\nls -la\n```"}}}})
	d.submit("/copy")
	if !strings.Contains(output(d.m), "nothing to copy") {
		t.Errorf("empty /copy: %s", output(d.m))
	}
	d.submit("hi")
	d.runUntil("idle", idle)

	d.submit("/copy code")
	d.runUntil("copied", func(m Model) bool { return copied != "" })
	if copied != "ls -la" {
		t.Errorf("/copy code = %q", copied)
	}
	d.submit("/copy")
	d.runUntil("copied all", func(m Model) bool { return strings.HasPrefix(copied, "Here:") })
	d.runUntil("note", func(m Model) bool { return strings.Contains(output(m), "📋 Copied last answer") })
}

func editTurn(t *testing.T, d *driver, lines int) string {
	t.Helper()
	target := filepath.Join(d.m.agentRootForTest(), "f.txt")
	var old, repl []string
	for i := 0; i < lines; i++ {
		old = append(old, fmt.Sprintf("old %d", i))
		repl = append(repl, fmt.Sprintf("new %d", i))
	}
	if err := os.WriteFile(target, []byte("top\n"+strings.Join(old, "\n")+"\nbottom\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d.m.agent.SetProvider(&fakeProvider{replies: []scripted{
		{calls: []llm.ToolCall{{ID: "e", Name: "edit_file", Args: map[string]any{
			"path": target, "old_content": strings.Join(old, "\n"), "new_content": strings.Join(repl, "\n"),
		}}}},
		{tokens: []string{"done"}},
	}})
	d.submit("edit")
	return target
}

func TestAutoAppliedEditShowsFileAndDiff(t *testing.T) {
	d := newDriver(t, nil)
	d.m.agent.SetMode(agent.ModeAcceptEdits)
	editTurn(t, d, 6)
	d.runUntil("idle", idle)
	out := output(d.m)
	for _, want := range []string{"✎ Edited f.txt (+6 −6) · auto", "- old 0", "+ new 1", "… 4 more lines (/diff for the full change)"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Tool edit_file done") || strings.Contains(out, "+ new 5") {
		t.Errorf("expected only the summary and a capped diff:\n%s", out)
	}
}

func TestApprovedEditShowsSummaryOnly(t *testing.T) {
	d := newDriver(t, nil)
	editTurn(t, d, 1)
	d.runUntil("approval", func(m Model) bool { return m.appState == stateConfirmingWrite })
	d.send(runeKey('y'))
	d.runUntil("idle", idle)
	out := output(d.m)
	if !strings.Contains(out, "✎ Edited f.txt (+1 −1)") || strings.Contains(out, "· auto") {
		t.Errorf("summary wrong:\n%s", out)
	}
	// The diff appears once (in the approval preview), not again after.
	if n := strings.Count(out, "+ new 0"); n != 1 {
		t.Errorf("diff shown %d times:\n%s", n, out)
	}
}

func TestAutoCreatedFileSummary(t *testing.T) {
	d := newDriver(t, nil)
	d.m.agent.SetMode(agent.ModeAcceptEdits)
	target := filepath.Join(d.m.agentRootForTest(), "dir", "new.go")
	d.m.agent.SetProvider(&fakeProvider{replies: []scripted{
		{calls: []llm.ToolCall{{ID: "w", Name: "write_file", Args: map[string]any{"path": target, "content": "package x\n\nvar A = 1\n"}}}},
		{tokens: []string{"done"}},
	}})
	d.submit("create")
	d.runUntil("idle", idle)
	if out := output(d.m); !strings.Contains(out, "💾 Created dir/new.go (3 lines) · auto") || !strings.Contains(out, "+ var A = 1") {
		t.Errorf("create summary wrong:\n%s", out)
	}
}
