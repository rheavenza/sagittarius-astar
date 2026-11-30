package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/clitorhea/sagittarius-astar.git/internal/agent"
)

func TestShiftTabDuringTurn(t *testing.T) {
	d := newDriver(t, nil)
	writeTurn(t, d, "f.txt") // turn is now waiting on a write approval
	shiftTab := tea.KeyMsg{Type: tea.KeyShiftTab}

	// ask → accept edits: more permissive, so it waits to settle.
	d.send(shiftTab)
	if d.m.agent.Mode() != agent.ModeDefault || d.m.pendingMode == nil {
		t.Fatalf("permissive change applied at once (mode=%v)", d.m.agent.Mode())
	}
	if b := reANSI.ReplaceAllString(d.m.modeBadge(), ""); b != "✎ accept edits…" {
		t.Errorf("badge = %q", b)
	}
	d.send(modeApplyMsg{seq: d.m.modeSeq})
	if d.m.agent.Mode() != agent.ModeAcceptEdits || d.m.pendingMode != nil {
		t.Fatalf("settled change not applied (mode=%v)", d.m.agent.Mode())
	}

	// accept edits → (auto) → ask in quick succession never enables auto.
	d.send(shiftTab)
	staleSeq := d.m.modeSeq
	d.send(shiftTab)
	if d.m.agent.Mode() != agent.ModeDefault || d.m.pendingMode != nil {
		t.Fatalf("stricter change should apply at once (mode=%v)", d.m.agent.Mode())
	}
	d.send(modeApplyMsg{seq: staleSeq}) // the tick from the first press
	if d.m.agent.Mode() != agent.ModeDefault {
		t.Fatalf("stale tick applied auto mode")
	}

	// The approval is still pending and answerable.
	if d.m.appState != stateConfirmingWrite {
		t.Fatalf("state = %d, want the write approval", d.m.appState)
	}
	d.send(runeKey('n'))
	d.runUntil("idle", idle)
}

func TestShiftTabDuringPlanTurn(t *testing.T) {
	d := newDriver(t, &fakeProvider{replies: []scripted{{tokens: []string{"plan"}}}})
	d.m.agent.SetPlanMode(true)
	d.submit("investigate")
	d.send(tea.KeyMsg{Type: tea.KeyShiftTab})
	if d.m.agent.PlanMode() || d.m.agent.Mode() != agent.ModeDefault {
		t.Fatal("plan mode should switch off for the next message")
	}
	if !strings.Contains(output(d.m), "this turn stays read-only") {
		t.Errorf("missing notice:\n%s", output(d.m))
	}
	d.runUntil("idle", idle)
}
