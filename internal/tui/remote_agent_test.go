package tui

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/clitorhea/sagittarius-astar.git/internal/agent"
	"github.com/clitorhea/sagittarius-astar.git/internal/remote"
)

// Another agent gives a real session a task; the user approves the command.
func TestAgentDrivesSession(t *testing.T) {
	d := newDriver(t, &fakeProvider{replies: []scripted{
		runCall("c1", "echo from-agent"), {tokens: []string{"Finished."}},
		runCall("c2", "sudo id"), {tokens: []string{"No root."}},
	}})
	token := remote.NewToken()
	srv := httptest.NewServer(remote.NewRelay(token, t.Logf).Handler())
	defer srv.Close()
	t.Setenv("AIG_REMOTE_RELAY", srv.URL)
	t.Setenv("AIG_REMOTE_TOKEN", token)
	t.Cleanup(func() { d.m.stopRemote() })
	d.submit("/remote on")
	d.pump("connected", func(m Model) bool { return m.remote != nil && m.remote.connected })
	d.m.textarea.SetValue("my draft")

	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("TOP-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := remote.Agent{Relay: srv.URL, Token: token, Name: "claude-code"}
	type result struct {
		o   remote.Outcome
		err error
	}
	call := func(f func() (remote.Outcome, error)) remote.Outcome {
		t.Helper()
		ch := make(chan result, 1)
		go func() { o, err := f(); ch <- result{o, err} }()
		var r result
		d.pump("agent call", func(Model) bool {
			select {
			case r = <-ch:
				return true
			default:
				return false
			}
		})
		if r.err != nil {
			t.Fatal(r.err)
		}
		return r.o
	}
	ctx := context.Background()
	o := call(func() (remote.Outcome, error) { return a.Send(ctx, "", "/new @"+secret, 8*time.Second) })
	if o.State != remote.StateApproval || o.Approval.Command != "echo from-agent" {
		t.Fatalf("outcome = %+v", o)
	}
	if !d.m.agent.Restricted() {
		t.Error("an agent's turn must not be able to use sudo")
	}
	msg := d.m.history[1].Content
	if !strings.Contains(msg, "another agent, claude-code") || !strings.Contains(msg, "/new @") || strings.Contains(msg, "TOP-SECRET") {
		t.Fatalf("message = %q", msg)
	}
	if !strings.Contains(output(d.m), "claude-code (agent)") || d.m.textarea.Value() != "my draft" {
		t.Error("the sender should be shown and the draft kept")
	}

	// Even a frame the relay should have dropped approves nothing.
	nm, _ := d.m.handleRemoteFrame(&remote.Frame{Type: remote.TypeApprove, Agent: "x", ID: d.m.remote.apprID, Decision: "yes"})
	if d.m = nm; d.m.approval == nil {
		t.Fatal("an agent approved a command")
	}
	d.m.answer(func(r *agent.ApprovalRequest) { r.Approve("") }, "")
	o = call(func() (remote.Outcome, error) { return a.Wait(ctx, "", 8*time.Second) })
	if o.State != remote.StateDone || o.Reply != "Finished." {
		t.Fatalf("outcome = %+v", o)
	}
	o = call(func() (remote.Outcome, error) { return a.Send(ctx, "", "become root", 8*time.Second) })
	if o.State != remote.StateDone || !strings.Contains(d.lastTool(), "sudo is blocked") {
		t.Fatalf("outcome = %+v, tool = %q", o, d.lastTool())
	}
}

func TestAgentCannotStopUsersTurn(t *testing.T) {
	d := newDriver(t, &fakeProvider{replies: []scripted{runCall("c1", "echo hi"), {tokens: []string{"ok"}}}})
	d.m.remote = &remoteState{}
	d.submit("mine")
	d.pump("approval", approving)
	for _, f := range []remote.Frame{{Type: remote.TypeCancel}, {Type: remote.TypeMessage, Text: "x"}, {Type: remote.TypeStdin, Text: "x"}} {
		f.Agent = "bot"
		nm, _ := d.m.handleRemoteFrame(&f)
		d.m = nm
		if d.m.cancelling || d.m.queued != "" || d.m.agent.Restricted() || d.m.approval == nil {
			t.Fatalf("%s from an agent changed the user's turn", f.Type)
		}
	}
	d.m.turnAgent = "bot"
	nm, _ := d.m.handleRemoteFrame(&remote.Frame{Type: remote.TypeCancel, Agent: "bot"})
	if d.m = nm; !d.m.cancelling {
		t.Fatal("an agent should be able to stop its own turn")
	}
}
