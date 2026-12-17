package main

// aig --list-sessions [query]: saved sessions, newest first, whose name or
// user / assistant messages contain every word of the query.

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"

	"github.com/clitorhea/sagittarius-astar.git/internal/session"
)

type sessionListing struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	UpdatedAt time.Time `json:"updated_at"`
	Provider  string    `json:"provider,omitempty"`
	Model     string    `json:"model,omitempty"`
	Messages  int       `json:"messages"`
	Snippet   string    `json:"snippet,omitempty"`
}

// listSessions prints the matches (text or json) and exits 1 when there
// are none, like grep.
func listSessions(w io.Writer, args []string) error {
	format := flagOutputFormat
	if format != "text" && format != "json" {
		return fmt.Errorf("--list-sessions supports --output-format text | json, not %q", format)
	}
	matches, err := session.Search(strings.Join(args, " "))
	if err != nil {
		return err
	}
	if format == "json" {
		out := make([]sessionListing, 0, len(matches))
		for _, m := range matches {
			out = append(out, sessionListing{m.ID, m.Name, m.UpdatedAt, m.Provider, m.Model, len(m.History), m.Snippet})
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			return err
		}
	} else {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		for _, m := range matches {
			name := printable(m.Name)
			if name == "" {
				name = "Untitled"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", m.ID, m.UpdatedAt.Local().Format("2006-01-02 15:04"), printable(m.Model), name)
			if m.Snippet != "" {
				fmt.Fprintf(tw, "\t%s\n", printable(m.Snippet))
			}
		}
		if err := tw.Flush(); err != nil {
			return err
		}
	}
	if len(matches) == 0 {
		msg := ""
		if format == "text" {
			msg = "no matching sessions"
		}
		return &exitError{code: 1, msg: msg}
	}
	return nil
}

// printable drops control characters (escape sequences in a session name
// or message must not reach the terminal) and flattens whitespace.
func printable(s string) string {
	return oneLine(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s))
}
