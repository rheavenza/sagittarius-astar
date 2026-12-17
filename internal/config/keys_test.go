package config

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/clitorhea/sagittarius-astar.git/internal/secrets"
)

// TestMain keeps every test in this package off the developer's real
// keychain: an empty in-memory store unless a test installs its own.
func TestMain(m *testing.M) {
	secrets.Use(&secrets.MapStore{})
	os.Unsetenv(secrets.DisableEnv)
	os.Exit(m.Run())
}

func useStore(t *testing.T, s *secrets.MapStore) {
	t.Helper()
	t.Cleanup(secrets.Use(s))
}

func writeConfig(t *testing.T, body string) {
	t.Helper()
	if err := os.MkdirAll(strings.TrimSuffix(Path(), "config.json"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(Path(), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readConfig(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(Path())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestParseKeyRef(t *testing.T) {
	for in, want := range map[string]string{"keyring:nim": "nim", " Keychain:sub ": "sub", "KEYRING:x": "x"} {
		if got, ok := ParseKeyRef(in); !ok || got != want {
			t.Errorf("ParseKeyRef(%q) = %q, %v", in, got, ok)
		}
	}
	for _, in := range []string{"nvapi-123", "keyring:", ""} {
		if _, ok := ParseKeyRef(in); ok {
			t.Errorf("ParseKeyRef(%q) took it for a reference", in)
		}
	}
}

func TestResolveKeyPrecedence(t *testing.T) {
	isolateHome(t)
	useStore(t, &secrets.MapStore{M: map[string]string{"nim": "from-keychain", "other": "custom"}})
	slot, _ := LookupKeySlot("nvidia")

	t.Setenv("NVIDIA_API_KEY", "")
	if r := ResolveKey(slot, &FileConfig{}); r.Value != "from-keychain" || r.Source != SourceImplicit {
		t.Errorf("empty config: %+v, want the implicit keychain entry", r)
	}
	if r := ResolveKey(slot, &FileConfig{NvidiaAPIKey: "plain"}); r.Value != "plain" || r.Source != SourcePlaintext {
		t.Errorf("plain text: %+v", r)
	}
	if r := ResolveKey(slot, &FileConfig{NvidiaAPIKey: "keyring:other"}); r.Value != "custom" || r.Source != SourceKeychain {
		t.Errorf("reference: %+v", r)
	}
	t.Setenv("NVIDIA_API_KEY", "from-env")
	if r := ResolveKey(slot, &FileConfig{NvidiaAPIKey: "keyring:other"}); r.Value != "from-env" || r.Source != SourceEnv {
		t.Errorf("env should win: %+v", r)
	}
}

func TestEndpointReportsBrokenReference(t *testing.T) {
	isolateHome(t)
	t.Setenv("NVIDIA_API_KEY", "")
	t.Setenv("NIM_BASE_URL", "")
	useStore(t, &secrets.MapStore{})
	_, err := endpointFrom(ProviderNIM, &FileConfig{NvidiaAPIKey: "keyring:nim"})
	if err == nil || !strings.Contains(err.Error(), "aig key set nim") {
		t.Fatalf("missing entry: %v", err)
	}

	useStore(t, &secrets.MapStore{Err: errors.New("no secret service")})
	_, err = endpointFrom(ProviderNIM, &FileConfig{NvidiaAPIKey: "keyring:nim"})
	if err == nil || !strings.Contains(err.Error(), "NVIDIA_API_KEY") {
		t.Fatalf("unavailable store: %v", err)
	}
	// An unavailable store doesn't break a plain-text key, nor an env var.
	if ep, err := endpointFrom(ProviderNIM, &FileConfig{NvidiaAPIKey: "nvapi-plain"}); err != nil || ep.APIKey != "nvapi-plain" {
		t.Fatalf("plain text with no keychain: %+v, %v", ep, err)
	}
	t.Setenv("NVIDIA_API_KEY", "nvapi-env")
	if ep, err := endpointFrom(ProviderNIM, &FileConfig{NvidiaAPIKey: "keyring:nim"}); err != nil || ep.APIKey != "nvapi-env" {
		t.Fatalf("env with no keychain: %+v, %v", ep, err)
	}
}

func TestSaveKeyWritesReferenceAndKeepsConfig(t *testing.T) {
	isolateHome(t)
	store := &secrets.MapStore{}
	useStore(t, store)
	writeConfig(t, `{
  "default_provider": "nim",
  "nvidia_api_key": "nvapi-old",
  "future_option": {"x": 1},
  "subagent": {"model": "m"}
}`)
	if _, ok, err := SaveKey("nvidia", "  \"nvapi-new\"\n"); err != nil || !ok {
		t.Fatalf("SaveKey: ok=%v err=%v", ok, err)
	}
	if store.M["nim"] != "nvapi-new" {
		t.Fatalf("keychain has %q", store.M["nim"])
	}
	if _, _, err := SaveKey("subagent", "nvapi-sub"); err != nil {
		t.Fatal(err)
	}
	got := readConfig(t)
	if strings.Contains(got, "nvapi-") {
		t.Fatalf("config still holds a key:\n%s", got)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(got), &m); err != nil {
		t.Fatal(err)
	}
	if m["nvidia_api_key"] != "keyring:nim" || m["future_option"] == nil {
		t.Fatalf("config after SaveKey:\n%s", got)
	}
	if sub := m["subagent"].(map[string]any); sub["api_key"] != "keyring:subagent" || sub["model"] != "m" {
		t.Fatalf("subagent block: %v", sub)
	}
	// Key order is kept.
	if strings.Index(got, "default_provider") > strings.Index(got, "nvidia_api_key") ||
		strings.Index(got, "future_option") > strings.Index(got, "subagent") {
		t.Fatalf("keys reordered:\n%s", got)
	}

	// The reference resolves through Load.
	t.Setenv("NVIDIA_API_KEY", "")
	t.Setenv("NIM_BASE_URL", "")
	cfg, err := Load("", "", "")
	if err != nil || cfg.APIKey != "nvapi-new" {
		t.Fatalf("Load: %+v, %v", cfg, err)
	}
}

func TestSaveKeyUnavailableLeavesConfig(t *testing.T) {
	isolateHome(t)
	useStore(t, &secrets.MapStore{Err: errors.New("no secret service")})
	writeConfig(t, `{"nvidia_api_key": "nvapi-old"}`)
	if _, _, err := SaveKey("nim", "nvapi-new"); !errors.Is(err, secrets.ErrUnavailable) {
		t.Fatalf("SaveKey: %v, want ErrUnavailable", err)
	}
	if got := readConfig(t); !strings.Contains(got, "nvapi-old") {
		t.Fatalf("config changed although the keychain failed:\n%s", got)
	}
}

func TestMigrateAndDelete(t *testing.T) {
	isolateHome(t)
	store := &secrets.MapStore{}
	useStore(t, store)
	writeConfig(t, `{"gemini_api_key": "g-plain", "deepseek_api_key": "keyring:deepseek", "subagent": {"api_key": "s-plain"}}`)

	done, err := MigrateKeys()
	if err != nil || len(done) != 2 {
		t.Fatalf("MigrateKeys = %+v, %v", done, err)
	}
	if store.M["gemini"] != "g-plain" || store.M["subagent"] != "s-plain" {
		t.Fatalf("keychain: %v", store.M)
	}
	fc, err := LoadFileConfigE()
	if err != nil {
		t.Fatal(err)
	}
	if fc.GeminiAPIKey != "keyring:gemini" || fc.Subagent.APIKey != "keyring:subagent" || fc.DeepSeekAPIKey != "keyring:deepseek" {
		t.Fatalf("config after migrate: %+v %+v", fc, fc.Subagent)
	}
	if again, err := MigrateKeys(); err != nil || len(again) != 0 {
		t.Fatalf("second migrate: %+v, %v", again, err)
	}

	removed, err := DeleteKey("gemini")
	if err != nil || !removed {
		t.Fatalf("DeleteKey: %v %v", removed, err)
	}
	if _, ok := store.M["gemini"]; ok {
		t.Fatal("keychain entry still there")
	}
	if fc := LoadFileConfig(); fc.GeminiAPIKey != "" {
		t.Fatalf("reference not cleared: %q", fc.GeminiAPIKey)
	}
}

func TestSubagentKeyFromKeychain(t *testing.T) {
	isolateHome(t)
	t.Setenv(SubagentKeyEnv, "")
	t.Setenv("NVIDIA_API_KEY", "nvapi-main")
	t.Setenv("NIM_BASE_URL", "")
	useStore(t, &secrets.MapStore{M: map[string]string{"subagent": "nvapi-sub"}})

	// Implicit entry: a key saved with `aig key set subagent` is enough.
	spec, ok, err := ResolveSubagent(&FileConfig{}, "nim", "m")
	if err != nil || !ok || spec.APIKey != "nvapi-sub" || !spec.OwnKey {
		t.Fatalf("implicit: %+v ok=%v err=%v", spec, ok, err)
	}
	// A broken reference is an error, not a silent fallback to the main key.
	_, ok, err = ResolveSubagent(&FileConfig{Subagent: &SubagentConfig{APIKey: "keyring:missing"}}, "nim", "m")
	if !ok || err == nil {
		t.Fatalf("broken reference: ok=%v err=%v", ok, err)
	}
}

func TestSetJSONValueDelete(t *testing.T) {
	out, err := setJSONValue([]byte(`{"a":1,"subagent":{"api_key":"x","model":"m"}}`), []string{"subagent", "api_key"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "api_key") || !strings.Contains(string(out), `"model": "m"`) {
		t.Fatalf("got %s", out)
	}
	// Deleting under a missing object is a no-op, not a new object.
	out, err = setJSONValue([]byte(`{"a":1}`), []string{"subagent", "api_key"}, nil)
	if err != nil || strings.Contains(string(out), "subagent") {
		t.Fatalf("got %s, %v", out, err)
	}
}
