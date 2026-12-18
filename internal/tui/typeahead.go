package tui

// Type-ahead: the input stays usable while a turn runs. Enter queues the
// message, which is sent as soon as the turn finishes normally. Esc takes
// the queued message back into the input to edit it. If the turn fails or
// is cancelled (Ctrl+C), the queued message goes back into the input
// instead of being sent.

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const (
	idlePlaceholder = "Ask anything… (Enter to send, Shift+Enter for newline, /help for commands)"
	turnPlaceholder = "Type your next message… (Enter queues it until this turn ends)"
)

// typeAheadKey handles a key in a running turn's streaming / executing
// state. It returns false for keys it leaves to the caller.
func (m *Model) typeAheadKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEnter:
		text := strings.TrimSpace(m.textarea.Value())
		if text == "" {
			return true, nil
		}
		if m.queued != "" {
			m.queued += "\n\n" + text
		} else {
			m.queued = text
		}
		m.prompts.add(text)
		m.textarea.Reset()
		return true, nil
	case tea.KeyEsc:
		if m.queued != "" {
			m.unqueue()
		}
		return true, nil
	}
	var cmd tea.Cmd
	m.textarea, cmd = m.textarea.Update(msg)
	return true, cmd
}

// unqueue moves the queued message back into the input, ahead of whatever
// is typed there.
func (m *Model) unqueue() {
	if m.queued == "" {
		return
	}
	text := m.queued
	if cur := strings.TrimSpace(m.textarea.Value()); cur != "" {
		text += "\n" + cur
	}
	m.queued = ""
	m.queuedPublic = false // whoever sends it from the input has seen it
	m.textarea.SetValue(text)
	m.textarea.CursorEnd()
}

// turnInputBox renders the input area of a running turn: the status line,
// the input, and the queued message if any.
func (m Model) turnInputBox(status string) string {
	parts := []string{status, m.textarea.View()}
	if m.queued != "" {
		first, _, more := strings.Cut(m.queued, "\n")
		line := "⏳ queued: " + first
		if more {
			line += " …"
		}
		line += " · Esc to edit"
		if w := m.width - 6; w > 10 && ansi.StringWidth(line) > w {
			line = ansi.Truncate(line, w-1, "…")
		}
		parts = append(parts, lipgloss.NewStyle().Foreground(colorAccent).Render(line))
	}
	return m.idleBox(lipgloss.JoinVertical(lipgloss.Left, parts...))
}
