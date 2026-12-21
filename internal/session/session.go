// Package session manages local persistence of conversation history.
//
// Each session is stored as a JSON file in the user's data directory:
//
//	Linux/macOS : ~/.local/share/aig/sessions/
//	Windows     : %LocalAppData%/aig/sessions/
package session

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

// Session represents a single saved conversation thread.
type Session struct {
	ID        string        `json:"id"`
	Name      string        `json:"name"`
	CreatedAt time.Time     `json:"created_at"`
	UpdatedAt time.Time     `json:"updated_at"`
	Provider  string        `json:"provider"`
	Model     string        `json:"model"`
	History   []llm.Message `json:"history"`
}

// HasContent returns true if the session contains actual user/assistant conversation content.
func (s *Session) HasContent() bool {
	for _, msg := range s.History {
		if msg.Role != llm.RoleSystem {
			return true
		}
	}
	return false
}

// Dir returns the platform-appropriate directory for sessions, or
// $AIG_SESSION_DIR when set (evals keep their runs out of the history).
func Dir() string {
	if d := os.Getenv("AIG_SESSION_DIR"); d != "" {
		return d
	}
	// Standard XDG compliance
	home, err := os.UserHomeDir()
	if err != nil {
		// Fallback to cache directory
		cache, _ := os.UserCacheDir()
		return filepath.Join(cache, "aig", "sessions")
	}

	if runtime.GOOS == "windows" {
		localApp := os.Getenv("LocalAppData")
		if localApp != "" {
			return filepath.Join(localApp, "aig", "sessions")
		}
		return filepath.Join(home, "AppData", "Local", "aig", "sessions")
	}

	// Linux / macOS standard path
	return filepath.Join(home, ".local", "share", "aig", "sessions")
}

// GenerateID produces a unique session identifier combining a timestamp and
// a random 4-byte hex suffix to avoid collisions when sessions are created
// within the same second.
func GenerateID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return time.Now().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

// Save writes the session to disk.
func Save(s *Session) error {
	dir := Dir()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("session: cannot create directory: %w", err)
	}

	filename := filepath.Join(dir, s.ID+".json")
	if !s.HasContent() {
		// If the session has no actual conversation content, delete it if it exists
		if _, err := os.Stat(filename); err == nil {
			_ = os.Remove(filename)
		}
		return nil
	}

	s.UpdatedAt = time.Now()
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("session: failed to marshal: %w", err)
	}

	// Write to a temp file in the same directory, then rename over the target,
	// so a crash mid-write never leaves a truncated/corrupt session.
	tmp, err := os.CreateTemp(dir, s.ID+".*.tmp")
	if err != nil {
		return fmt.Errorf("session: failed to create temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("session: failed to write file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("session: failed to sync file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("session: failed to close file: %w", err)
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		cleanup()
		return fmt.Errorf("session: failed to chmod file: %w", err)
	}
	if err := os.Rename(tmpName, filename); err != nil {
		cleanup()
		return fmt.Errorf("session: failed to replace file: %w", err)
	}

	return nil
}

// Load reads a session by its ID.
func Load(id string) (*Session, error) {
	// Clean the ID of any directory traversal characters
	id = filepath.Base(id)
	id = strings.TrimSuffix(id, ".json")

	filename := filepath.Join(Dir(), id+".json")
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("session: failed to read %s: %w", id, err)
	}

	var s Session
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("session: failed to parse %s: %w", id, err)
	}

	return &s, nil
}

// LoadLatest returns the most recently updated session, or an error if none exist.
func LoadLatest() (*Session, error) {
	sessions, err := List()
	if err != nil {
		return nil, err
	}
	if len(sessions) == 0 {
		return nil, fmt.Errorf("no saved sessions found")
	}
	return &sessions[0], nil
}

// List returns all saved sessions, sorted from newest to oldest (by UpdatedAt).
func List() ([]Session, error) {
	dir := Dir()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("session: failed to list directory: %w", err)
	}

	var sessions []Session
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		id := strings.TrimSuffix(entry.Name(), ".json")
		s, err := Load(id)
		if err != nil {
			// Skip corrupt session files rather than failing the whole list
			continue
		}
		if !s.HasContent() {
			// Clean up legacy empty session files from disk
			filename := filepath.Join(dir, entry.Name())
			_ = os.Remove(filename)
			continue
		}
		sessions = append(sessions, *s)
	}

	// Sort newest first
	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].UpdatedAt.After(sessions[j].UpdatedAt)
	})

	return sessions, nil
}

// Delete removes a session file.
func Delete(id string) error {
	id = filepath.Base(id)
	id = strings.TrimSuffix(id, ".json")
	filename := filepath.Join(Dir(), id+".json")

	if err := os.Remove(filename); err != nil {
		return fmt.Errorf("session: failed to delete %s: %w", id, err)
	}
	return nil
}
