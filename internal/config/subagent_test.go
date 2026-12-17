package config

import (
	"strings"
	"testing"
)

func TestResolveSubagent(t *testing.T) {
	isolateHome(t)
	t.Setenv("NVIDIA_API_KEY", "")
	t.Setenv("NIM_BASE_URL", "")
	t.Setenv(SubagentKeyEnv, "")

	main := &FileConfig{NvidiaAPIKey: "main-key"}

	// Nothing configured: share the session's client.
	if _, ok, err := ResolveSubagent(main, "nim", "m1"); ok || err != nil {
		t.Fatalf("unconfigured: ok=%v err=%v", ok, err)
	}

	// Only a key: same provider and model as the session, own key.
	fc := &FileConfig{NvidiaAPIKey: "main-key", NIMBaseURL: "http://nim:8000/v1",
		Subagent: &SubagentConfig{APIKey: "sub-key"}}
	spec, ok, err := ResolveSubagent(fc, "nvidia", "m1")
	if !ok || err != nil || spec.Provider != ProviderNIM || spec.Model != "m1" ||
		spec.APIKey != "sub-key" || !spec.OwnKey || spec.BaseURL != "http://nim:8000/v1" {
		t.Fatalf("key only: %+v ok=%v err=%v", spec, ok, err)
	}

	// The env var wins over the file and is enough on its own.
	t.Setenv(SubagentKeyEnv, "env-key")
	spec, ok, _ = ResolveSubagent(main, "nim", "m1")
	if !ok || spec.APIKey != "env-key" {
		t.Fatalf("env key: %+v ok=%v", spec, ok)
	}
	t.Setenv(SubagentKeyEnv, "")

	// Another provider: its default model and its usual key.
	fc = &FileConfig{NvidiaAPIKey: "main-key", Subagent: &SubagentConfig{Provider: "gemini"}}
	spec, ok, err = ResolveSubagent(fc, "nim", "meta/llama")
	if !ok || err != nil || spec.Provider != ProviderGemini || spec.Model != DefaultModel(ProviderGemini) ||
		spec.APIKey != "mock-gemini-key" || spec.OwnKey {
		t.Fatalf("other provider: %+v ok=%v err=%v", spec, ok, err)
	}

	// An explicit model wins.
	fc.Subagent.Model = "gemini-2.5-pro"
	if spec, _, _ = ResolveSubagent(fc, "nim", "x"); spec.Model != "gemini-2.5-pro" {
		t.Fatalf("model = %q", spec.Model)
	}

	// Broken configs are errors, not silent fallbacks.
	for name, sc := range map[string]*SubagentConfig{
		"unknown provider":     {Provider: "openai"},
		"base_url not for nim": {Provider: "gemini", BaseURL: "http://x"},
		"no key":               {Provider: "deepseek"},
	} {
		if _, ok, err := ResolveSubagent(&FileConfig{Subagent: sc}, "nim", "m"); !ok || err == nil {
			t.Errorf("%s: ok=%v err=%v", name, ok, err)
		} else if !strings.HasPrefix(err.Error(), "subagent: ") {
			t.Errorf("%s: err = %v", name, err)
		}
	}

	// A self-hosted NIM needs no key.
	spec, ok, err = ResolveSubagent(&FileConfig{Subagent: &SubagentConfig{Provider: "nim", BaseURL: "http://localhost:8000/v1"}}, "gemini", "g")
	if !ok || err != nil || spec.BaseURL != "http://localhost:8000/v1" || spec.Model != DefaultModel(ProviderNIM) {
		t.Fatalf("self-hosted: %+v ok=%v err=%v", spec, ok, err)
	}
}
