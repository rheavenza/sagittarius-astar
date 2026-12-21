package config

import (
	"fmt"
	"os"
	"strings"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/secrets"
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
// $AIG_SUBAGENT_API_KEY takes precedence over api_key. api_key may be a
// keychain reference ("keyring:subagent", see `aig key set subagent`).
type SubagentConfig struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	APIKey   string `json:"api_key,omitempty"`
	BaseURL  string `json:"base_url,omitempty"`
	// RPM overrides rate_limits for the subagent client: requests per
	// minute on its key, 0 = the provider's rate_limits value.
	RPM int `json:"rpm,omitempty"`
	// WorkerKeys are extra API keys (plain or "keyring:<name>") for lead
	// mode's coding workers, on the subagent's provider and model. Parallel
	// workers spread over the subagent key and these, each under its own
	// rate limit.
	WorkerKeys []string `json:"worker_keys,omitempty"`
}

// SubagentSpec is the resolved client configuration for subagents.
type SubagentSpec struct {
	Provider ProviderName
	Model    string
	Endpoint
	// RPM is the subagent.rpm override (0 = rate_limits).
	RPM int
	// OwnKey is true when the key came from subagent.api_key or
	// $AIG_SUBAGENT_API_KEY rather than the provider's usual key.
	OwnKey bool
	// WorkerKeys are the resolved subagent.worker_keys.
	WorkerKeys []string
}

// Label is "provider:model", for notices and logs.
func (s SubagentSpec) Label() string { return string(s.Provider) + ":" + s.Model }

// Fingerprint identifies the exact client (rate limit included), so
// callers rebuild it only when something changed.
func (s SubagentSpec) Fingerprint(fc *FileConfig) string {
	return strings.Join([]string{string(s.Provider), s.Model, s.BaseURL, s.APIKey, fmt.Sprint(s.rpm(fc)), strings.Join(s.WorkerKeys, ",")}, "|")
}

func (s SubagentSpec) rpm(fc *FileConfig) int {
	if s.RPM > 0 {
		return s.RPM
	}
	return RPMFor(fc, s.Provider, s.BaseURL)
}

// Build constructs the client, rate limited per fc's rate_limits (or the
// subagent's own rpm).
func (s SubagentSpec) Build(fc *FileConfig) (llm.Provider, error) {
	p, err := llm.NewProvider(string(s.Provider), s.APIKey, s.Model, s.BaseURL)
	if err != nil {
		return nil, err
	}
	return llm.RateLimited(p, limiterFor(s.Provider, s.Endpoint, s.rpm(fc))), nil
}

// BuildWorkers constructs one client per worker key: the subagent's
// provider, model and endpoint with that key, each rate limited on its own.
func (s SubagentSpec) BuildWorkers(fc *FileConfig) ([]llm.Provider, error) {
	var out []llm.Provider
	for i, k := range s.WorkerKeys {
		w := s
		w.APIKey, w.OwnKey, w.WorkerKeys = k, true, nil
		p, err := w.Build(fc)
		if err != nil {
			return nil, fmt.Errorf("subagent.worker_keys[%d]: %w", i, err)
		}
		out = append(out, p)
	}
	return out, nil
}

// resolveWorkerKeys reads subagent.worker_keys: plain keys or keychain
// references.
func resolveWorkerKeys(refs []string) ([]string, error) {
	var out []string
	for i, r := range refs {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if name, ok := ParseKeyRef(r); ok {
			v, err := secrets.Get(name)
			if err != nil {
				return nil, fmt.Errorf("subagent.worker_keys[%d] is %q but the keychain entry can't be read (%v): run `aig key set %s`", i, r, err, name)
			}
			r = v
		}
		out = append(out, r)
	}
	return out, nil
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
	// The key: $AIG_SUBAGENT_API_KEY, then api_key (plain or a keyring:
	// reference), then a keychain entry "subagent" saved by `aig key set`.
	slot, _ := LookupKeySlot("subagent")
	key := ResolveKey(slot, fc)
	sc.APIKey = key.Value
	keyErr := key.Err
	sc.Provider = strings.TrimSpace(sc.Provider)
	sc.Model = strings.TrimSpace(sc.Model)
	sc.APIKey = strings.TrimSpace(sc.APIKey)
	sc.BaseURL = strings.TrimSpace(sc.BaseURL)
	rpm := sc.RPM
	sc.RPM = 0 // rpm alone doesn't need a client of its own
	workerKeys, workerErr := resolveWorkerKeys(sc.WorkerKeys)
	sc.WorkerKeys = nil
	if sc.Provider == "" && sc.Model == "" && sc.APIKey == "" && sc.BaseURL == "" &&
		keyErr == nil && workerErr == nil && len(workerKeys) == 0 {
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
	spec = SubagentSpec{Provider: prov, Model: sc.Model, RPM: rpm, WorkerKeys: workerKeys}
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
	if keyErr != nil {
		return spec, true, fmt.Errorf("subagent: %w", keyErr)
	}
	if workerErr != nil {
		return spec, true, workerErr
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
//
// workers are the clients on subagent.worker_keys (lead mode), for
// agent.SetWorkerProviders.
func SubagentClient(fc *FileConfig, sessionProvider, sessionModel string) (p llm.Provider, workers []llm.Provider, label, fingerprint string, err error) {
	spec, ok, err := ResolveSubagent(fc, sessionProvider, sessionModel)
	if !ok {
		return nil, nil, "", "", nil
	}
	if err != nil {
		return nil, nil, spec.Label(), "err|" + err.Error(), err
	}
	p, err = spec.Build(fc)
	if err != nil {
		return nil, nil, spec.Label(), "err|" + err.Error(), fmt.Errorf("subagent: %w", err)
	}
	workers, err = spec.BuildWorkers(fc)
	if err != nil {
		return nil, nil, spec.Label(), "err|" + err.Error(), err
	}
	return p, workers, spec.Label(), spec.Fingerprint(fc), nil
}
