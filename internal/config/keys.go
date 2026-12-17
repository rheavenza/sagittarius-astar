package config

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/clitorhea/sagittarius-astar.git/internal/secrets"
)

// KeyRefPrefix marks a config value that names a keychain entry instead of
// holding the key: "nvidia_api_key": "keyring:nim".
const KeyRefPrefix = "keyring:"

// KeyRef returns the reference string for a keychain entry.
func KeyRef(name string) string { return KeyRefPrefix + name }

// ParseKeyRef reports whether v is a keychain reference and returns the
// entry name. "keychain:" is accepted as a synonym.
func ParseKeyRef(v string) (name string, ok bool) {
	v = strings.TrimSpace(v)
	for _, p := range []string{KeyRefPrefix, "keychain:"} {
		if len(v) > len(p) && strings.EqualFold(v[:len(p)], p) {
			return strings.TrimSpace(v[len(p):]), true
		}
	}
	return "", false
}

// KeySlot is one well-known API key: where it lives in config.json, its
// environment variable and its default keychain entry name.
type KeySlot struct {
	Name string   // keychain entry name and `aig key` argument: gemini, deepseek, nim, subagent
	Path []string // JSON path in config.json
	Env  string   // environment variable that overrides it
}

// Field is the config.json path in dotted form, e.g. "subagent.api_key".
func (s KeySlot) Field() string { return strings.Join(s.Path, ".") }

// KeySlots lists the well-known keys in display order.
func KeySlots() []KeySlot {
	return []KeySlot{
		{Name: "gemini", Path: []string{"gemini_api_key"}, Env: "GEMINI_API_KEY"},
		{Name: "deepseek", Path: []string{"deepseek_api_key"}, Env: "DEEPSEEK_API_KEY"},
		{Name: "nim", Path: []string{"nvidia_api_key"}, Env: "NVIDIA_API_KEY"},
		{Name: "subagent", Path: []string{"subagent", "api_key"}, Env: SubagentKeyEnv},
		{Name: "brave", Path: []string{"search", "brave_api_key"}, Env: "BRAVE_API_KEY"},
	}
}

// LookupKeySlot finds a slot by name; provider aliases ("nvidia") work.
func LookupKeySlot(name string) (KeySlot, bool) {
	n := strings.ToLower(strings.TrimSpace(name))
	if p := NormalizeProvider(n); p == ProviderNIM {
		n = string(p)
	}
	for _, s := range KeySlots() {
		if s.Name == n {
			return s, true
		}
	}
	return KeySlot{}, false
}

func slotForProvider(p ProviderName) (KeySlot, bool) {
	switch p {
	case ProviderGemini, ProviderDeepSeek, ProviderNIM:
		return LookupKeySlot(string(p))
	}
	return KeySlot{}, false
}

// ConfigValue is the raw config.json value of the slot ("" if unset).
func (s KeySlot) ConfigValue(fc *FileConfig) string {
	if fc == nil {
		return ""
	}
	switch s.Name {
	case "gemini":
		return strings.TrimSpace(fc.GeminiAPIKey)
	case "deepseek":
		return strings.TrimSpace(fc.DeepSeekAPIKey)
	case "nim":
		return strings.TrimSpace(fc.NvidiaAPIKey)
	case "subagent":
		if fc.Subagent != nil {
			return strings.TrimSpace(fc.Subagent.APIKey)
		}
	case "brave":
		if fc.Search != nil {
			return strings.TrimSpace(fc.Search.BraveAPIKey)
		}
	}
	return ""
}

// KeySource says where a resolved key came from.
type KeySource int

const (
	SourceNone      KeySource = iota
	SourceEnv                 // the slot's environment variable
	SourceKeychain            // a keyring: reference in config.json
	SourceImplicit            // the keychain entry named after the slot, config empty
	SourcePlaintext           // a plain-text key in config.json
)

// ResolvedKey is a key plus where it came from.
type ResolvedKey struct {
	Value  string
	Source KeySource
	Entry  string // keychain entry name, for SourceKeychain / SourceImplicit
	// Err is set when config.json points at the keychain but the entry
	// could not be read (missing entry, store unavailable).
	Err error
}

// Describe is a short human description of the source.
func (r ResolvedKey) Describe(s KeySlot) string {
	switch r.Source {
	case SourceEnv:
		return "$" + s.Env
	case SourceKeychain:
		return fmt.Sprintf("keychain (%s, from %s)", KeyRef(r.Entry), s.Field())
	case SourceImplicit:
		return fmt.Sprintf("keychain (%s)", KeyRef(r.Entry))
	case SourcePlaintext:
		return "config.json, plain text"
	}
	if r.Err != nil {
		return "error: " + r.Err.Error()
	}
	return "not set"
}

// ResolveKey resolves a slot: its environment variable, then config.json (a
// keyring: reference or a plain-text key), then the keychain entry named
// after the slot when config.json leaves it empty.
func ResolveKey(s KeySlot, fc *FileConfig) ResolvedKey {
	if v := strings.TrimSpace(os.Getenv(s.Env)); v != "" {
		return ResolvedKey{Value: v, Source: SourceEnv}
	}
	cv := s.ConfigValue(fc)
	if name, ok := ParseKeyRef(cv); ok {
		r := ResolvedKey{Source: SourceKeychain, Entry: name}
		v, err := secrets.Get(name)
		if err != nil {
			r.Source = SourceNone
			r.Err = keychainErr(s, name, err)
			return r
		}
		r.Value = v
		return r
	}
	if cv != "" {
		return ResolvedKey{Value: cv, Source: SourcePlaintext}
	}
	// Nothing configured: a key saved with `aig key set` whose reference
	// never made it into config.json still works. Store errors are not
	// reported here; the key is simply missing.
	if v, err := secrets.Get(s.Name); err == nil {
		return ResolvedKey{Value: v, Source: SourceImplicit, Entry: s.Name}
	}
	return ResolvedKey{}
}

func keychainErr(s KeySlot, name string, err error) error {
	if errors.Is(err, secrets.ErrNotFound) {
		return fmt.Errorf("%s is %q but %s has no entry %q: run `aig key set %s`, or set %s",
			s.Field(), KeyRef(name), secrets.Backend(), name, name, s.Env)
	}
	return fmt.Errorf("%s is %q but the keychain cannot be read (%v): set %s instead, or put the key in config.json",
		s.Field(), KeyRef(name), err, s.Env)
}

// SaveKey stores value in the keychain under name and, when name is a
// well-known slot, points that slot's config.json field at it (replacing a
// plain-text key there). It returns the slot, ok=false for a custom name.
// The keychain entry is read back before config.json changes, so a store
// that silently drops writes never costs the user their key.
func SaveKey(name, value string) (slot KeySlot, ok bool, err error) {
	value = stripKey(value)
	if value == "" {
		return slot, false, errors.New("empty key")
	}
	slot, ok = LookupKeySlot(name)
	if ok {
		name = slot.Name
	}
	if _, isRef := ParseKeyRef(value); isRef {
		return slot, ok, errors.New("that is a keychain reference, not a key")
	}
	if err := secrets.Set(name, value); err != nil {
		return slot, ok, err
	}
	if got, err := secrets.Get(name); err != nil || got != value {
		if err == nil {
			err = errors.New("the stored value reads back differently")
		}
		return slot, ok, fmt.Errorf("saved to %s but could not read it back: %w", secrets.Backend(), err)
	}
	if ok {
		ref := KeyRef(name)
		if err := SetConfigValue(slot.Path, &ref); err != nil {
			return slot, ok, fmt.Errorf("key saved in %s, but %w", secrets.Backend(), err)
		}
	}
	return slot, ok, nil
}

// stripKey trims whitespace and surrounding quotes from a pasted key.
func stripKey(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
		v = strings.TrimSpace(v[1 : len(v)-1])
	}
	return v
}

// DeleteKey removes the keychain entry and, for a well-known slot whose
// config.json field references it, clears that field. removed reports
// whether the keychain had the entry.
func DeleteKey(name string) (removed bool, err error) {
	slot, ok := LookupKeySlot(name)
	if ok {
		name = slot.Name
	}
	err = secrets.Delete(name)
	switch {
	case err == nil:
		removed = true
	case errors.Is(err, secrets.ErrNotFound):
		err = nil
	default:
		return false, err
	}
	if ok {
		fc, lerr := LoadFileConfigE()
		if lerr != nil {
			return removed, lerr
		}
		if ref, isRef := ParseKeyRef(slot.ConfigValue(fc)); isRef && ref == name {
			if err := SetConfigValue(slot.Path, nil); err != nil {
				return removed, err
			}
		}
	}
	return removed, nil
}

// Migration is the outcome for one slot of MigrateKeys.
type Migration struct {
	Slot KeySlot
	Err  error
}

// MigrateKeys moves every plain-text key in config.json into the keychain
// and replaces it with a reference. Slots without a plain-text key are
// skipped. It stops at the first keychain failure (the store is likely
// unavailable for all of them) and reports what was done so far.
func MigrateKeys() ([]Migration, error) {
	fc, err := LoadFileConfigE()
	if err != nil {
		return nil, err
	}
	var done []Migration
	for _, s := range KeySlots() {
		v := s.ConfigValue(fc)
		if _, isRef := ParseKeyRef(v); v == "" || isRef {
			continue
		}
		_, _, err := SaveKey(s.Name, v)
		done = append(done, Migration{Slot: s, Err: err})
		if err != nil {
			return done, err
		}
	}
	return done, nil
}
