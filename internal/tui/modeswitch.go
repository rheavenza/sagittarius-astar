package tui

// Changing the permission mode while a turn runs (Shift+Tab). The agent
// reads the mode on every tool call, so a change applies from the next one.
//
// Cycling ask → accept edits → auto → ask passes through modes the user may
// not want, so a change to a more permissive mode only takes effect once the
// user stops pressing (modeSettle); a change to a stricter one applies at
// once. Plan mode is fixed for the running turn, so it is not part of the
// mid-turn cycle.

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/clitorhea/sagittarius-astar.git/internal/agent"
)

// modeSettle is how long a more permissive mode waits before it applies.
const modeSettle = 600 * time.Millisecond

// modeApplyMsg applies m.pendingMode if no other Shift+Tab came since.
type modeApplyMsg struct{ seq int }

// shownMode is the mode the status bar shows: the pending one, if any.
func (m Model) shownMode() agent.Mode {
	if m.pendingMode != nil {
		return *m.pendingMode
	}
	return m.agent.Mode()
}

// applyPendingMode commits a pending mode change right away.
func (m *Model) applyPendingMode() {
	if m.pendingMode != nil {
		m.agent.SetMode(*m.pendingMode)
		m.pendingMode = nil
	}
}

// cycleModeDuringTurn handles Shift+Tab while a turn runs.
func (m *Model) cycleModeDuringTurn() tea.Cmd {
	m.modeSeq++
	if m.agent.PlanMode() {
		// The running turn keeps its read-only snapshot.
		m.agent.SetPlanMode(false)
		m.agent.SetMode(agent.ModeDefault)
		m.pendingMode = nil
		m.appendOutput(lipgloss.NewStyle().Foreground(colorSubtext).Render(
			"  Plan mode off from your next message (this turn stays read-only)."))
		m.refreshLive()
		return nil
	}
	next := (m.shownMode() + 1) % (agent.ModeAuto + 1)
	if next <= m.agent.Mode() { // same or stricter: no reason to wait
		m.agent.SetMode(next)
		m.pendingMode = nil
		return nil
	}
	m.pendingMode = &next
	seq := m.modeSeq
	return tea.Tick(modeSettle, func(time.Time) tea.Msg { return modeApplyMsg{seq: seq} })
}

// refreshLive re-renders the viewport for the current state.
func (m *Model) refreshLive() {
	if m.appState == stateStreaming {
		m.refreshViewportStreaming()
	} else {
		m.refreshViewport()
	}
}
