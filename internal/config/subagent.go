package config

import (
	"fmt"
	"os"
	"strings"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

// SubagentKeyEnv overrides subagent.api_key.
const SubagentKeyEnv = "AIG_SUBAGENT_API_KEY"

// SubagentConfig is the "subagent" block of config.json. Every field is
// optional:
//
//	"subagent": {
//	  "provider": "nim",                   // default: the session's provider
//	  "model": "meta/llama-3.3-70b-instruct", // default: see ResolveSubagent
//	  "api_key": "nvapi-…",                // default: the provider's usual key
//	  "base_url": "http://localhost:8000/v1" // NIM only
//	}
//
// $AIG_SUBAGENT_API_KEY takes precedence over api_key.
type SubagentConfig struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	APIKey   string `json:"api_key,omitempty"`
	BaseURL  string `json:"base_url,omitempty"`
}

// SubagentSpec is the resolved client configuration for subagents.
type SubagentSpec struct {
	Provider ProviderName
	Model    string
	Endpoint
	// OwnKey is true when the key came from subagent.api_key or
	// $AIG_SUBAGENT_API_KEY rather than the provider's usual key.
	OwnKey bool
}

// Label is "provider:model", for notices and logs.
func (s SubagentSpec) Label() string { return string(s.Provider) + ":" + s.Model }

// Fingerprint identifies the exact client, so callers rebuild it only when
// something changed.
func (s SubagentSpec) Fingerprint() string {
	return strings.Join([]string{string(s.Provider), s.Model, s.BaseURL, s.APIKey}, "|")
}

// Build constructs the client.
func (s SubagentSpec) Build() (llm.Provider, error) {
	return llm.NewProvider(string(s.Provider), s.APIKey, s.Model, s.BaseURL)
}

// ResolveSubagent returns the client subagents should use, given the
// session's provider and model. ok is false when nothing is configured (no
// subagent block fields and no $AIG_SUBAGENT_API_KEY): subagents then share
// the session's client.
//
// The model defaults to the session's model when the subagent runs on the
// session's provider, and to that provider's default model otherwise (a
// model id of one provider means nothing to another).
func ResolveSubagent(fc *FileConfig, sessionProvider, sessionModel string) (spec SubagentSpec, ok bool, err error) {
	var sc SubagentConfig
	if fc != nil && fc.Subagent != nil {
		sc = *fc.Subagent
	}
	envKey := strings.TrimSpace(os.Getenv(SubagentKeyEnv))
	if envKey != "" {
		sc.APIKey = envKey
	}
	sc.Provider = strings.TrimSpace(sc.Provider)
	sc.Model = strings.TrimSpace(sc.Model)
	sc.APIKey = strings.TrimSpace(sc.APIKey)
	sc.BaseURL = strings.TrimSpace(sc.BaseURL)
	if sc == (SubagentConfig{}) {
		return SubagentSpec{}, false, nil
	}
	if fc == nil {
		fc = &FileConfig{}
	}

	session := NormalizeProvider(sessionProvider)
	prov := session
	if sc.Provider != "" {
		prov = NormalizeProvider(sc.Provider)
	}
	spec = SubagentSpec{Provider: prov, Model: sc.Model}
	if spec.Model == "" {
		if prov == session && sessionModel != "" {
			spec.Model = sessionModel
		} else {
			spec.Model = DefaultModel(prov)
		}
	}

	switch prov {
	case ProviderGemini, ProviderDeepSeek, ProviderNIM:
	default:
		return spec, true, fmt.Errorf("subagent: unknown provider %q (valid: gemini, deepseek, nim)", sc.Provider)
	}
	if sc.BaseURL != "" && prov != ProviderNIM {
		return spec, true, fmt.Errorf("subagent: base_url is only supported for nim, not %s", prov)
	}

	if sc.APIKey != "" {
		spec.APIKey, spec.OwnKey = sc.APIKey, true
		if prov == ProviderNIM {
			spec.BaseURL = sc.BaseURL
			if spec.BaseURL == "" {
				spec.BaseURL, _ = nimBaseURL(fc)
			}
		}
		return spec, true, nil
	}
	// No key of its own: the provider's usual key (and endpoint).
	ep, err := endpointFrom(prov, fc)
	if sc.BaseURL != "" {
		ep.BaseURL = sc.BaseURL
		err = nil // a self-hosted NIM usually needs no key
	}
	if err != nil {
		return spec, true, fmt.Errorf("subagent: %w (or set subagent.api_key / %s)", err, SubagentKeyEnv)
	}
	spec.Endpoint = ep
	return spec, true, nil
}

// nimBaseURL is the configured NIM endpoint ($NIM_BASE_URL, then
// nim_base_url), or "" for the hosted default.
func nimBaseURL(fc *FileConfig) (string, bool) {
	if v := os.Getenv("NIM_BASE_URL"); v != "" {
		return v, true
	}
	return fc.NIMBaseURL, fc.NIMBaseURL != ""
}

// SubagentClient resolves and builds the subagent client in one step, for
// agent.SetSubagentProvider. p is nil (and fingerprint "") when nothing is
// configured; err is a broken configuration.
func SubagentClient(fc *FileConfig, sessionProvider, sessionModel string) (p llm.Provider, label, fingerprint string, err error) {
	spec, ok, err := ResolveSubagent(fc, sessionProvider, sessionModel)
	if !ok {
		return nil, "", "", nil
	}
	if err != nil {
		return nil, spec.Label(), "err|" + err.Error(), err
	}
	p, err = spec.Build()
	if err != nil {
		return nil, spec.Label(), "err|" + err.Error(), fmt.Errorf("subagent: %w", err)
	}
	return p, spec.Label(), spec.Fingerprint(), nil
}
