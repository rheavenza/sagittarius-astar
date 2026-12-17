package session

import (
	"strings"
	"testing"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

func msgs(pairs ...string) []llm.Message {
	var out []llm.Message
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, llm.Message{Role: pairs[i], Content: pairs[i+1]})
	}
	return out
}

func ids(ms []Match) string {
	var s []string
	for _, m := range ms {
		s = append(s, m.ID)
	}
	return strings.Join(s, ",")
}

func TestIndexFind(t *testing.T) {
	ix := NewIndex([]Session{
		{ID: "a", Name: "Docker setup", History: msgs(llm.RoleUser, "How do I run Postgres in a container?", llm.RoleAssistant, "Use podman run …")},
		{ID: "b", Name: "Untitled", History: msgs(llm.RoleSystem, "docker docker", llm.RoleUser, "fix the flaky test", llm.RoleTool, "postgres log")},
		{ID: "c", Name: "Retry logic", History: msgs(llm.RoleUser, "Where is the retry logic for Postgres?")},
	})
	cases := map[string]string{
		"":                "a,b,c",
		"docker":          "a",   // name; system messages aren't searched
		"POSTGRES":        "a,c", // case ignored; tool output isn't searched
		"postgres retry":  "c",   // every word must match
		"docker postgres": "a",   // across name and messages
		"kubernetes":      "",
	}
	for q, want := range cases {
		if got := ids(ix.Find(q)); got != want {
			t.Errorf("Find(%q) = %q, want %q", q, got, want)
		}
	}
	if m := ix.Find("podman"); len(m) != 1 || m[0].Snippet != "Use podman run …" {
		t.Errorf("snippet = %+v", m)
	}
	if m := ix.Find("docker"); m[0].Snippet != "" {
		t.Errorf("name-only match should have no snippet: %q", m[0].Snippet)
	}
}

func TestCutAround(t *testing.T) {
	long := strings.Repeat("word ", 40) + "NEEDLE" + strings.Repeat(" tail", 40)
	at := strings.Index(long, "NEEDLE")
	got := cutAround(long, at, len("NEEDLE"))
	if !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "…") || !strings.Contains(got, "NEEDLE") {
		t.Errorf("cutAround = %q", got)
	}
	if n := len([]rune(got)); n > snippetWidth+2 {
		t.Errorf("snippet too long: %d runes", n)
	}
	if got := cutAround("line one\n\n\tline  two", 0, 4); got != "line one line two" {
		t.Errorf("whitespace not collapsed: %q", got)
	}
	// Multi-byte text before the match.
	s := "héllo wörld ünïcode match here"
	if got := cutAround(s, strings.Index(s, "match"), 5); got != s {
		t.Errorf("unicode = %q", got)
	}
}

func TestSnippetWhenLowercaseChangesLength(t *testing.T) {
	// "İ" (2 bytes) lower-cases to "i̇" (3 bytes): offsets come from the
	// lower-cased copy, so the snippet uses it.
	ix := NewIndex([]Session{{ID: "x", History: msgs(llm.RoleUser, "İstanbul trip plan")}})
	if m := ix.Find("trip"); len(m) != 1 || !strings.Contains(m[0].Snippet, "trip plan") {
		t.Errorf("got %+v", m)
	}
}

func TestSearchAndExists(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, s := range []*Session{
		{ID: "20260101-000000-aaaa", Name: "old", History: msgs(llm.RoleUser, "kde wayland question")},
		{ID: "20260102-000000-bbbb", Name: "new", History: msgs(llm.RoleUser, "wayland again")},
	} {
		if err := Save(s); err != nil {
			t.Fatal(err)
		}
	}
	// Save stamps UpdatedAt, so the second session is the newest.
	got, err := Search("wayland")
	if err != nil || ids(got) != "20260102-000000-bbbb,20260101-000000-aaaa" {
		t.Fatalf("Search = %q, %v (want newest first)", ids(got), err)
	}
	if !Exists("20260101-000000-aaaa") || Exists("nope") || Exists("../x") || Exists("") {
		t.Error("Exists")
	}
}
