package tui

// Text hygiene for the conversation viewport.
//
// Everything shown in the viewport must be made of printable cells whose
// width lipgloss can measure. Otherwise the measured layout and the
// terminal's real layout disagree, and the frame breaks. These cases are
// most common on Windows:
//   - CRLF files and command output: a "\r" moves the cursor back to
//     column 0, so the rest of the line overwrites what was drawn before.
//   - tabs: lipgloss measures them as 0 cells, but the terminal moves to
//     the next tab stop.
//   - raw escape sequences in command output (cursor moves, line clears).
//   - lines wider than the viewport: the viewport wraps them but scrolls by
//     logical line, so wrapped rows push the bottom of the content out of
//     view, and wide bordered boxes end up with broken borders.

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const tabWidth = 4

// cleanText makes untrusted text (file contents, diffs, command output,
// tool arguments, model reasoning) safe to style and measure. It removes
// escape sequences, resolves carriage returns the way a terminal would
// (only the text after the last "\r" of a line is kept, so progress bars
// show their final state), expands tabs, and drops other control
// characters.
func cleanText(s string) string {
	if s == "" {
		return s
	}
	s = ansi.Strip(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if !strings.ContainsFunc(s, isUnsafeRune) {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if j := strings.LastIndexByte(l, '\r'); j >= 0 {
			l = l[j+1:]
		}
		lines[i] = expandTabs(strings.Map(func(r rune) rune {
			if r != '\t' && isUnsafeRune(r) {
				return -1
			}
			return r
		}, l))
	}
	return strings.Join(lines, "\n")
}

// isUnsafeRune reports control characters other than newline (tabs and
// carriage returns are unsafe too: cleanText handles them separately).
func isUnsafeRune(r rune) bool {
	return r != '\n' && (r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0))
}

// expandTabs replaces tabs with spaces up to the next tab stop.
func expandTabs(s string) string {
	if !strings.Contains(s, "\t") {
		return s
	}
	var b strings.Builder
	col := 0
	for _, r := range s {
		if r == '\t' {
			n := tabWidth - col%tabWidth
			b.WriteString(strings.Repeat(" ", n))
			col += n
			continue
		}
		b.WriteRune(r)
		col++
	}
	return b.String()
}

// block renders untrusted text with a (usually bordered) style. The block
// is never wider than the conversation area: long lines wrap inside the
// border instead of breaking the box.
func (m Model) block(style lipgloss.Style, s string) string {
	s = cleanText(s)
	out := style.Render(s)
	limit := m.viewport.Width
	if limit <= 0 || lipgloss.Width(out) <= limit {
		return out
	}
	// Width includes the padding but not the border.
	return style.Width(max(limit-style.GetHorizontalBorderSize(), 4)).Render(s)
}

// fitContent is the last line of defence before text reaches the viewport.
// It drops stray carriage returns, expands tabs (glamour code blocks keep
// them), and wraps every line wider than width (ANSI-aware, words first), so that
// one logical line is always one screen row.
func fitContent(s string, width int) string {
	if strings.ContainsAny(s, "\r\t") {
		s = strings.ReplaceAll(s, "\r", "")
		s = strings.ReplaceAll(s, "\t", strings.Repeat(" ", tabWidth))
	}
	if width <= 0 {
		return s
	}
	lines := strings.Split(s, "\n")
	changed := false
	for i, l := range lines {
		if ansi.StringWidth(l) > width {
			lines[i] = ansi.Wrap(l, width, "")
			changed = true
		}
	}
	if !changed {
		return s
	}
	return strings.Join(lines, "\n")
}

// setViewportContent is the only way content should reach the viewport.
func (m *Model) setViewportContent(s string) {
	m.viewport.SetContent(fitContent(s, m.viewport.Width))
}
