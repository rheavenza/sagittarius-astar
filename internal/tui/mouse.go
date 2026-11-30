package tui

// Mouse mode: "scroll" (default) reports the mouse to aig, so the wheel
// scrolls the conversation and selecting text needs Shift. "select" turns
// mouse reporting off so the terminal selects text natively (and, in the
// classic Windows console, re-enables Quick Edit); scroll with PgUp/PgDn.

import (
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// quickEditDelay lets Bubble Tea's Windows input reader set the console
// mode first (it starts right after Init).
const quickEditDelay = 150 * time.Millisecond

type quickEditMsg struct{}

// MouseSelect reports whether the configured mouse mode is "select"; the
// program then starts without mouse reporting.
func MouseSelect(setting string) bool { return strings.EqualFold(strings.TrimSpace(setting), "select") }

// mouseCmd applies a mouse mode at runtime.
func mouseCmd(selectMode bool) tea.Cmd {
	if selectMode {
		return tea.Batch(tea.DisableMouse, tea.Tick(quickEditDelay, func(time.Time) tea.Msg {
			setQuickEdit(true)
			return quickEditMsg{}
		}))
	}
	setQuickEdit(false)
	return tea.EnableMouseCellMotion
}
