package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

func TestCleanText(t *testing.T) {
	cases := map[string]string{
		"a\r\nb\r\n":             "a\nb\n",
		"10%\r50%\r100%\ndone":   "100%\ndone",
		"\tx":                    "    x",
		"ab\tc":                  "ab  c",
		"\x1b[31mred\x1b[0m":     "red",
		"\x1b[2K\x1b[1Aline\x07": "line",
		"plain":                  "plain",
	}
	for in, want := range cases {
		if got := cleanText(in); got != want {
			t.Errorf("cleanText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFitContentWrapsWideLines(t *testing.T) {
	got := fitContent(lipgloss.NewStyle().Bold(true).Render(strings.Repeat("word ", 30))+"\n\tx\r", 40)
	for _, l := range strings.Split(got, "\n") {
		if w := lipgloss.Width(l); w > 40 {
			t.Errorf("line %q is %d wide", l, w)
		}
		if strings.ContainsAny(l, "\r\t") {
			t.Errorf("control character left in %q", l)
		}
	}
}

// A CRLF file with tabs and a long line (typical on Windows) must give an
// intact diff box: no carriage returns, nothing wider than the terminal,
// and every box row closed by its right border.
func TestEditPreviewCRLFFitsViewport(t *testing.T) {
	d := newDriver(t, nil)
	target := filepath.Join(d.m.agentRootForTest(), "main.go")
	content := "package main\r\n\r\nfunc main() {\r\n\tfmt.Println(\"hello\")\r\n\t// " + strings.Repeat("x", 150) + "\r\n}\r\n"
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	d.m.agent.SetProvider(&fakeProvider{replies: []scripted{
		{calls: []llm.ToolCall{{ID: "e1", Name: "edit_file", Args: map[string]any{
			"path": target, "old_content": "\tfmt.Println(\"hello\")", "new_content": "\tfmt.Println(\"bye\")",
		}}}},
		{tokens: []string{"ok"}},
	}})
	d.send(tea.WindowSizeMsg{Width: 80, Height: 40})
	d.submit("edit")
	d.runUntil("write approval", func(m Model) bool { return m.appState == stateConfirmingWrite })

	inBox := false
	for i, l := range frameLines(d.m) {
		if strings.ContainsAny(l, "\r\t") {
			t.Errorf("line %d has a control character: %q", i, l)
		}
		if w := lipgloss.Width(l); w > 80 {
			t.Errorf("line %d is %d wide", i, w)
		}
		plain := strings.TrimRight(reANSI.ReplaceAllString(l, ""), " ")
		switch {
		case strings.HasPrefix(plain, "╭"):
			inBox = true
		case strings.HasPrefix(plain, "╰"):
			inBox = false
		case inBox && !strings.HasSuffix(plain, "│"):
			t.Errorf("line %d breaks the diff box: %q", i, plain)
		}
	}
	if !strings.Contains(output(d.m), "fmt.Println(\"bye\")") {
		t.Errorf("diff missing:\n%s", output(d.m))
	}
}
