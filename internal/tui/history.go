package tui

// Prompt history: ↑/↓ on the input recall earlier prompts, like a shell.
// Prompts (including slash commands) are kept across sessions in
// history.jsonl next to the sessions directory, one JSON string per line so
// multi-line prompts survive.

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/clitorhea/sagittarius-astar.git/internal/session"
)

// maxPromptHistory caps the history file; older prompts are dropped.
const maxPromptHistory = 500

// promptHistory is shared by value copies of the Model, so it lives behind
// a pointer.
type promptHistory struct {
	path    string
	entries []string // oldest first
	idx     int      // position while browsing; len(entries) means "not browsing"
	draft   string   // what was typed before browsing started
}

func promptHistoryPath() string {
	return filepath.Join(filepath.Dir(session.Dir()), "history.jsonl")
}

func loadPromptHistory(path string) *promptHistory {
	h := &promptHistory{path: path}
	if f, err := os.Open(path); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			var s string
			if json.Unmarshal(sc.Bytes(), &s) == nil && s != "" {
				h.entries = append(h.entries, s)
			}
		}
		f.Close()
	}
	if len(h.entries) > maxPromptHistory {
		h.entries = h.entries[len(h.entries)-maxPromptHistory:]
	}
	h.idx = len(h.entries)
	return h
}

// add records a submitted prompt (consecutive duplicates are kept once) and
// stops browsing.
func (h *promptHistory) add(s string) {
	if h == nil {
		return
	}
	s = strings.TrimSpace(s)
	if s != "" && (len(h.entries) == 0 || h.entries[len(h.entries)-1] != s) {
		h.entries = append(h.entries, s)
		if len(h.entries) > maxPromptHistory {
			h.entries = h.entries[len(h.entries)-maxPromptHistory:]
			h.save()
		} else {
			h.appendLine(s)
		}
	}
	h.reset()
}

func (h *promptHistory) reset() {
	h.idx = len(h.entries)
	h.draft = ""
}

func (h *promptHistory) browsing() bool { return h != nil && h.idx < len(h.entries) }

// prev returns the previous (older) prompt; current is the text being
// replaced, kept as the draft when browsing starts.
func (h *promptHistory) prev(current string) (string, bool) {
	if h == nil || h.idx == 0 {
		return "", false
	}
	if !h.browsing() {
		h.draft = current
	}
	h.idx--
	return h.entries[h.idx], true
}

// next returns the next (newer) prompt, or the draft after the newest one.
func (h *promptHistory) next() (string, bool) {
	if !h.browsing() {
		return "", false
	}
	h.idx++
	if h.idx == len(h.entries) {
		d := h.draft
		h.draft = ""
		return d, true
	}
	return h.entries[h.idx], true
}

func (h *promptHistory) appendLine(s string) {
	if h.path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(h.path), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(h.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	b, _ := json.Marshal(s)
	_, _ = f.Write(append(b, '\n'))
}

func (h *promptHistory) save() {
	if h.path == "" {
		return
	}
	var b strings.Builder
	for _, e := range h.entries {
		j, _ := json.Marshal(e)
		b.Write(j)
		b.WriteByte('\n')
	}
	if err := os.MkdirAll(filepath.Dir(h.path), 0o700); err == nil {
		_ = os.WriteFile(h.path, []byte(b.String()), 0o600)
	}
}

// recallPrompt handles ↑/↓ on the input. It only takes over while the input
// is a single line (or already showing a recalled prompt), so the arrows
// still move the cursor inside a multi-line draft.
func (m *Model) recallPrompt(older bool) bool {
	if m.prompts == nil || (m.mentions != nil && len(m.mentions.sugg) > 0) {
		return false
	}
	if !m.prompts.browsing() && strings.Contains(m.textarea.Value(), "\n") {
		return false
	}
	var s string
	var ok bool
	if older {
		s, ok = m.prompts.prev(m.textarea.Value())
	} else {
		s, ok = m.prompts.next()
	}
	if !ok {
		return false
	}
	m.textarea.SetValue(s)
	m.textarea.CursorEnd()
	return true
}
