package tui

// A one-line summary under each turn:
//
//	⏱ 42s · 3 tools · 12k in (8k cached) / 1.1k out · $0.012 · session 140k / 12k · $0.31
//
// Token counts are summed over the turn's requests; "~" marks estimates
// (the provider didn't report usage). Costs use llm.PriceFor and are left
// out for models without a known price; "≥" marks a session cost that
// misses some unpriced requests.

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/clitorhea/sagittarius-astar.git/internal/agent"
	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

type turnStats struct {
	start           time.Time
	tools           int
	in, out, cached int
	estimated       bool
	sessIn, sessOut int // whole session (this run of aig)
	sessTurns       int

	price        llm.Price            // of the turn's model
	priced       bool                 // price is known
	cost         float64              // this turn, USD
	sessCost     float64              // priced requests of the session
	sessUnpriced bool                 // some session request had no known price
	turnUnpriced bool                 // some request of this turn (a subagent's) had no known price
	prices       map[string]llm.Price // config overrides, for subagent models
}

// begin resets the per-turn counters; price is the turn's model price
// (llm.PriceFor), ok false when unknown.
func (s *turnStats) begin(price llm.Price, ok bool) {
	s.start = time.Now()
	s.tools, s.in, s.out, s.cached, s.estimated = 0, 0, 0, 0, false
	s.price, s.priced, s.cost, s.turnUnpriced = price, ok, 0, false
}

func (s *turnStats) usage(ev agent.UsageEvent) {
	price, priced := s.price, s.priced
	if ev.Model != "" {
		price, priced = llm.PriceFor(ev.Model, s.prices)
	}
	if priced {
		c := price.Cost(ev.Usage)
		s.cost += c
		s.sessCost += c
	} else {
		s.sessUnpriced = true
		s.turnUnpriced = true
	}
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
		if s.priced {
			if s.turnUnpriced {
				approx = "≥"
			}
			parts = append(parts, approx+fmtCost(s.cost))
		}
		if s.sessTurns > 1 && s.sessIn > s.in {
			sess := "session " + kTok(s.sessIn) + " / " + kTok(s.sessOut)
			if s.sessCost > 0 && s.sessCost > s.cost {
				prefix := ""
				if s.sessUnpriced {
					prefix = "≥"
				}
				sess += " · " + prefix + fmtCost(s.sessCost)
			}
			parts = append(parts, sess)
		}
	}
	return lipgloss.NewStyle().Foreground(colorSubtext).Render(strings.Join(parts, " · "))
}

// fmtCost formats a USD amount with about two significant digits for small
// amounts: $0, $0.0042, $0.012, $0.31, $12.40.
func fmtCost(c float64) string {
	switch {
	case c <= 0:
		return "$0"
	case c < 0.01:
		return fmt.Sprintf("$%.4f", c)
	case c < 0.1:
		return fmt.Sprintf("$%.3f", c)
	default:
		return fmt.Sprintf("$%.2f", c)
	}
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
