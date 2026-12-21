package tui

// One informative line per tool call ("📖 read internal/tui/model.go:200-260")
// and collapsing of long command output (Ctrl+O expands / collapses).

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/clitorhea/sagittarius-astar.git/internal/agent"
	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/tools"
)

// Long command output is collapsed to its last collapsedTail lines once it
// has more than collapseOver lines.
const (
	collapseOver  = 20
	collapsedTail = 15
)

// describeTool returns an icon and a short description of what a call does.
func (m Model) describeTool(call llm.ToolCall) (icon, desc string) {
	str := func(k string) string { s, _ := call.Args[k].(string); return cleanText(s) }
	num := func(k string) int {
		if v, ok := call.Args[k].(float64); ok {
			return int(v)
		}
		return 0
	}
	in := func(dir string) string {
		if dir != "" {
			dir = m.displayPath(dir)
		}
		if dir == "" || dir == "." {
			return ""
		}
		return " in " + dir
	}
	switch name := call.Name; {
	case name == "read_file":
		p := m.displayPath(str("path"))
		if s, e := num("start_line"), num("end_line"); s > 0 || e > 0 {
			switch {
			case s > 0 && e > 0:
				p += fmt.Sprintf(":%d-%d", s, e)
			case s > 0:
				p += fmt.Sprintf(":%d-", s)
			default:
				p += fmt.Sprintf(":1-%d", e)
			}
		}
		if sym := str("symbol"); sym != "" {
			p += " › " + sym
		} else if b, _ := call.Args["outline"].(bool); b {
			p += " (outline)"
		}
		return "📖", "read " + p
	case name == "list_directory":
		p := str("path")
		if p == "" {
			p = "."
		}
		d := "list " + m.displayPath(p)
		if n := num("depth"); n > 1 {
			d += fmt.Sprintf(" (depth %d)", n)
		}
		return "📂", d
	case name == "search_regex":
		d := fmt.Sprintf("search %q%s", str("pattern"), in(str("dir")))
		if g := str("file_glob"); g != "" {
			d += " (" + g + ")"
		}
		if mode := str("output_mode"); mode != "" && mode != "content" {
			d += " [" + mode + "]"
		}
		return "🔍", d
	case name == "git":
		d := "git " + str("action")
		if r := str("ref"); r != "" {
			d += " " + r
		}
		if p := str("path"); p != "" {
			d += " " + m.displayPath(p)
		}
		return "🌿", d
	case name == "find_symbol":
		return "🔎", "find symbol " + str("name") + in(str("dir"))
	case name == "job":
		action := str("action")
		if action == "" {
			action = "output"
		}
		if action == "list" {
			return "⏳", "list background jobs"
		}
		if action == "stop" {
			return "⏳", "stop " + str("id")
		}
		return "⏳", "output of " + str("id")
	case name == "todo_write":
		if sum := agent.TodoSummary(call.Args); sum != "" {
			return "📝", "todo " + sum
		}
		return "📝", "todo list"
	case name == "find_files":
		return "🔍", "find " + str("pattern") + in(str("dir"))
	case name == "repo_map":
		d := "repo map"
		if f := str("focus"); f != "" {
			d += " (focus: " + f + ")"
		}
		return "🧭", d + in(str("path"))
	case name == "project_overview":
		d := "project overview"
		if p := str("path"); p != "" {
			d += " of " + m.displayPath(p)
		}
		return "🧭", d
	case name == "map_workspace":
		return "🧭", "map workspace" + in(str("dir"))
	case name == "web_search":
		return "🌐", fmt.Sprintf("search the web for %q", str("query"))
	case name == "web_fetch" || name == "web_scrape":
		u := str("url")
		if pu, err := url.Parse(u); err == nil && pu.Host != "" {
			u = pu.Host + strings.TrimSuffix(pu.EscapedPath(), "/")
		}
		return "🌐", "fetch " + u
	case name == "read_output":
		return "📄", "read stored output " + str("id")
	case strings.HasPrefix(name, "mcp__"):
		parts := strings.SplitN(strings.TrimPrefix(name, "mcp__"), "__", 2)
		if len(parts) == 2 {
			return "🔌", parts[0] + " › " + parts[1]
		}
		return "🔌", name
	}
	return "⚙", call.Name
}

// toolLine renders a described call on one row. Read-only tools are dimmed
// so commands and changes stand out.
func (m Model) toolLine(call llm.ToolCall, auto bool) string {
	icon, desc := m.describeTool(call)
	style := lipgloss.NewStyle().Foreground(colorYellow)
	if r, ok := tools.RiskOf(call.Name); ok && r == tools.RiskRead {
		style = lipgloss.NewStyle().Foreground(colorSubtext)
	}
	line := icon + " " + desc
	if !auto {
		if r, ok := tools.RiskOf(call.Name); !ok || r != tools.RiskRead {
			line += " (approved)"
		}
	}
	if w := m.viewport.Width; w > 0 && ansi.StringWidth(line) > w {
		line = ansi.Truncate(line, w-1, "…")
	}
	return style.Render(line)
}

// quietResult reports tools whose success needs no "✓ done" line: the
// start line already says what happened.
func quietResult(name string) bool {
	if strings.HasPrefix(name, "mcp__") {
		return false
	}
	r, ok := tools.RiskOf(name)
	return ok && (r == tools.RiskRead || r == tools.RiskNetwork) && name != "explore"
}

// outputBlock renders command / check / explore output, collapsed when long
// unless m.expandOutput is set. Commands keep their tail (errors and
// summaries come last); explore and delegate keep their head (the answer
// or report comes first).
func (m Model) outputBlock(style lipgloss.Style, name, content string) string {
	content = strings.TrimRight(cleanText(content), "\n")
	lines := strings.Split(content, "\n")
	if m.expandOutput || len(lines) <= collapseOver {
		return m.block(style, content)
	}
	hidden := len(lines) - collapsedTail
	hint := lipgloss.NewStyle().Foreground(colorSubtext).Italic(true)
	if name == "explore" || name == "delegate" {
		body := m.block(style, strings.Join(lines[:collapsedTail], "\n"))
		return body + "\n" + hint.Render(fmt.Sprintf("  ⋯ %d more lines · Ctrl+O to expand", hidden))
	}
	body := m.block(style, strings.Join(lines[hidden:], "\n"))
	return hint.Render(fmt.Sprintf("  ⋯ %d earlier lines hidden · Ctrl+O to expand", hidden)) + "\n" + body
}

// toggleExpandOutput switches between collapsed and full command output and
// re-renders the conversation in place.
func (m *Model) toggleExpandOutput() {
	m.expandOutput = !m.expandOutput
	m.loadHistory(m.history, true)
}
