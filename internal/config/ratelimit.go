package config

import (
	"strings"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

// HostedNIMRPM is the free hosted NIM limit (build.nvidia.com), used when
// rate_limits has no "nim" entry and no self-hosted endpoint is set.
const HostedNIMRPM = 40

// RPMFor returns the requests-per-minute limit for a provider's keys:
// rate_limits[provider] when present (0 = off), else 40 for hosted NIM and
// no limit otherwise.
func RPMFor(fc *FileConfig, provider ProviderName, baseURL string) int {
	if fc != nil {
		for k, v := range fc.RateLimits {
			if NormalizeProvider(k) == provider {
				return max(v, 0)
			}
		}
	}
	if provider == ProviderNIM && (baseURL == "" || strings.Contains(baseURL, "api.nvidia.com")) {
		return HostedNIMRPM
	}
	return 0
}

// limiterFor returns the shared limiter for one key, or nil when rpm is 0.
func limiterFor(provider ProviderName, ep Endpoint, rpm int) *llm.Limiter {
	if rpm <= 0 {
		return nil
	}
	return llm.LimiterFor(string(provider)+"|"+ep.BaseURL+"|"+ep.APIKey, rpm)
}

// NewProvider builds a client for provider/model on ep, rate limited per
// fc's rate_limits. Use it instead of llm.NewProvider so every client on
// one key shares that key's budget.
func NewProvider(fc *FileConfig, provider ProviderName, model string, ep Endpoint) (llm.Provider, error) {
	p, err := llm.NewProvider(string(provider), ep.APIKey, model, ep.BaseURL)
	if err != nil {
		return nil, err
	}
	return llm.RateLimited(p, limiterFor(provider, ep, RPMFor(fc, provider, ep.BaseURL))), nil
}
