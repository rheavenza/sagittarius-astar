// Package secrets keeps API keys in the operating system's secure store:
// Windows Credential Manager, the macOS Keychain, or the Secret Service on
// Linux (GNOME Keyring, KWallet 5.97+, KeePassXC). None of them needs admin
// rights; entries belong to the current user.
//
// The store can be missing (headless Linux without a Secret Service, a
// locked-down container), so every call can fail with ErrUnavailable and
// callers fall back to environment variables or config.json. Set
// AIG_NO_KEYRING=1 to never touch the store.
package secrets

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/zalando/go-keyring"
)

// Service is the service name every aig entry is stored under. On Windows
// the Credential Manager target is "aig:<name>".
const Service = "aig"

// DisableEnv turns the store off when set to a non-empty value other than 0.
const DisableEnv = "AIG_NO_KEYRING"

var (
	// ErrNotFound: the store works but has no entry of that name.
	ErrNotFound = errors.New("not found in the keychain")
	// ErrUnavailable wraps every failure to reach the store itself.
	ErrUnavailable = errors.New("keychain unavailable")
)

// Store is the backend. The default talks to the OS; tests swap in a map.
type Store interface {
	Get(name string) (string, error)
	Set(name, value string) error
	Delete(name string) error
}

type osStore struct{}

func (osStore) Get(name string) (string, error) { return keyring.Get(Service, name) }
func (osStore) Set(name, value string) error    { return keyring.Set(Service, name, value) }
func (osStore) Delete(name string) error        { return keyring.Delete(Service, name) }

// Timeout bounds one call to the store: a Secret Service that D-Bus tries
// to activate and never answers would otherwise block for ~25 s.
var Timeout = 5 * time.Second

// cacheTTL is how long a lookup is reused. Keys are resolved on every
// request in the TUI, and the macOS store spawns a process per lookup.
const cacheTTL = 30 * time.Second

var (
	mu      sync.Mutex
	backend Store = osStore{}
	cache         = map[string]cached{}
	now           = time.Now
)

type cached struct {
	value string
	err   error
	at    time.Time
}

// Use replaces the backend (for tests) and returns a function restoring it.
func Use(s Store) (restore func()) {
	mu.Lock()
	prev := backend
	backend = s
	cache = map[string]cached{}
	mu.Unlock()
	return func() {
		mu.Lock()
		backend = prev
		cache = map[string]cached{}
		mu.Unlock()
	}
}

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ValidName reports whether name can be used for an entry: lower-case
// letters, digits, '.', '_' and '-', at most 64 characters.
func ValidName(name string) bool { return nameRE.MatchString(name) }

func disabled() bool {
	v := strings.TrimSpace(os.Getenv(DisableEnv))
	return v != "" && v != "0"
}

// Backend is a human name for the store on this OS.
func Backend() string {
	switch runtime.GOOS {
	case "windows":
		return "Windows Credential Manager"
	case "darwin":
		return "macOS Keychain"
	default:
		return "Secret Service (GNOME Keyring / KWallet)"
	}
}

// call runs f with Timeout, mapping store errors onto ErrNotFound /
// ErrUnavailable.
func call(f func() (string, error)) (string, error) {
	if disabled() {
		return "", fmt.Errorf("%w: turned off by %s", ErrUnavailable, DisableEnv)
	}
	type res struct {
		v   string
		err error
	}
	ch := make(chan res, 1)
	go func() {
		v, err := f()
		ch <- res{v, err}
	}()
	select {
	case r := <-ch:
		switch {
		case r.err == nil:
			return r.v, nil
		case errors.Is(r.err, keyring.ErrNotFound), errors.Is(r.err, ErrNotFound):
			return "", ErrNotFound
		case errors.Is(r.err, ErrUnavailable):
			return "", r.err
		default:
			return "", fmt.Errorf("%w: %v", ErrUnavailable, r.err)
		}
	case <-time.After(Timeout):
		return "", fmt.Errorf("%w: no answer from %s within %s", ErrUnavailable, Backend(), Timeout)
	}
}

// Get returns the secret stored under name.
func Get(name string) (string, error) {
	mu.Lock()
	if c, ok := cache[name]; ok && now().Sub(c.at) < cacheTTL {
		mu.Unlock()
		return c.value, c.err
	}
	b := backend
	mu.Unlock()

	v, err := call(func() (string, error) { return b.Get(name) })
	v = strings.TrimSpace(v)
	if err == nil && v == "" {
		err = ErrNotFound
	}
	mu.Lock()
	cache[name] = cached{v, err, now()}
	mu.Unlock()
	return v, err
}

// Set stores value under name, replacing any previous value.
func Set(name, value string) error {
	if !ValidName(name) {
		return fmt.Errorf("invalid key name %q (use lower-case letters, digits, '.', '_' or '-')", name)
	}
	mu.Lock()
	b := backend
	delete(cache, name)
	mu.Unlock()
	_, err := call(func() (string, error) { return "", b.Set(name, value) })
	return err
}

// Delete removes the entry. A missing entry returns ErrNotFound.
func Delete(name string) error {
	mu.Lock()
	b := backend
	delete(cache, name)
	mu.Unlock()
	_, err := call(func() (string, error) { return "", b.Delete(name) })
	return err
}

// MapStore is an in-memory Store for tests. A non-nil Err makes every call
// fail with it.
type MapStore struct {
	mu  sync.Mutex
	M   map[string]string
	Err error
}

func (s *MapStore) Get(name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Err != nil {
		return "", s.Err
	}
	v, ok := s.M[name]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (s *MapStore) Set(name, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Err != nil {
		return s.Err
	}
	if s.M == nil {
		s.M = map[string]string{}
	}
	s.M[name] = value
	return nil
}

func (s *MapStore) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Err != nil {
		return s.Err
	}
	if _, ok := s.M[name]; !ok {
		return ErrNotFound
	}
	delete(s.M, name)
	return nil
}
