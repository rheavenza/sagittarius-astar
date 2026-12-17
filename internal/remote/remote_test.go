package remote

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func newTestRelay(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	tok := NewToken()
	srv := httptest.NewServer(NewRelay(tok, t.Logf).Handler())
	t.Cleanup(srv.Close)
	return srv, tok
}

// phone is a test client.
type phone struct {
	t  *testing.T
	ws *websocket.Conn
}

func dialPhone(t *testing.T, srv *httptest.Server, token string) *phone {
	t.Helper()
	u, _ := WebSocketURL(srv.URL, "client")
	ws, _, err := websocket.DefaultDialer.Dial(u, http.Header{"Origin": {srv.URL}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	if err := ws.WriteJSON(Frame{Type: TypeAuth, Token: token}); err != nil {
		t.Fatal(err)
	}
	return &phone{t, ws}
}

func (p *phone) send(f Frame) {
	if err := p.ws.WriteJSON(f); err != nil {
		p.t.Fatal(err)
	}
}

// until reads frames until pred matches one (and returns it).
func (p *phone) until(what string, pred func(Frame) bool) Frame {
	p.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		_ = p.ws.SetReadDeadline(deadline)
		var f Frame
		if err := p.ws.ReadJSON(&f); err != nil {
			p.t.Fatalf("waiting for %s: %v", what, err)
		}
		if pred(f) {
			return f
		}
	}
}

func hostUp(t *testing.T, h *Host) {
	t.Helper()
	select {
	case m := <-h.Msgs():
		if !m.Connected {
			t.Fatalf("host not connected: %v", m.Err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("host never connected")
	}
}

func TestRelayMirrorsHostToPhone(t *testing.T) {
	srv, tok := newTestRelay(t)
	h, err := Dial(srv.URL, tok)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	hostUp(t, h)

	// State sent before the phone attaches is replayed on attach.
	h.Send(Frame{Type: TypeHello, Info: &Info{ID: "sess-1", Name: "Fix tests", Machine: "bazzite", Model: "m1"}})
	h.Send(Frame{Type: TypeReset, Items: []Item{{Role: "user", Text: "one"}, {Role: "assistant", Text: "two"}}})
	h.Send(Frame{Type: TypeAppend, From: 1, Items: []Item{{Role: "assistant", Text: "two!"}, {Role: "user", Text: "three"}}})
	h.Send(Frame{Type: TypeStatus, Status: &Status{State: "approval", Model: "m1"}})
	h.Send(Frame{Type: TypeApproval, Approval: &Approval{ID: 7, Kind: "command", Command: "make test"}})
	h.Send(Frame{Type: TypeNotice, Notice: &Notice{Level: "warn", Text: "careful"}})

	p := dialPhone(t, srv, tok)
	list := p.until("session list", func(f Frame) bool {
		return f.Type == TypeSessions && len(f.Sessions) == 1 && f.Sessions[0].State == "approval"
	})
	s := list.Sessions[0]
	if s.ID != "sess-1" || s.Machine != "bazzite" || !s.Approval || s.Session == "" {
		t.Fatalf("session info = %+v", s)
	}
	p.send(Frame{Type: TypeAttach, Session: s.Session})
	reset := p.until("reset", func(f Frame) bool { return f.Type == TypeReset })
	if len(reset.Items) != 3 || reset.Items[1].Text != "two!" || reset.Items[2].Text != "three" {
		t.Fatalf("replayed items = %+v", reset.Items)
	}
	if a := p.until("approval", func(f Frame) bool { return f.Type == TypeApproval }); a.Approval == nil || a.Approval.ID != 7 {
		t.Fatalf("approval = %+v", a.Approval)
	}
	p.until("notice", func(f Frame) bool { return f.Type == TypeNotice && f.Notice.Text == "careful" })

	// Live frames are forwarded as they come.
	h.Send(Frame{Type: TypeLive, Live: &Live{Text: "partial"}})
	p.until("live", func(f Frame) bool { return f.Type == TypeLive && f.Live != nil && f.Live.Text == "partial" })

	// Phone input reaches the host, with only the input fields.
	p.send(Frame{Type: TypeApprove, ID: 7, Decision: "yes", Command: "make test", Password: "pw", Token: "leak", Session: "x"})
	select {
	case m := <-h.Msgs():
		f := m.Frame
		if f == nil || f.Type != TypeApprove || f.ID != 7 || f.Decision != "yes" || f.Password != "pw" || f.Token != "" || f.Session != "" {
			t.Fatalf("host got %+v", f)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("input never reached the host")
	}

	// The host going away ends the phone's session.
	h.Close()
	p.until("ended", func(f Frame) bool { return f.Type == TypeEnded && f.Session == s.Session })
}

func TestRelayRejectsBadTokens(t *testing.T) {
	srv, tok := newTestRelay(t)
	h, err := Dial(srv.URL, tok+"x")
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	select {
	case m := <-h.Msgs():
		if m.Connected || m.Err == nil || !strings.Contains(m.Err.Error(), "refused the token") {
			t.Fatalf("host with a bad token: %+v", m)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no answer")
	}

	p := dialPhone(t, srv, "wrong")
	p.until("error", func(f Frame) bool { return f.Type == TypeError && f.Error == "bad token" })
}

func TestRelayChecksOrigin(t *testing.T) {
	srv, _ := newTestRelay(t)
	u, _ := WebSocketURL(srv.URL, "client")
	_, resp, err := websocket.DefaultDialer.Dial(u, http.Header{"Origin": {"https://evil.example"}})
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin upgrade: err %v resp %v", err, resp)
	}
}

func TestRelayServesPageWithCSP(t *testing.T) {
	srv, _ := newTestRelay(t)
	for _, path := range []string{"/", "/app.js", "/style.css"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src 'self'") {
			t.Errorf("%s: %d, CSP %q", path, resp.StatusCode, resp.Header.Get("Content-Security-Policy"))
		}
	}
}

func TestWebSocketURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://rhea:7878":         "ws://rhea:7878/ws/host",
		"https://relay.ts.net/x/":  "wss://relay.ts.net/x/ws/host",
		"http://rhea:7878/#k=abc":  "ws://rhea:7878/ws/host",
		"http://100.89.143.50:80/": "ws://100.89.143.50:80/ws/host",
	} {
		if got, err := WebSocketURL(in, "host"); err != nil || got != want {
			t.Errorf("WebSocketURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"rhea:7878", "ftp://rhea", ""} {
		if _, err := WebSocketURL(bad, "host"); err == nil {
			t.Errorf("WebSocketURL(%q) should fail", bad)
		}
	}
}

func TestQR(t *testing.T) {
	lines, w, err := QR("http://rhea:7878/#k=" + NewToken())
	if err != nil || w < 25 || len(lines) != (w+1)/2 {
		t.Fatalf("QR: %d lines, width %d, %v", len(lines), w, err)
	}
}

func TestListenAddrsNeverLAN(t *testing.T) {
	for _, a := range ListenAddrs("7878") {
		if !strings.HasPrefix(a, "100.") && !strings.HasPrefix(a, "[fd7a:115c:a1e0:") && a != "127.0.0.1:7878" {
			t.Errorf("unexpected listen address %s", a)
		}
	}
}
