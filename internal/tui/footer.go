package tui

// A one-line summary under each turn:
//
//	⏱ 42s · 3 tools · 12k in (8k cached) / 1.1k out · session 140k / 12k
//
// Token counts are summed over the turn's requests; "~" marks estimates
// (the provider didn't report usage).

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/clitorhea/sagittarius-astar.git/internal/agent"
)

type turnStats struct {
	start           time.Time
	tools           int
	in, out, cached int
	estimated       bool
	sessIn, sessOut int // whole session (this run of aig)
	sessTurns       int
}

func (s *turnStats) begin() {
	s.start = time.Now()
	s.tools, s.in, s.out, s.cached, s.estimated = 0, 0, 0, 0, false
}

func (s *turnStats) usage(ev agent.UsageEvent) {
	s.in += ev.Usage.InputTokens
	s.out += ev.Usage.OutputTokens
	s.cached += ev.Usage.CachedTokens
	s.sessIn += ev.Usage.InputTokens
	s.sessOut += ev.Usage.OutputTokens
	if !ev.Reported {
		s.estimated = true
	}
}

// footer renders the summary of the turn that just ended.
func (s *turnStats) footer(now time.Time) string {
	s.sessTurns++
	parts := []string{"⏱ " + fmtDuration(now.Sub(s.start))}
	switch s.tools {
	case 0:
	case 1:
		parts = append(parts, "1 tool")
	default:
		parts = append(parts, fmt.Sprintf("%d tools", s.tools))
	}
	if s.in > 0 {
		approx := ""
		if s.estimated {
			approx = "~"
		}
		tok := approx + kTok(s.in) + " in"
		if s.cached > 0 {
			tok += " (" + kTok(s.cached) + " cached)"
		}
		if s.out > 0 {
			tok += " / " + kTok(s.out) + " out"
		}
		parts = append(parts, tok)
		if s.sessTurns > 1 && s.sessIn > s.in {
			parts = append(parts, "session "+kTok(s.sessIn)+" / "+kTok(s.sessOut))
		}
	}
	return lipgloss.NewStyle().Foreground(colorSubtext).Render(strings.Join(parts, " · "))
}

func fmtDuration(d time.Duration) string {
	switch {
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	default:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
}

// addFooter adds the footer of the turn that just ended and remembers it
// by history position, so re-renders (resize, Ctrl+O, /theme) keep it.
func (m *Model) addFooter() {
	f := m.stats.footer(time.Now())
	if m.footers == nil {
		m.footers = map[int]string{}
	}
	m.footers[len(m.history)] = f
	m.insertFooter(f)
}

// insertFooter puts f before the closing divider of the output so far.
func (m *Model) insertFooter(f string) {
	n := len(m.outputLines)
	if n > 0 && m.outputLines[n-1] == m.convDivider() {
		m.outputLines = append(m.outputLines[:n-1], f, m.outputLines[n-1])
		return
	}
	m.outputLines = append(m.outputLines, f)
}
