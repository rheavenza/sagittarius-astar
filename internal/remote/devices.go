package remote

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// PairingTTL is how long a pairing code can be used (once).
	PairingTTL = 10 * time.Minute
	// DeviceIdle: a device that hasn't connected for this long must pair again.
	DeviceIdle = 90 * 24 * time.Hour

	maxPairings   = 16
	maxDeviceName = 60
)

// Device is a phone paired for access from outside the private network. Its
// private key never leaves the phone's browser.
type Device struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Key      string    `json:"key"` // P-256 public key, uncompressed point, base64url
	Created  time.Time `json:"created"`
	LastSeen time.Time `json:"last_seen"`
}

// DeviceStore holds the paired devices (a JSON file) and the pending pairing
// codes (memory only). It is safe for concurrent use.
type DeviceStore struct {
	path         string
	recoveryPath string // next to path
	now          func() time.Time

	mu       sync.Mutex
	devices  []Device
	pairings map[string]time.Time // code → expiry
	recovery []string             // hashes of the unused recovery codes
}

// OpenDevices loads the store at path; a missing file is an empty store.
func OpenDevices(path string) (*DeviceStore, error) {
	s := &DeviceStore{path: path, recoveryPath: filepath.Join(filepath.Dir(path), "relay_recovery.json"), now: time.Now, pairings: map[string]time.Time{}}
	var err error
	if s.recovery, err = readRecovery(s.recoveryPath); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.devices); err != nil {
		return nil, errors.New(path + ": " + err.Error())
	}
	return s, nil
}

// save replaces the devices with next, on disk first. Caller holds s.mu.
func (s *DeviceStore) save(next []Device) error {
	if err := writeJSONFile(s.path, next); err != nil {
		return err
	}
	s.devices = next
	return nil
}

// writeJSONFile atomically writes v to a file only the user can read.
func writeJSONFile(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".relay-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	return err
}

// NewPairing returns a one-time pairing code and when it expires.
func (s *DeviceStore) NewPairing() (string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for c, exp := range s.pairings {
		if !now.Before(exp) {
			delete(s.pairings, c)
		}
	}
	if len(s.pairings) >= maxPairings {
		return "", time.Time{}, errors.New("too many pending pairing codes; wait for them to expire")
	}
	code, exp := NewToken(), now.Add(PairingTTL)
	s.pairings[code] = exp
	return code, exp, nil
}

var (
	errPairing = errors.New("this code is not valid: it was already used, replaced or has expired")
	errDevice  = errors.New("unknown device")
)

// Pair registers a device that presents a valid code and proves that it
// holds key's private half by signing the challenge. code is a pairing code,
// spent even if the rest fails, or a recovery code.
func (s *DeviceStore) Pair(code, name, key, host, nonce, sig string) (Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.pairings[code]
	delete(s.pairings, code)
	now := s.now()
	if ok && !now.Before(exp) {
		return Device{}, errPairing
	}
	if !verifyDevice(key, host, nonce, sig) {
		return Device{}, errors.New("bad device key")
	}
	if !ok {
		valid, err := s.spendRecovery(code)
		if err != nil {
			return Device{}, errors.New("the relay could not use the recovery code")
		}
		if !valid {
			return Device{}, errPairing
		}
	}
	d := Device{ID: NewToken()[:16], Name: cleanName(name), Key: key, Created: now, LastSeen: now}
	if err := s.save(append(append([]Device(nil), s.devices...), d)); err != nil {
		return Device{}, errors.New("the relay could not save the device")
	}
	return d, nil
}

// Auth checks a device's answer to the challenge.
func (s *DeviceStore) Auth(id, host, nonce, sig string) (Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for i, d := range s.devices {
		if d.ID != id {
			continue
		}
		if now.Sub(d.LastSeen) > DeviceIdle || !verifyDevice(d.Key, host, nonce, sig) {
			return Device{}, errDevice
		}
		next := append([]Device(nil), s.devices...)
		next[i].LastSeen = now
		if err := s.save(next); err != nil {
			return Device{}, errors.New("the relay could not update the device")
		}
		return next[i], nil
	}
	return Device{}, errDevice
}

// Revoke removes a device. It reports whether the device existed.
func (s *DeviceStore) Revoke(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make([]Device, 0, len(s.devices))
	for _, d := range s.devices {
		if d.ID != id {
			next = append(next, d)
		}
	}
	if len(next) == len(s.devices) {
		return false, nil
	}
	return true, s.save(next)
}

func (s *DeviceStore) has(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.devices {
		if d.ID == id {
			return true
		}
	}
	return false
}

// List returns the paired devices, the most recently used first.
func (s *DeviceStore) List() []Device {
	s.mu.Lock()
	out := append([]Device{}, s.devices...)
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].LastSeen.After(out[j].LastSeen) })
	return out
}

// cleanName makes a name sent by a device safe to print in a terminal.
func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return -1
		}
		return r
	}, s)
	if len(s) > maxDeviceName {
		s = s[:maxDeviceName]
	}
	if s = strings.TrimSpace(s); s == "" {
		return "phone"
	}
	return s
}

// deviceMessage is what a device signs: bound to this protocol, to the
// relay's public host and to one connection's nonce. app.js builds the same.
func deviceMessage(host, nonce string) []byte {
	return []byte("aig-remote-device-v1\n" + host + "\n" + nonce)
}

// verifyDevice checks an ECDSA P-256/SHA-256 signature as WebCrypto makes it
// (r || s, 32 bytes each).
func verifyDevice(key, host, nonce, sig string) bool {
	kb, err := base64.RawURLEncoding.DecodeString(key)
	if err != nil {
		return false
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), kb)
	if err != nil {
		return false
	}
	sb, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || len(sb) != 64 {
		return false
	}
	sum := sha256.Sum256(deviceMessage(host, nonce))
	return ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sb[:32]), new(big.Int).SetBytes(sb[32:]))
}
