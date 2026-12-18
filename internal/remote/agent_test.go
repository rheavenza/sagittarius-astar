package remote

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// fakeHost is a session that answers messages with script.
func fakeHost(t *testing.T, url, tok string, proto int, script func(h *Host, f *Frame)) *Host {
	t.Helper()
	h, err := Dial(url, tok)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	hostUp(t, h)
	h.Send(Frame{Type: TypeHello, Info: &Info{ID: "sess-1", Name: "Fix tests", Machine: "winpc", Dir: "~/proj", Proto: proto}})
	h.Send(Frame{Type: TypeReset, Items: []Item{{Role: "user", Text: "old"}, {Role: "assistant", Text: "old answer"}}})
	h.Send(Frame{Type: TypeNotice, Notice: &Notice{Level: "error", Text: "old error"}})
	h.Send(Frame{Type: TypeStatus, Status: &Status{State: "idle"}})
	go func() {
		for m := range h.Msgs() {
			if m.Frame != nil && script != nil {
				script(h, m.Frame)
			}
		}
	}()
	a := Agent{Relay: url, Token: tok}
	for deadline := time.Now().Add(5 * time.Second); ; {
		if l, err := a.Sessions(context.Background()); err == nil && len(l) == 1 && l[0].State == "idle" {
			return h
		}
		if time.Now().After(deadline) {
			t.Fatal("session never listed")
		}
	}
}

func status(h *Host, s string) { h.Send(Frame{Type: TypeStatus, Status: &Status{State: s}}) }

func TestAgentSendAndWait(t *testing.T) {
	srv, tok := newTestRelay(t)
	ctx := context.Background()
	var got []Frame
	fakeHost(t, srv.URL, tok, Proto, func(h *Host, f *Frame) {
		got = append(got, *f)
		h.Send(Frame{Type: TypeAppend, From: 2, Items: []Item{{Role: "user", Text: f.Text}}})
		status(h, "thinking")
		h.Send(Frame{Type: TypeAppend, From: 3, Items: []Item{{Role: "assistant", Text: "let me look", Tools: []ToolLine{{Icon: "⚡", Text: "go test"}}}}})
		status(h, "approval")
		h.Send(Frame{Type: TypeApproval, Approval: &Approval{ID: 1, Kind: "command", Command: "go test"}})
		time.Sleep(100 * time.Millisecond)
		h.Send(Frame{Type: TypeApproval})
		status(h, "tool")
		time.Sleep(100 * time.Millisecond)
		h.Send(Frame{Type: TypeAppend, From: 4, Items: []Item{{Role: "tool", Text: "ok"}, {Role: "assistant", Text: "all pass"}}})
		status(h, "idle")
	})
	a := Agent{Relay: srv.URL, Token: tok, Name: "codex\x1b[2J"}
	o, err := a.Send(ctx, "winpc", "run tests", 5*time.Second)
	if err != nil || o.State != StateApproval || o.Approval == nil || o.Approval.Command != "go test" {
		t.Fatalf("send = %+v, %v", o, err)
	}
	o, err = a.Wait(ctx, "", 5*time.Second)
	if err != nil || o.State != StateDone || o.Reply != "all pass" || len(o.Actions) != 1 || len(o.Notices) != 0 {
		t.Fatalf("wait = %+v, %v", o, err)
	}
	if len(got) != 1 || got[0].Agent != "codex[2J" || got[0].Text != "run tests" {
		t.Fatalf("host got %+v", got)
	}
	tr, err := a.Read(ctx, "sess", 2)
	if err != nil || len(tr.Items) != 2 || tr.Omitted != 4 || tr.Items[1].Text != "all pass" {
		t.Fatalf("read = %+v, %v", tr, err)
	}
}

func TestAgentTimeoutRefusalAndBusy(t *testing.T) {
	srv, tok := newTestRelay(t)
	ctx := context.Background()
	fakeHost(t, srv.URL, tok, Proto, func(h *Host, f *Frame) {
		if f.Text == "no" {
			h.Send(Frame{Type: TypeNotice, Notice: &Notice{Level: "warn", Text: "aig is busy"}})
			return
		}
		status(h, "streaming")
		h.Send(Frame{Type: TypeLive, Live: &Live{Text: "partial"}})
	})
	a := Agent{Relay: srv.URL, Token: tok}
	if _, err := a.Send(ctx, "", "no", time.Second); err == nil || !strings.Contains(err.Error(), "refused the message: aig is busy") {
		t.Fatalf("refusal: %v", err)
	}
	o, err := a.Send(ctx, "", "go", 300*time.Millisecond)
	if err != nil || o.State != StateRunning || o.Reply != "partial" {
		t.Fatalf("slow turn = %+v, %v", o, err)
	}
	if _, err := a.Send(ctx, "", "again", time.Second); err == nil || !strings.Contains(err.Error(), "busy with another turn") {
		t.Fatalf("busy: %v", err)
	}
	if _, err := a.Send(ctx, "nothere", "x", time.Second); err == nil || !strings.Contains(err.Error(), "sess-1") {
		t.Fatalf("unknown session should list the live ones: %v", err)
	}
}

// The relay itself limits a connection that says it is an agent.
func TestRelayLimitsAgents(t *testing.T) {
	srv, tok := newTestRelay(t)
	input := make(chan Frame, 8)
	fakeHost(t, srv.URL, tok, Proto, func(_ *Host, f *Frame) { input <- *f })
	v, err := Agent{Relay: srv.URL, Token: tok, Name: "bot"}.attach(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer v.close()
	for _, f := range []Frame{{Type: TypeApprove, ID: 1, Decision: "yes"}, {Type: TypeStdin, Text: "y"}} {
		_ = v.send(f)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if _, err := v.next(ctx); err == nil || !strings.Contains(err.Error(), "agents can't approve") {
			t.Errorf("%s: %v", f.Type, err)
		}
		cancel()
	}
	_ = v.send(Frame{Type: TypeCancel})
	select {
	case f := <-input:
		if f.Type != TypeCancel || f.Agent != "bot" {
			t.Fatalf("host got %+v", f)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel not forwarded")
	}
}

func TestAgentRefusesOldVersionsAndPublicSide(t *testing.T) {
	srv, tok := newTestRelay(t)
	fakeHost(t, srv.URL, tok, ProtoPublic, nil)
	ctx := context.Background()
	if _, err := (Agent{Relay: srv.URL, Token: tok}).Send(ctx, "", "x", time.Second); err == nil || !strings.Contains(err.Error(), "too old") {
		t.Errorf("old aig: %v", err)
	}
	if _, err := (Agent{Relay: srv.URL, Token: "bad"}).Sessions(ctx); err == nil || !strings.Contains(err.Error(), "refused the token") {
		t.Errorf("bad token: %v", err)
	}
	p := newPublicRelay(t)
	if _, err := (Agent{Relay: p.public.URL, Token: p.token}).Sessions(ctx); err == nil || !strings.Contains(err.Error(), "private address") {
		t.Errorf("public side: %v", err)
	}
	// A relay from before agents would treat us as the user's phone.
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		_ = ws.WriteJSON(Frame{Type: TypeChallenge, Nonce: "n"})
		var f Frame
		if ws.ReadJSON(&f) == nil {
			t.Errorf("sent %+v to an old relay", f)
		}
	}))
	defer old.Close()
	if _, err := (Agent{Relay: old.URL, Token: tok}).Sessions(ctx); err == nil || !strings.Contains(err.Error(), "relay is too old") {
		t.Errorf("old relay: %v", err)
	}
}
