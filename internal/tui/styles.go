// Package tui — Lipgloss style definitions for the aig TUI.
package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// palette is one color theme (Catppuccin Mocha / Latte).
type palette struct {
	base, surface, accent, green, red, yellow, subtext, text, overlay lipgloss.Color
	glamour                                                           string // glamour standard style
}

var (
	darkPalette = palette{
		base: "#1e1e2e", surface: "#313244", accent: "#cba6f7", green: "#a6e3a1", red: "#f38ba8",
		yellow: "#f9e2af", subtext: "#6c7086", text: "#cdd6f4", overlay: "#45475a", glamour: "dark",
	}
	lightPalette = palette{
		base: "#eff1f5", surface: "#ccd0da", accent: "#8839ef", green: "#40a02b", red: "#d20f39",
		yellow: "#df8e1d", subtext: "#6c6f85", text: "#4c4f69", overlay: "#9ca0b0", glamour: "light",
	}
)

// Colors and styles of the active theme; applyTheme sets them.
var (
	colorBase, colorSurface, colorAccent, colorGreen, colorRed lipgloss.Color
	colorYellow, colorSubtext, colorText, colorOverlay         lipgloss.Color
	glamourStyle                                               string

	promptStyle, userLabelStyle, assistantLabelStyle, codeBlockStyle lipgloss.Style
	confirmStyle, errorStyle, statusBarStyle, spinnerStyle           lipgloss.Style
	dividerStyle, execResultStyle, systemLabelStyle                  lipgloss.Style
	systemContentStyle, thinkingStyle, inputStyle, inputActiveStyle  lipgloss.Style
)

func init() { setPalette(darkPalette) }

// themeName resolves a theme setting ("auto", "dark", "light") to "dark"
// or "light"; auto asks the terminal for its background color.
func themeName(setting string) string {
	switch strings.ToLower(strings.TrimSpace(setting)) {
	case "light":
		return "light"
	case "dark":
		return "dark"
	}
	if lipgloss.HasDarkBackground() {
		return "dark"
	}
	return "light"
}

// applyTheme switches the palette ("dark" or "light"); callers re-render.
func applyTheme(name string) {
	if name == "light" {
		setPalette(lightPalette)
	} else {
		setPalette(darkPalette)
	}
}

func setPalette(p palette) {
	colorBase, colorSurface, colorAccent, colorGreen, colorRed = p.base, p.surface, p.accent, p.green, p.red
	colorYellow, colorSubtext, colorText, colorOverlay = p.yellow, p.subtext, p.text, p.overlay
	glamourStyle = p.glamour

	promptStyle = lipgloss.NewStyle().Foreground(colorAccent).Bold(true)
	userLabelStyle = lipgloss.NewStyle().Foreground(colorAccent).Bold(true).PaddingRight(1)
	assistantLabelStyle = lipgloss.NewStyle().Foreground(colorGreen).Bold(true).PaddingRight(1)
	// codeBlockStyle frames previews (diffs, command, tool arguments).
	codeBlockStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colorYellow).
		Foreground(colorText).Padding(0, 1)
	confirmStyle = lipgloss.NewStyle().Foreground(colorYellow).Bold(true).PaddingLeft(2)
	errorStyle = lipgloss.NewStyle().Foreground(colorRed).Bold(true).PaddingLeft(2)
	statusBarStyle = lipgloss.NewStyle().Background(colorSurface).Foreground(colorSubtext).PaddingLeft(2).PaddingRight(2)
	spinnerStyle = lipgloss.NewStyle().Foreground(colorAccent)
	dividerStyle = lipgloss.NewStyle().Foreground(colorOverlay)
	// execResultStyle renders command output with a left rule.
	execResultStyle = lipgloss.NewStyle().Border(lipgloss.NormalBorder(), false, false, false, true).
		BorderForeground(colorGreen).Foreground(colorText).PaddingLeft(1)
	systemLabelStyle = lipgloss.NewStyle().Foreground(colorSubtext).Italic(true).PaddingRight(1)
	systemContentStyle = lipgloss.NewStyle().Foreground(colorSubtext).Italic(true)
	// thinkingStyle renders model reasoning.
	thinkingStyle = lipgloss.NewStyle().Border(lipgloss.NormalBorder(), false, false, false, true).
		BorderForeground(colorOverlay).Foreground(colorSubtext).Italic(true).PaddingLeft(2)
	inputStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colorOverlay).Padding(0, 1)
	inputActiveStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(colorAccent).Padding(0, 1)
}

// headerBanner returns the styled ASCII art header shown on startup.
func headerBanner(version string) string {
	banner := lipgloss.NewStyle().
		Foreground(colorAccent).
		Bold(true).
		Render("  ✦ aig — Sagittarius A*")

	subtitle := lipgloss.NewStyle().
		Foreground(colorSubtext).
		Render(fmt.Sprintf("  terminal AI agent %s ·  type /help for commands", version))

	return banner + "\n" + subtitle + "\n"
}

// divider returns a horizontal rule string of the given width.
func divider(width int) string {
	if width <= 0 {
		width = 40
	}
	line := ""
	for range width {
		line += "─"
	}
	return dividerStyle.Render(line)
}

// setTheme switches the theme at runtime and re-renders everything that
// captured colors (styles, markdown renderer, spinner, conversation).
func (m *Model) setTheme(name string) {
	m.theme = name
	applyTheme(name)
	m.spinner.Style = spinnerStyle
	if r, err := newRenderer(m.viewport.Width - 4); err == nil {
		m.renderer = r
	}
	m.loadHistory(m.history, true)
}
