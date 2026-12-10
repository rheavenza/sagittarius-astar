package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/session"
)

func saveSessions(t *testing.T, ss ...*session.Session) {
	t.Helper()
	for _, s := range ss {
		if err := session.Save(s); err != nil {
			t.Fatal(err)
		}
	}
}

func userMsg(s string) []llm.Message { return []llm.Message{{Role: llm.RoleUser, Content: s}} }

func typeText(d *driver, s string) {
	for _, r := range s {
		if r == ' ' {
			d.key(tea.KeySpace)
		} else {
			d.send(runeKey(r))
		}
	}
}

func TestSessionPickerSearch(t *testing.T) {
	d := newDriver(t, nil) // sets a scratch HOME
	saveSessions(t,
		&session.Session{ID: "20260101-000000-aaaa", Name: "KDE tweaks", Provider: "deepseek", Model: "deepseek-v4-flash",
			History: userMsg("How do I fix fractional scaling on Wayland?\x1b[31m")},
		&session.Session{ID: "20260102-000000-bbbb", Name: "Go retry", History: userMsg("where is the retry logic")},
	)
	d.submit("/history")
	if d.m.appState != stateSelecting || len(d.m.selectionItems) != 2 {
		t.Fatalf("picker: state %v, %d items", d.m.appState, len(d.m.selectionItems))
	}
	typeText(d, "wayland scal")
	if len(d.m.selectionItems) != 1 || d.m.selectionItems[0].ID != "20260101-000000-aaaa" {
		t.Fatalf("search: %+v", d.m.selectionItems)
	}
	view := reANSI.ReplaceAllString(d.m.View(), "")
	if !strings.Contains(view, "Search: wayland scal") || !strings.Contains(view, "fractional scaling on Wayland") {
		t.Errorf("query or snippet missing:\n%s", view)
	}
	if strings.Contains(d.m.selectionItems[0].Detail, "\x1b") {
		t.Error("snippet not sanitized")
	}
	typeText(d, "zzz")
	if len(d.m.selectionItems) != 0 || !strings.Contains(reANSI.ReplaceAllString(d.m.View(), ""), "No matching sessions") {
		t.Fatalf("no-match: %+v", d.m.selectionItems)
	}
	for range 3 {
		d.key(tea.KeyBackspace)
	}
	if len(d.m.selectionItems) != 1 {
		t.Fatalf("backspace: %+v", d.m.selectionItems)
	}
	d.key(tea.KeyEnter)
	if d.m.activeSession.ID != "20260101-000000-aaaa" || d.m.activeModel != "deepseek-v4-flash" || d.m.appState != stateInput {
		t.Fatalf("load: session %s model %s state %v", d.m.activeSession.ID, d.m.activeModel, d.m.appState)
	}

	// /history <query> opens the picker already filtered.
	d.submit("/history retry")
	if len(d.m.selectionItems) != 1 || d.m.selectionQuery != "retry" {
		t.Fatalf("/history retry: %+v", d.m.selectionItems)
	}
	d.key(tea.KeyEsc)
}

func TestLoadByIDSwitchesModel(t *testing.T) {
	d := newDriver(t, nil)
	saveSessions(t, &session.Session{ID: "20260103-000000-cccc", Name: "x", Provider: "deepseek", Model: "deepseek-v4-pro", History: userMsg("hi")})
	d.submit("/load 20260103-000000-cccc")
	if d.m.activeSession.ID != "20260103-000000-cccc" || d.m.activeModel != "deepseek-v4-pro" {
		t.Fatalf("session %s model %s", d.m.activeSession.ID, d.m.activeModel)
	}
}

func TestSessionPickerDeleteKeepsSearch(t *testing.T) {
	d := newDriver(t, nil)
	saveSessions(t,
		&session.Session{ID: "20260104-000000-dddd", Name: "one", History: userMsg("podman build")},
		&session.Session{ID: "20260105-000000-eeee", Name: "two", History: userMsg("podman run")},
		&session.Session{ID: "20260106-000000-ffff", Name: "three", History: userMsg("unrelated")},
	)
	d.submit("/history podman")
	if len(d.m.selectionItems) != 2 {
		t.Fatalf("%+v", d.m.selectionItems)
	}
	d.key(tea.KeyDelete)
	if len(d.m.selectionItems) != 1 || session.Exists(d.m.selectionItems[0].ID) == false || d.m.selectionQuery != "podman" {
		t.Fatalf("after delete: %+v query %q", d.m.selectionItems, d.m.selectionQuery)
	}
	if n := len(d.m.sessionIndex.Find("")); n != 2 {
		t.Errorf("index should drop the deleted session: %d left", n)
	}
}
