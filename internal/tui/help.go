package tui

// Help pop-up: "?" on an empty input or /help shows every shortcut and
// command in a panel over the conversation. Typing filters it; Enter puts
// the first matching command into the input; Esc closes it.

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type helpEntry struct{ section, keys, desc string }

var helpEntries = []helpEntry{
	{"Keys", "Enter", "Send the message (during a turn: queue it)"},
	{"Keys", "Shift+Enter", "New line"},
	{"Keys", "↑ / ↓", "Recall earlier prompts"},
	{"Keys", "Tab", "Complete /commands and @paths"},
	{"Keys", "Ctrl+C", "Cancel the running turn / quit"},
	{"Keys", "Shift+Tab", "Cycle mode: ask → accept edits → auto → plan (also during a turn)"},
	{"Keys", "Esc", "During a turn: edit the queued message"},
	{"Keys", "PgUp / PgDn", "Scroll (Ctrl+U/D half page, Ctrl+Home/End top/bottom)"},
	{"Keys", "Ctrl+O", "Expand / collapse long command output"},
	{"Keys", "Ctrl+L", "Clear the conversation"},
	{"Keys", "?", "This help"},
	{"Approvals", "y / Enter", "Apply / allow"},
	{"Approvals", "n / Esc", "Reject / deny"},
	{"Approvals", "a", "Apply & accept all edits, or always allow this tool"},
	{"Files", "@path", "Attach a file or directory (@f.go:10-40 for a range)"},
	{"Session", "/new", "Start a fresh conversation"},
	{"Session", "/remote [on|off|qr|pair]", "Control this session from your phone (relay: `aig relay`)"},
	{"Session", "/history [query]", "Pick a saved conversation; type to search names and messages"},
	{"Session", "/load [id]", "Resume a conversation (no id: picker)"},
	{"Session", "/save <name>", "Rename this conversation"},
	{"Session", "/delete <id>", "Delete a saved conversation"},
	{"Session", "/clear", "Clear the conversation (keeps the system prompt)"},
	{"Session", "/compact", "Summarize older turns to free context (automatic at ~80%)"},
	{"Session", "/copy [code]", "Copy the last answer (or its last code block)"},
	{"Session", "/quit", "Exit"},
	{"Mode", "/mode <m>", "ask | edits | auto | plan"},
	{"Mode", "/plan [task]", "Read-only investigation, then a plan (/plan off to exit)"},
	{"Mode", "/go", "Approve the plan and implement it"},
	{"Mode", "/lead [on|off]", "Tech-lead mode: the agent plans and verifies, coding workers write the code"},
	{"Mode", "/approve-tools on|off", "Shortcut for /mode auto | /mode ask"},
	{"Safety net", "/undo, /redo", "Revert / re-apply the last turn's file changes"},
	{"Safety net", "/diff", "All changes since the session's first checkpoint"},
	{"Safety net", "/checkpoints", "List checkpoints"},
	{"Model", "/model [id]", "List or switch models (keeps history)"},
	{"Model", "/models [filter]", "Pick from the provider's live model list (NIM)"},
	{"Model", "/subagent [model|reset]", "Show or set the subagents' model (provider:model; own key in config)"},
	{"Model", "/provider [name]", "List or switch providers (keeps history)"},
	{"Model", "/persona [name]", "List or switch the system prompt persona"},
	{"Project", "/summarize [go|stop|show]", "Cached project summary (preview cost, run, cancel, view)"},
	{"Display", "/theme dark|light|auto", "Color theme"},
	{"Display", "/mouse select|scroll", "Native text selection, or wheel scrolling"},
}

// helpMatches returns the entries matching the filter (case-insensitive,
// every word must appear in the keys, description or section).
func helpMatches(filter string) []helpEntry {
	words := strings.Fields(strings.ToLower(filter))
	var out []helpEntry
	for _, e := range helpEntries {
		hay := strings.ToLower(e.section + " " + e.keys + " " + e.desc)
		ok := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, e)
		}
	}
	return out
}

func (m *Model) openHelp() {
	m.showHelp = true
	m.helpFilter = ""
	m.helpOffset = 0
}

// handleHelpKey handles keys while the help is open.
func (m Model) handleHelpKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.showHelp = false
	case tea.KeyCtrlC:
		m.showHelp = false
	case tea.KeyUp:
		m.helpOffset = max(m.helpOffset-1, 0)
	case tea.KeyDown:
		m.helpOffset++
	case tea.KeyPgUp:
		m.helpOffset = max(m.helpOffset-m.viewport.Height, 0)
	case tea.KeyPgDown:
		m.helpOffset += m.viewport.Height
	case tea.KeyBackspace:
		if r := []rune(m.helpFilter); len(r) > 0 {
			m.helpFilter = string(r[:len(r)-1])
			m.helpOffset = 0
		}
	case tea.KeyEnter:
		for _, e := range helpMatches(m.helpFilter) {
			if strings.HasPrefix(e.keys, "/") {
				cmd, _, _ := strings.Cut(e.keys, " ")
				cmd = strings.TrimSuffix(cmd, ",")
				m.textarea.SetValue(cmd + " ")
				m.textarea.CursorEnd()
				m.showHelp = false
				break
			}
		}
	case tea.KeyRunes, tea.KeySpace:
		if msg.String() == "?" && m.helpFilter == "" {
			m.showHelp = false
			break
		}
		m.helpFilter += string(msg.Runes)
		if msg.Type == tea.KeySpace {
			m.helpFilter += " "
		}
		m.helpOffset = 0
	}
	return m, nil
}

// helpView renders the panel in place of the conversation (same size).
func (m Model) helpView() string {
	w, h := max(m.width, 20), max(m.viewport.Height, 3)
	accent := lipgloss.NewStyle().Foreground(colorAccent).Bold(true)
	sub := lipgloss.NewStyle().Foreground(colorSubtext)
	keyStyle := lipgloss.NewStyle().Foreground(colorText).Bold(true)

	filter := "type to filter · Enter inserts the command · ↑/↓ scroll · Esc closes"
	if m.helpFilter != "" {
		filter = "filter: " + m.helpFilter + "▏ · Enter inserts the command · Esc closes"
	}
	head := []string{accent.Render("❓ Help") + "  " + sub.Render(filter), ""}

	matches := helpMatches(m.helpFilter)
	keyW := 0
	for _, e := range matches {
		keyW = max(keyW, ansi.StringWidth(e.keys))
	}
	keyW = min(keyW, max(w/3, 10))
	var body []string
	section := ""
	for _, e := range matches {
		if e.section != section {
			if section != "" {
				body = append(body, "")
			}
			section = e.section
			body = append(body, accent.Render(section))
		}
		keys := e.keys
		if ansi.StringWidth(keys) > keyW {
			keys = ansi.Truncate(keys, keyW-1, "…")
		}
		line := "  " + keyStyle.Render(keys+strings.Repeat(" ", keyW-ansi.StringWidth(keys))) + "  " + sub.Render(e.desc)
		body = append(body, ansi.Truncate(line, w-2, "…"))
	}
	if len(matches) == 0 {
		body = append(body, sub.Render(fmt.Sprintf("  nothing matches %q", m.helpFilter)))
	}

	room := h - len(head)
	maxOff := max(len(body)-room, 0)
	off := min(m.helpOffset, maxOff)
	end := min(off+room, len(body))
	lines := append(head, body[off:end]...)
	for len(lines) < h {
		lines = append(lines, "")
	}
	return lipgloss.NewStyle().Width(w).MaxWidth(w).Height(h).MaxHeight(h).Render(strings.Join(lines, "\n"))
}
