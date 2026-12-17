package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/clitorhea/sagittarius-astar.git/internal/agent"
	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

func TestStableCut(t *testing.T) {
	cases := []struct {
		in   string
		want string // the stable prefix
	}{
		{"Hello wor", ""},
		{"Para one.\n\nPara tw", "Para one.\n\n"},
		{"Intro\n\n```go\nfunc a() {\n\n}\n", "Intro\n\n"}, // blank line inside an open fence
		{"Intro\n\n```go\nx\n```\nafter", "Intro\n\n```go\nx\n```\n"},
		{"- a\n- b\n\n- c", "- a\n- b\n\n"},
	}
	for _, c := range cases {
		if got := c.in[:stableCut(c.in)]; got != c.want {
			t.Errorf("stableCut(%q) prefix = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestStreamingRendersCompletedBlocks(t *testing.T) {
	d := newDriver(t, nil)
	s := newStreamState()
	out := d.m.liveMarkdown(s, "# Title\n\nSome **bold** text.\n\nStill typ")
	plain := reANSI.ReplaceAllString(out, "")
	if strings.Contains(plain, "**bold**") || !strings.Contains(plain, "bold") {
		t.Errorf("completed block not rendered as markdown:\n%s", plain)
	}
	if !strings.Contains(plain, "  Still typ") {
		t.Errorf("tail should stay raw:\n%s", plain)
	}
	cached := s.mdRendered
	d.m.liveMarkdown(s, "# Title\n\nSome **bold** text.\n\nStill typing more")
	if s.mdRendered != cached {
		t.Error("prefix re-rendered although no block completed")
	}
}

func TestTurnFooter(t *testing.T) {
	d := newDriver(t, &fakeProvider{replies: []scripted{
		{calls: []llm.ToolCall{{ID: "1", Name: "list_directory", Args: map[string]any{}}}},
		{tokens: []string{"done"}},
	}})
	d.submit("go")
	d.send(agentEventMsg{turnID: d.m.turnID, ev: agent.UsageEvent{Usage: llm.Usage{InputTokens: 12000, OutputTokens: 1100, CachedTokens: 8000}, Reported: true}})
	d.runUntil("idle", idle)
	out := output(d.m)
	// The fake provider doesn't report usage, so its requests add "~" estimates.
	if !strings.Contains(out, "1 tool · ~") || !strings.Contains(out, "in (8k cached) / 1k out") || !strings.Contains(out, "⏱ ") {
		t.Errorf("footer missing:\n%s", out)
	}
	// The footer survives a re-render, before the divider.
	d.send(tea.WindowSizeMsg{Width: 90, Height: 30})
	out = output(d.m)
	if !strings.Contains(out, "8k cached") {
		t.Fatalf("footer lost on resize:\n%s", out)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if last := lines[len(lines)-1]; !strings.HasPrefix(last, "─") || !strings.Contains(lines[len(lines)-2], "8k cached") {
		t.Errorf("footer should sit just above the divider:\n%s", out)
	}
}

func TestTurnFooterCost(t *testing.T) {
	d := newDriver(t, &fakeProvider{replies: []scripted{{tokens: []string{"one"}}, {tokens: []string{"two"}}}})
	cfg := filepath.Join(os.Getenv("HOME"), ".config", "aig", "config.json")
	if err := os.MkdirAll(filepath.Dir(cfg), 0o755); err != nil {
		t.Fatal(err)
	}
	// $1 / M input, $0.10 / M cached, $10 / M output.
	if err := os.WriteFile(cfg, []byte(`{"prices": {"test-model": {"input": 1, "cached_input": 0.1, "output": 10}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	usage := agent.UsageEvent{Usage: llm.Usage{InputTokens: 100_000, CachedTokens: 50_000, OutputTokens: 2_000}, Reported: true}
	d.submit("first")
	d.send(agentEventMsg{turnID: d.m.turnID, ev: usage})
	d.runUntil("idle", idle)
	// 50k * $1 + 50k * $0.1 + 2k * $10 = $0.075, plus the fake's small estimate.
	if out := output(d.m); !strings.Contains(out, "/ 2k out · ~$0.07") {
		t.Errorf("turn cost missing:\n%s", out)
	}
	d.submit("second")
	d.send(agentEventMsg{turnID: d.m.turnID, ev: usage})
	d.runUntil("idle", idle)
	// Two turns of the above, ~$0.15-0.16 depending on the tool definitions' size.
	if out := output(d.m); !strings.Contains(out, "session ") || !strings.Contains(out, " · $0.1") {
		t.Errorf("session cost missing:\n%s", out)
	}
}

func TestFooterNoCostForUnpricedModel(t *testing.T) {
	d := newDriver(t, &fakeProvider{replies: []scripted{{tokens: []string{"hi"}}}})
	d.submit("go")
	d.runUntil("idle", idle)
	if out := output(d.m); strings.Contains(out, "$") {
		t.Errorf("unpriced model should show no cost:\n%s", out)
	}
}

func TestFmtCost(t *testing.T) {
	for c, want := range map[float64]string{0: "$0", 0.00423: "$0.0042", 0.0125: "$0.013", 0.31: "$0.31", 12.4: "$12.40"} {
		if got := fmtCost(c); got != want {
			t.Errorf("fmtCost(%v) = %q, want %q", c, got, want)
		}
	}
}

func TestFmtDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{450 * time.Millisecond: "450ms", 4200 * time.Millisecond: "4.2s", 125 * time.Second: "2m05s"} {
		if got := fmtDuration(d); got != want {
			t.Errorf("fmtDuration(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestHelpPanel(t *testing.T) {
	d := newDriver(t, nil)
	d.send(runeKey('?'))
	if !d.m.showHelp {
		t.Fatal("? did not open the help")
	}
	if n := len(frameLines(d.m)); n != 40 {
		t.Errorf("frame has %d lines with help open, want 40", n)
	}
	before := len(d.m.outputLines)
	d.m.textarea.SetValue("")
	for _, r := range "theme" {
		d.send(runeKey(r))
	}
	view := reANSI.ReplaceAllString(d.m.helpView(), "")
	if !strings.Contains(view, "/theme dark|light|auto") || strings.Contains(view, "/undo") {
		t.Errorf("filter not applied:\n%s", view)
	}
	d.key(tea.KeyEnter)
	if d.m.showHelp || d.m.textarea.Value() != "/theme " {
		t.Errorf("Enter should insert the command: open=%v input=%q", d.m.showHelp, d.m.textarea.Value())
	}
	if len(d.m.outputLines) != before {
		t.Error("help should not add lines to the conversation")
	}

	d.m.textarea.Reset()
	d.submit("/help")
	if !d.m.showHelp {
		t.Fatal("/help did not open the help")
	}
	d.key(tea.KeyEsc)
	if d.m.showHelp {
		t.Error("Esc did not close the help")
	}
}

func TestThemeSwitch(t *testing.T) {
	d := newDriver(t, nil)
	defer applyTheme("dark")
	d.submit("/theme light")
	if d.m.theme != "light" || colorText != lightPalette.text || glamourStyle != "light" {
		t.Fatalf("light theme not applied: theme=%s text=%s", d.m.theme, colorText)
	}
	if got := d.m.spinner.Style.GetForeground(); got != lipgloss.TerminalColor(lightPalette.accent) {
		t.Errorf("spinner color not updated: %v", got)
	}
	d.submit("/theme dark")
	if colorText != darkPalette.text {
		t.Error("dark theme not restored")
	}
	if themeName("LIGHT") != "light" || themeName("dark") != "dark" {
		t.Error("themeName parsing")
	}
}

func TestMouseCommand(t *testing.T) {
	d := newDriver(t, nil)
	d.submit("/mouse select")
	if !d.m.mouseSelect {
		t.Fatal("/mouse select not applied")
	}
	d.submit("/mouse scroll")
	if d.m.mouseSelect {
		t.Fatal("/mouse scroll not applied")
	}
	if !MouseSelect(" Select ") || MouseSelect("") || MouseSelect("scroll") {
		t.Error("MouseSelect parsing")
	}
}
