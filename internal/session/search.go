package session

import (
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

// Match is a session found by Index.Find.
type Match struct {
	Session
	// Snippet is the text around the first query word in the first message
	// that contains it, on one line; empty when the query is empty or
	// matched only the name.
	Snippet string
}

// Index makes repeated searches over a fixed list of sessions cheap (the
// TUI filters it on every key press): the searchable text is lower-cased
// once.
type Index struct {
	sessions []Session
	names    []string   // lower-case
	texts    [][]string // lower-case user / assistant messages
}

// NewIndex indexes sessions, keeping their order.
func NewIndex(sessions []Session) *Index {
	ix := &Index{sessions: sessions, names: make([]string, len(sessions)), texts: make([][]string, len(sessions))}
	for i, s := range sessions {
		ix.names[i] = strings.ToLower(s.Name)
		for _, m := range s.History {
			if m.Role == llm.RoleUser || m.Role == llm.RoleAssistant {
				ix.texts[i] = append(ix.texts[i], strings.ToLower(m.Content))
			}
		}
	}
	return ix
}

// Find returns the sessions that contain every word of query (case
// ignored) in their name or their user / assistant messages, in index
// order. An empty query matches every session.
func (ix *Index) Find(query string) []Match {
	terms := strings.Fields(strings.ToLower(query))
	var out []Match
	for i, s := range ix.sessions {
		if !ix.matches(i, terms) {
			continue
		}
		m := Match{Session: s}
		if len(terms) > 0 {
			m.Snippet = ix.snippet(i, terms[0])
		}
		out = append(out, m)
	}
	return out
}

func (ix *Index) matches(i int, terms []string) bool {
	for _, t := range terms {
		found := strings.Contains(ix.names[i], t)
		for _, txt := range ix.texts[i] {
			if found {
				break
			}
			found = strings.Contains(txt, t)
		}
		if !found {
			return false
		}
	}
	return true
}

// snippetWidth is the snippet length in runes (before the "…" marks).
const snippetWidth = 80

func (ix *Index) snippet(i int, term string) string {
	k := 0 // index among user / assistant messages
	for _, m := range ix.sessions[i].History {
		if m.Role != llm.RoleUser && m.Role != llm.RoleAssistant {
			continue
		}
		lower := ix.texts[i][k]
		k++
		at := strings.Index(lower, term)
		if at < 0 {
			continue
		}
		text := m.Content
		if len(lower) != len(text) {
			// Lower-casing changed byte lengths: offsets only fit the
			// lower-cased copy.
			text = lower
		}
		return cutAround(text, at, len(term))
	}
	return ""
}

// cutAround returns about snippetWidth runes of s around s[at:at+n],
// whitespace collapsed to single spaces, with "…" where it was cut.
func cutAround(s string, at, n int) string {
	before := []rune(s[:at])
	match := []rune(s[at : at+n])
	after := []rune(s[at+n:])
	lead := min(len(before), max((snippetWidth-len(match))/3, 0))
	tail := min(len(after), max(snippetWidth-len(match)-lead, 0))
	out := collapse(string(before[len(before)-lead:]) + string(match) + string(after[:tail]))
	if lead < len(before) {
		out = "…" + strings.TrimLeft(out, " ")
	}
	if tail < len(after) {
		out = strings.TrimRight(out, " ") + "…"
	}
	return strings.TrimSpace(out)
}

func collapse(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	if space {
		b.WriteByte(' ')
	}
	return b.String()
}

// Search lists the saved sessions (newest first) that match query; see
// Index.Find.
func Search(query string) ([]Match, error) {
	sessions, err := List()
	if err != nil {
		return nil, err
	}
	return NewIndex(sessions).Find(query), nil
}

// Exists reports whether a session file with this ID is saved.
func Exists(id string) bool {
	if id == "" || id != filepath.Base(id) || strings.HasPrefix(id, ".") {
		return false
	}
	_, err := os.Stat(filepath.Join(Dir(), strings.TrimSuffix(id, ".json")+".json"))
	return err == nil
}
