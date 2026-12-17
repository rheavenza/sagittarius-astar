package llm

import "strings"

// Price is a model's list price in USD per million tokens.
//
// Zero CachedInput means cached prompt tokens cost the same as Input. The
// Long* fields apply to a request whose prompt is over LongAbove tokens
// (Gemini Pro's >200k tier); zero Long* prices fall back to the normal ones.
type Price struct {
	Input       float64 `json:"input"`
	CachedInput float64 `json:"cached_input,omitempty"`
	Output      float64 `json:"output"`

	LongAbove       int     `json:"long_above,omitempty"`
	LongInput       float64 `json:"long_input,omitempty"`
	LongCachedInput float64 `json:"long_cached_input,omitempty"`
	LongOutput      float64 `json:"long_output,omitempty"`
}

// prices maps model-name prefixes (lower-case) to list prices; the longest
// matching prefix wins. Only models whose price could be checked are here:
// a missing model shows no cost rather than a wrong one. Prices change (and
// DeepSeek has off-peak rates), so "prices" in config.json overrides this.
//
// Checked 2026-12: api-docs.deepseek.com/quick_start/pricing,
// ai.google.dev/gemini-api/docs/pricing.
var prices = map[string]Price{
	"deepseek-v4-flash":     {Input: 0.14, CachedInput: 0.0028, Output: 0.28},
	"deepseek-v4-pro":       {Input: 0.435, CachedInput: 0.003625, Output: 0.87},
	"gemini-2.0-flash":      {Input: 0.10, CachedInput: 0.025, Output: 0.40},
	"gemini-2.5-flash":      {Input: 0.30, CachedInput: 0.03, Output: 2.50},
	"gemini-2.5-flash-lite": {Input: 0.10, CachedInput: 0.01, Output: 0.40},
	"gemini-2.5-pro": {Input: 1.25, CachedInput: 0.125, Output: 10,
		LongAbove: 200_000, LongInput: 2.50, LongCachedInput: 0.25, LongOutput: 15},
}

// PriceFor returns the price of model: overrides (from config, keyed by
// exact model id) first, then the built-in table. ok is false when the
// model's price is unknown.
func PriceFor(model string, overrides map[string]Price) (p Price, ok bool) {
	if p, ok := overrides[model]; ok {
		return p, true
	}
	m := strings.ToLower(model)
	best := 0
	for prefix, pr := range prices {
		if strings.HasPrefix(m, prefix) && len(prefix) > best {
			best, p, ok = len(prefix), pr, true
		}
	}
	return p, ok
}

// Cost returns the USD cost of one request's usage.
func (p Price) Cost(u Usage) float64 {
	in, cachedIn, out := p.Input, p.CachedInput, p.Output
	if p.LongAbove > 0 && u.InputTokens > p.LongAbove {
		in, cachedIn, out = or(p.LongInput, in), or(p.LongCachedInput, cachedIn), or(p.LongOutput, out)
	}
	cachedIn = or(cachedIn, in)
	cached := min(max(u.CachedTokens, 0), u.InputTokens)
	return (float64(u.InputTokens-cached)*in + float64(cached)*cachedIn + float64(u.OutputTokens)*out) / 1e6
}

func or(v, fallback float64) float64 {
	if v == 0 {
		return fallback
	}
	return v
}
