package remote

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
)

// Recovery codes pair a phone when no pairing link can be made: each works
// once, from anywhere, and doesn't expire. Only their hashes are stored.

const (
	// RecoveryCodes is how many codes NewRecovery makes.
	RecoveryCodes = 5

	recoveryLen = 16 // symbols of 5 bits: 80 bits
	// Crockford's base32: no I, L, O or U.
	recoveryAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
)

func newRecoveryCode() string {
	b := make([]byte, recoveryLen)
	_, _ = rand.Read(b)
	var sb strings.Builder
	for i, c := range b {
		if i > 0 && i%4 == 0 {
			sb.WriteByte('-')
		}
		sb.WriteByte(recoveryAlphabet[c%32]) // 256 is a multiple of 32: unbiased
	}
	return sb.String()
}

// hashRecovery returns the stored form of a code as a person may type it
// (any case, with or without dashes), or "" if it can't be one. A plain hash
// is enough: the codes are random, not chosen.
func hashRecovery(code string) string {
	code = strings.NewReplacer("-", "", " ", "", "O", "0", "I", "1", "L", "1").Replace(strings.ToUpper(code))
	if len(code) != recoveryLen || strings.Trim(code, recoveryAlphabet) != "" {
		return ""
	}
	sum := sha256.Sum256([]byte("aig-recovery-v1\n" + code))
	return hex.EncodeToString(sum[:])
}

func readRecovery(path string) (hashes []string, err error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &hashes); err != nil {
		return nil, errors.New(path + ": " + err.Error())
	}
	return hashes, nil
}

// saveRecovery replaces the hashes, on disk first. Caller holds s.mu.
func (s *DeviceStore) saveRecovery(next []string) error {
	if err := writeJSONFile(s.recoveryPath, next); err != nil {
		return err
	}
	s.recovery = next
	return nil
}

// NewRecovery makes a new set of codes; all earlier ones stop working.
func (s *DeviceStore) NewRecovery() ([]string, error) {
	codes, hashes := make([]string, RecoveryCodes), make([]string, RecoveryCodes)
	for i := range codes {
		codes[i] = newRecoveryCode()
		hashes[i] = hashRecovery(codes[i])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.saveRecovery(hashes); err != nil {
		return nil, err
	}
	return codes, nil
}

// RecoveryLeft is the number of unused codes.
func (s *DeviceStore) RecoveryLeft() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.recovery)
}

// spendRecovery uses up code. It reports whether it was valid; a code that
// can't be recorded as used is not accepted. Caller holds s.mu.
func (s *DeviceStore) spendRecovery(code string) (bool, error) {
	h := hashRecovery(code)
	i := slices.Index(s.recovery, h)
	if h == "" || i < 0 {
		return false, nil
	}
	next := slices.Delete(slices.Clone(s.recovery), i, i+1)
	if err := s.saveRecovery(next); err != nil {
		return false, err
	}
	return true, nil
}
