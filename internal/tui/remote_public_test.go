package tui

import (
	"strings"
	"testing"

	"github.com/clitorhea/sagittarius-astar.git/internal/agent"
	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/remote"
)

func runCall(id, command string) scripted {
	return scripted{calls: []llm.ToolCall{{ID: id, Name: "run_command", Args: map[string]any{"command": command}}}}
}

// public applies a frame as if the relay had marked it as from outside.
func (d *driver) public(f remote.Frame) {
	f.Public = true
	nm, cmd := d.m.handleRemoteFrame(&f)
	d.m = nm
	if cmd != nil {
		d.queue = append(d.queue, cmd)
	}
}

func (d *driver) lastTool() string {
	out := ""
	for _, m := range d.m.history {
		if m.Role == llm.RoleTool {
			out = m.Content
		}
	}
	return out
}

func approving(m Model) bool { return m.approval != nil }

func TestPublicTurnHasNoSudo(t *testing.T) {
	d := newDriver(t, &fakeProvider{replies: []scripted{
		runCall("c1", "sudo id"), {tokens: []string{"ok"}},
		runCall("c2", "echo local"), {tokens: []string{"ok"}},
	}})
	d.m.remote = &remoteState{}
	d.public(remote.Frame{Type: remote.TypeMessage, Text: "become root"})
	if !d.m.agent.Restricted() {
		t.Fatal("a turn started from outside must be restricted")
	}
	d.pump("turn done", idle)
	if got := d.lastTool(); !strings.Contains(got, "sudo is blocked") {
		t.Fatalf("sudo result = %q", got)
	}

	// The next message typed at the terminal has normal rights again.
	d.submit("now me")
	if d.m.agent.Restricted() {
		t.Fatal("a local turn must not be restricted")
	}
	d.pump("approval", approving)

	// Answering it from outside restricts the rest of the turn, and an edit
	// can't smuggle sudo in.
	d.m.remote.apprID = 5
	d.public(remote.Frame{Type: remote.TypeApprove, ID: 5, Decision: "yes", Command: "sudo id"})
	if d.m.approval == nil || d.m.agent.Restricted() {
		t.Fatal("an edited sudo command must not be approved from outside")
	}
	d.public(remote.Frame{Type: remote.TypeApprove, ID: 5, Decision: "always"})
	if d.m.approval == nil {
		t.Fatal(`"always" must be refused from outside`)
	}
	d.public(remote.Frame{Type: remote.TypeApprove, ID: 5, Decision: "yes"})
	if !d.m.agent.Restricted() {
		t.Fatal("approving from outside must restrict the turn")
	}
	d.pump("turn done", idle)
	if got := d.lastTool(); !strings.Contains(got, "local") {
		t.Fatalf("approved command = %q", got)
	}
}

func TestPublicQueuedMessageRestrictsNextTurn(t *testing.T) {
	d := newDriver(t, &fakeProvider{replies: []scripted{
		runCall("c1", "echo one"), {tokens: []string{"ok"}},
		runCall("c2", "sudo id"), {tokens: []string{"ok"}},
	}})
	d.m.remote = &remoteState{}
	d.submit("local")
	d.pump("approval", approving)
	d.public(remote.Frame{Type: remote.TypeMessage, Text: "sudo please"})
	if d.m.agent.Restricted() {
		t.Fatal("queueing must not change the running turn")
	}
	d.m.answer(func(r *agent.ApprovalRequest) { r.Approve("") }, "")
	d.pump("both turns done", func(m Model) bool { return idle(m) && m.queued == "" && len(m.history) >= 9 })
	if got := d.lastTool(); !strings.Contains(got, "sudo is blocked") {
		t.Fatalf("queued turn's sudo = %q", got)
	}
}

func TestPublicCannotLoosenModeOrFeedLocalCommand(t *testing.T) {
	d := newDriver(t, nil)
	d.m.remote = &remoteState{}
	for _, c := range []string{"/mode auto", "/mode edits", "/mode yolo", "/mode  auto", "/mode\tauto"} {
		d.public(remote.Frame{Type: remote.TypeMessage, Text: c})
		if d.m.agent.Mode() != agent.ModeDefault {
			t.Fatalf("%q changed the mode", c)
		}
	}
	d.m.agent.SetMode(agent.ModeAuto)
	d.public(remote.Frame{Type: remote.TypeMessage, Text: "/mode ask"})
	if d.m.agent.Mode() != agent.ModeDefault {
		t.Fatal("/mode ask should work from outside")
	}

	d.queue = nil
	var got strings.Builder
	d.m.stdin = nopCloser{&got}
	d.public(remote.Frame{Type: remote.TypeStdin, Text: "id"})
	for _, c := range d.queue {
		if c != nil {
			c()
		}
	}
	if got.Len() != 0 {
		t.Fatalf("a command started locally got input from outside: %q", got.String())
	}
}

type nopCloser struct{ *strings.Builder }

func (nopCloser) Close() error { return nil }

func TestHTTPSRelayDoesNotShowToken(t *testing.T) {
	d := newDriver(t, nil)
	d.m.remote = &remoteState{relay: "https://relay.example.com", token: "SECRET-TOKEN"}
	d.m.showPairing()
	if out := output(d.m); strings.Contains(out, "SECRET-TOKEN") || !strings.Contains(out, "/remote pair") {
		t.Fatalf("output:\n%s", out)
	}
}
