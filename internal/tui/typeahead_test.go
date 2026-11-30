package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
)

func (d *driver) typeText(s string) {
	d.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
}

func userMessages(h []llm.Message) []string {
	var out []string
	for _, m := range h {
		if m.Role == llm.RoleUser {
			out = append(out, m.Content)
		}
	}
	return out
}

func TestTypeAheadQueuesAndSendsAfterTurn(t *testing.T) {
	d := newDriver(t, &fakeProvider{replies: []scripted{{tokens: []string{"one"}}, {tokens: []string{"two"}}}})
	d.submit("first")
	if d.m.appState != stateStreaming {
		t.Fatalf("state = %d, want streaming", d.m.appState)
	}
	d.typeText("second")
	if !strings.Contains(reANSI.ReplaceAllString(d.m.inputView(), ""), "second") {
		t.Fatalf("typed text not shown during the turn:\n%s", d.m.inputView())
	}
	d.key(tea.KeyEnter)
	if d.m.queued != "second" || d.m.textarea.Value() != "" {
		t.Fatalf("queued=%q input=%q", d.m.queued, d.m.textarea.Value())
	}
	if !strings.Contains(reANSI.ReplaceAllString(d.m.inputView(), ""), "⏳ queued: second · Esc to edit") {
		t.Errorf("queue line missing:\n%s", d.m.inputView())
	}

	d.runUntil("both turns", func(m Model) bool { return idle(m) && len(userMessages(m.history)) == 2 })
	if got := userMessages(d.m.history); got[1] != "second" {
		t.Fatalf("user messages = %q", got)
	}
	d.runUntil("second reply", func(m Model) bool { return idle(m) && strings.Contains(output(m), "two") })
	assertAnswered(t, d.m.history)
}

func TestTypeAheadEscEditsQueuedMessage(t *testing.T) {
	d := newDriver(t, &fakeProvider{replies: []scripted{{tokens: []string{"one"}}}})
	d.submit("first")
	d.typeText("queued")
	d.key(tea.KeyEnter)
	d.typeText("more")
	d.key(tea.KeyEsc)
	if d.m.queued != "" || d.m.textarea.Value() != "queued\nmore" {
		t.Fatalf("Esc: queued=%q input=%q", d.m.queued, d.m.textarea.Value())
	}
	d.runUntil("idle", idle)
	if n := len(userMessages(d.m.history)); n != 1 {
		t.Fatalf("an unqueued message was sent (%d user messages)", n)
	}
	if d.m.textarea.Value() != "queued\nmore" {
		t.Errorf("draft lost after the turn: %q", d.m.textarea.Value())
	}
}

func TestTypeAheadCtrlCKeepsMessageUnsent(t *testing.T) {
	d := newDriver(t, &fakeProvider{replies: []scripted{{tokens: []string{"a", "b", "c"}}}})
	d.submit("first")
	d.typeText("next")
	d.key(tea.KeyEnter)
	d.key(tea.KeyCtrlC)
	if d.m.queued != "" || d.m.textarea.Value() != "next" {
		t.Fatalf("Ctrl+C: queued=%q input=%q", d.m.queued, d.m.textarea.Value())
	}
	d.runUntil("idle", idle)
	if n := len(userMessages(d.m.history)); n != 1 {
		t.Fatalf("cancelled turn sent the queued message (%d user messages)", n)
	}
}

func TestTypeAheadQueuedSlashCommandRuns(t *testing.T) {
	d := newDriver(t, &fakeProvider{replies: []scripted{{tokens: []string{"one"}}}})
	d.submit("first")
	d.typeText("/mode auto")
	d.key(tea.KeyEnter)
	d.runUntil("idle", idle)
	if d.m.agent.AutoApprove() != true {
		t.Fatal("queued /mode auto did not run after the turn")
	}
}

func TestTurnInputFitsTerminal(t *testing.T) {
	d := newDriver(t, &fakeProvider{replies: []scripted{{tokens: []string{"one"}}}})
	d.submit("first")
	d.typeText("queued message that is fairly long so it has to be truncated somewhere")
	d.key(tea.KeyEnter)
	for _, size := range [][2]int{{120, 40}, {80, 24}, {40, 12}} {
		d.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		lines := frameLines(d.m)
		if len(lines) != size[1] {
			t.Errorf("@%dx%d: frame has %d lines", size[0], size[1], len(lines))
		}
		for i, l := range lines {
			if w := lipgloss.Width(l); w > size[0] {
				t.Errorf("@%dx%d: line %d is %d wide", size[0], size[1], i, w)
			}
		}
	}
	d.runUntil("idle", idle)
}
