package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/clitorhea/sagittarius-astar.git/internal/agent"
)

// canAllowAlways reports what "a" does for the pending approval:
//   - a write while in ask mode switches to accept-edits mode (edits inside
//     the workspace stop asking; outside the workspace still asks);
//   - an MCP tool or a public web_fetch is allowed for the rest of the
//     session (agent.ApprovalRequest.Allowable).
//
// Commands, run_checks and private-network fetches have no "always".
func (m Model) canAllowAlways() (label string, ok bool) {
	req := m.approval
	if req == nil {
		return "", false
	}
	switch {
	case req.Kind == agent.ApproveWrite:
		if m.agent.Mode() == agent.ModeDefault && !m.agent.PlanMode() {
			return "apply & accept all edits", true
		}
	case req.Kind == agent.ApproveTool && req.Allowable:
		return "always allow " + req.Call.Name, true
	}
	return "", false
}

// allowAlways applies the "a" choice and returns the note to print.
func (m *Model) allowAlways() (string, bool) {
	if _, ok := m.canAllowAlways(); !ok {
		return "", false
	}
	if m.approval.Kind == agent.ApproveWrite {
		m.agent.SetMode(agent.ModeAcceptEdits)
		return "✎ Accept-edits mode on: edits inside the workspace apply without asking (Shift+Tab to change).", true
	}
	name := m.approval.Call.Name
	m.agent.AllowTool(name)
	return "✓ " + name + " is allowed for the rest of this session.", true
}

// approvalKeys renders the key hints under an approval prompt.
func (m Model) approvalKeys(yes, no string) string {
	key := lipgloss.NewStyle().Foreground(colorAccent).Bold(true)
	hint := lipgloss.NewStyle().Foreground(colorSubtext)
	parts := []string{
		key.Render("y") + hint.Render("/") + key.Render("Enter") + hint.Render(" "+yes),
		key.Render("n") + hint.Render("/") + key.Render("Esc") + hint.Render(" "+no),
	}
	if label, ok := m.canAllowAlways(); ok {
		parts = append(parts, key.Render("a")+hint.Render(" "+label))
	}
	sep := hint.Render(" · ")
	line := "  " + strings.Join(parts, sep)
	// Box border + padding take 4 columns; the Ctrl+C hint goes first.
	if withCancel := line + sep + key.Render("Ctrl+C") + hint.Render(" cancel turn"); lipgloss.Width(withCancel) <= m.width-4 {
		return withCancel
	}
	return line
}

// diffStats summarizes a simpleDiff ("- " removed / "+ " added lines).
func diffStats(diff string) string {
	add, del := 0, 0
	for _, l := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(l, "+ "):
			add++
		case strings.HasPrefix(l, "- "):
			del++
		}
	}
	return fmt.Sprintf(" (+%d −%d)", add, del)
}

// diffBlock renders a write preview diff in a box: added lines green,
// removed lines red, context dimmed. Lines are wrapped before coloring so
// every wrapped row keeps its color, and long diffs are capped.
func (m Model) diffBlock(diff string) string {
	lines := strings.Split(cleanText(diff), "\n")
	truncated := 0
	if len(lines) > maxDiffLines {
		truncated = len(lines) - maxDiffLines
		lines = lines[:maxDiffLines]
	}
	// Rounded border (2) + horizontal padding (2).
	inner := m.viewport.Width - codeBlockStyle.GetHorizontalFrameSize()
	add := lipgloss.NewStyle().Foreground(colorGreen)
	del := lipgloss.NewStyle().Foreground(colorRed)
	ctx := lipgloss.NewStyle().Foreground(colorSubtext)
	var out []string
	for _, l := range lines {
		style := ctx
		switch {
		case strings.HasPrefix(l, "+ "):
			style = add
		case strings.HasPrefix(l, "- "):
			style = del
		}
		rows := []string{l}
		if inner > 4 && ansi.StringWidth(l) > inner {
			rows = strings.Split(ansi.Hardwrap(l, inner, true), "\n")
		}
		for _, r := range rows {
			out = append(out, style.Render(r))
		}
	}
	if truncated > 0 {
		out = append(out, ctx.Italic(true).Render(fmt.Sprintf("… %d more lines", truncated)))
	}
	return codeBlockStyle.Render(strings.Join(out, "\n"))
}
