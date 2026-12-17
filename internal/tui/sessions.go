package tui

// The session picker: /history [query] and /load without an ID. Typing
// while it is open searches the saved sessions' names and user / assistant
// messages (session.Index); the selected row shows the matching text.

import (
	"fmt"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/clitorhea/sagittarius-astar.git/internal/session"
)

// openSessionPicker lists the saved sessions matching query.
func (m *Model) openSessionPicker(query string) {
	sessions, err := session.List()
	if err != nil {
		m.appendOutput(errorStyle.Render("✗ Failed to list sessions: " + err.Error()))
		m.refreshViewport()
		return
	}
	if len(sessions) == 0 {
		m.appendOutput(lipgloss.NewStyle().Foreground(colorYellow).Render("No saved conversations found."))
		m.refreshViewport()
		return
	}
	m.sessionIndex = session.NewIndex(sessions)
	m.selectionQuery = query
	m.selectionType = "history"
	m.filterSessions()
	m.appState = stateSelecting
	m.textarea.Blur()
}

// filterSessions rebuilds the picker items from the index and the query.
func (m *Model) filterSessions() {
	m.selectionItems, m.selectionIdx = nil, 0
	for _, s := range m.sessionIndex.Find(m.selectionQuery) {
		name := cleanText(s.Name)
		if name == "" {
			name = "Untitled"
		}
		label := name + " · " + s.UpdatedAt.Format("2006-01-02 15:04")
		if s.Model != "" {
			label += " · " + cleanText(s.Model)
		}
		if m.activeSession != nil && s.ID == m.activeSession.ID {
			label += " (active)"
		}
		detail := cleanText(s.Snippet)
		if detail == "" {
			detail = fmt.Sprintf("%s · %d messages", s.ID, len(s.History))
		}
		m.selectionItems = append(m.selectionItems, selectionItem{ID: s.ID, Label: label, Detail: detail})
	}
}

// sessionPickerKey edits the search query; ok is false for keys it
// doesn't handle (navigation, Enter, Esc, Delete).
func (m *Model) sessionPickerKey(msg tea.KeyMsg) (ok bool) {
	switch msg.Type {
	case tea.KeyRunes, tea.KeySpace:
		r := msg.Runes
		if msg.Type == tea.KeySpace {
			r = []rune{' '}
		}
		m.selectionQuery += string(r)
	case tea.KeyBackspace:
		if m.selectionQuery == "" {
			return true
		}
		_, n := utf8.DecodeLastRuneInString(m.selectionQuery)
		m.selectionQuery = m.selectionQuery[:len(m.selectionQuery)-n]
	case tea.KeyCtrlU:
		m.selectionQuery = ""
	default:
		return false
	}
	m.filterSessions()
	return true
}

// deleteSelectedSession deletes the selected session (never the active
// one) and refreshes the picker.
func (m *Model) deleteSelectedSession() {
	selected := m.selectionItems[m.selectionIdx]
	if m.activeSession != nil && selected.ID == m.activeSession.ID {
		m.appendOutput(errorStyle.Render("✗ Cannot delete the active session."))
		return
	}
	if err := session.Delete(selected.ID); err != nil {
		m.appendOutput(errorStyle.Render("✗ Failed to delete session: " + err.Error()))
		return
	}
	m.appendOutput(lipgloss.NewStyle().Foreground(colorGreen).Render("🗑 Deleted session: " + selected.ID))
	idx := m.selectionIdx
	sessions, err := session.List()
	if err != nil || len(sessions) == 0 {
		m.selectionItems = nil
		m.appState = stateInput
		m.textarea.Focus()
		return
	}
	m.sessionIndex = session.NewIndex(sessions)
	m.filterSessions()
	m.selectionIdx = max(min(idx, len(m.selectionItems)-1), 0)
}

// loadSession makes the saved session id the active one, switching to its
// provider and model.
func (m *Model) loadSession(id string) {
	s, err := session.Load(id)
	if err != nil {
		m.appendOutput(errorStyle.Render("✗ Failed to load session: " + err.Error()))
		m.refreshViewport()
		return
	}
	m.activeSession = s
	m.syncCheckpointSession()
	m.agent.ResetAllowedTools()
	m.footers = nil
	if s.Provider != "" {
		m.activeProvider = s.Provider
	}
	if s.Model != "" {
		m.activeModel = s.Model
	}
	if newProvider, err := m.buildProvider(m.activeProvider, m.activeModel); err == nil {
		m.agent.SetProvider(newProvider)
	}
	m.loadHistory(s.History, false)
	m.titleGenerated = false
	m.appendOutput(lipgloss.NewStyle().Foreground(colorGreen).Render("Loaded session: " + s.ID))
	m.refreshViewport()
}
