package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/clitorhea/sagittarius-astar.git/internal/agent"
)

// maxAutoDiffLines caps the inline diff printed for a change that was
// applied without asking (accept-edits / auto mode).
const maxAutoDiffLines = 8

// renderWriteDone summarizes a committed file change:
//
//	✎ Edited internal/tui/model.go (+3 −1)
//	  - old line
//	  + new line
//	  … 12 more lines (/diff for the full change)
//
// The inline diff is only shown when the change was applied without asking;
// after an approval the full diff was already on screen.
func (m *Model) renderWriteDone(start agent.ToolStartEvent, result string) {
	pw := start.Write
	path := m.displayPath(pw.Path)
	var changed []string
	verb, icon := "Edited", "✎"
	if !pw.Existed {
		verb, icon = "Created", "💾"
		changed = prefixLines(pw.Content, "+ ")
	} else {
		if start.Call.Name == "write_file" {
			verb, icon = "Rewrote", "💾"
		}
		for _, l := range strings.Split(cleanText(pw.Diff), "\n") {
			if strings.HasPrefix(l, "+ ") || strings.HasPrefix(l, "- ") {
				changed = append(changed, l)
			}
		}
	}
	add, del := 0, 0
	for _, l := range changed {
		if strings.HasPrefix(l, "+") {
			add++
		} else {
			del++
		}
	}
	summary := fmt.Sprintf("%s %s %s (+%d −%d)", icon, verb, path, add, del)
	if !pw.Existed {
		summary = fmt.Sprintf("%s %s %s (%d lines)", icon, verb, path, add)
	}
	if start.Auto {
		summary += lipgloss.NewStyle().Foreground(colorSubtext).Render(" · auto")
	}
	m.appendOutput(lipgloss.NewStyle().Foreground(colorGreen).Bold(true).Render(summary))

	if start.Auto && len(changed) > 0 {
		m.appendOutput(m.compactDiff(changed))
	}
	m.renderPostEditCheck(result)
}

// compactDiff renders changed lines, one row each (long lines truncated),
// capped at maxAutoDiffLines.
func (m Model) compactDiff(changed []string) string {
	addStyle := lipgloss.NewStyle().Foreground(colorGreen)
	delStyle := lipgloss.NewStyle().Foreground(colorRed)
	sub := lipgloss.NewStyle().Foreground(colorSubtext)
	width := max(m.viewport.Width-2, 10)
	var out []string
	for i, l := range changed {
		if i == maxAutoDiffLines {
			out = append(out, sub.Italic(true).Render(fmt.Sprintf("  … %d more lines (/diff for the full change)", len(changed)-i)))
			break
		}
		style := addStyle
		if strings.HasPrefix(l, "-") {
			style = delStyle
		}
		out = append(out, "  "+style.Render(ansi.Truncate(l, width-1, "…")))
	}
	return strings.Join(out, "\n")
}

// renderPostEditCheck prints the post-edit check part of a write result.
func (m *Model) renderPostEditCheck(result string) {
	i := strings.Index(result, "Post-edit check")
	if i < 0 {
		return
	}
	style := lipgloss.NewStyle().Foreground(colorSubtext)
	if strings.Contains(result[i:], "FAILED") {
		style = errorStyle
	}
	m.appendOutput(m.block(style, "  "+strings.ReplaceAll(result[i:], "\n", "\n  ")))
}

// displayPath shows a path relative to the workspace when it is inside it.
func (m Model) displayPath(p string) string {
	root := m.agent.WorkspaceRoot()
	if root == "" {
		return p
	}
	rel, err := filepath.Rel(root, p)
	if err == nil && (rel == "." || !strings.HasPrefix(rel, "..")) {
		return filepath.ToSlash(rel)
	}
	return p
}

func prefixLines(s, prefix string) []string {
	s = strings.TrimRight(cleanText(s), "\n")
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return lines
}
