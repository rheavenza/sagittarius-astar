package tui

import (
	"strings"
	"testing"

	"github.com/clitorhea/sagittarius-astar.git/internal/agent"
	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

func TestStatsPriceSubagentByItsModel(t *testing.T) {
	var s turnStats
	s.begin(llm.Price{Input: 1}, true)
	s.prices = map[string]llm.Price{"sub-model": {Input: 10}}
	s.usage(agent.UsageEvent{Usage: llm.Usage{InputTokens: 1_000_000}, Reported: true})
	s.usage(agent.UsageEvent{Usage: llm.Usage{InputTokens: 1_000_000}, Reported: true, Sub: true, Model: "sub-model"})
	if s.cost != 11 || s.in != 2_000_000 {
		t.Fatalf("cost = %v, in = %d; want 11, 2M", s.cost, s.in)
	}
	// An unpriced subagent model makes the turn cost a lower bound.
	s.usage(agent.UsageEvent{Usage: llm.Usage{InputTokens: 1000}, Reported: true, Sub: true, Model: "unknown/x"})
	if f := s.footer(s.start); !strings.Contains(f, "≥$11") {
		t.Errorf("footer = %q", f)
	}
}

func TestParseModelSpec(t *testing.T) {
	for in, want := range map[string][2]string{
		"nvidia:meta/llama-3.3-70b-instruct": {"nim", "meta/llama-3.3-70b-instruct"},
		"gemini-2.5-pro":                     {"", "gemini-2.5-pro"},
		"deepseek:deepseek-v4-flash":         {"deepseek", "deepseek-v4-flash"},
		"weird:thing":                        {"", "weird:thing"},
	} {
		if p, m := parseModelSpec(in); p != want[0] || m != want[1] {
			t.Errorf("parseModelSpec(%q) = %q, %q", in, p, m)
		}
	}
}
