package llm

import (
	"math"
	"testing"
)

func TestPriceFor(t *testing.T) {
	if _, ok := PriceFor("meta/llama-3.3-70b-instruct", nil); ok {
		t.Error("unknown model should have no price")
	}
	p, ok := PriceFor("gemini-2.5-flash-lite-preview", nil)
	if !ok || p.Input != 0.10 {
		t.Errorf("longest prefix should win: %+v %v", p, ok)
	}
	over := map[string]Price{"meta/llama-3.3-70b-instruct": {}, "gemini-2.5-flash": {Input: 9, Output: 9}}
	if p, ok := PriceFor("meta/llama-3.3-70b-instruct", over); !ok || p.Cost(Usage{InputTokens: 1000}) != 0 {
		t.Error("an override can mark a model free")
	}
	if p, _ := PriceFor("gemini-2.5-flash", over); p.Input != 9 {
		t.Error("override should win over the table")
	}
}

func TestPriceCost(t *testing.T) {
	near := func(got, want float64) bool { return math.Abs(got-want) < 1e-12 }
	p := Price{Input: 1, CachedInput: 0.1, Output: 10}
	// 600k uncached * $1 + 400k cached * $0.1 + 100k out * $10
	if got := p.Cost(Usage{InputTokens: 1_000_000, CachedTokens: 400_000, OutputTokens: 100_000}); !near(got, 0.6+0.04+1) {
		t.Errorf("cost = %v", got)
	}
	// No cached price: cached tokens cost the input price.
	if got := (Price{Input: 2}).Cost(Usage{InputTokens: 500_000, CachedTokens: 500_000}); !near(got, 1) {
		t.Errorf("cached fallback = %v", got)
	}
	// Cached tokens over the input count are clamped.
	if got := p.Cost(Usage{InputTokens: 100, CachedTokens: 1000}); !near(got, 100*0.1/1e6) {
		t.Errorf("clamp = %v", got)
	}
	long := Price{Input: 1, Output: 10, LongAbove: 200_000, LongInput: 2, LongOutput: 15}
	if got := long.Cost(Usage{InputTokens: 200_000, OutputTokens: 1000}); !near(got, 0.2+0.01) {
		t.Errorf("at threshold = %v", got)
	}
	if got := long.Cost(Usage{InputTokens: 300_000, OutputTokens: 1000}); !near(got, 0.6+0.015) {
		t.Errorf("long tier = %v", got)
	}
}
