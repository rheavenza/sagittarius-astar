package remote

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const testPublicURL = "https://relay.example.com"

type publicRelay struct {
	private, public *httptest.Server
	token           string
	devices         *DeviceStore
	admin           Admin
}

func newPublicRelay(t *testing.T) publicRelay {
	t.Helper()
	store, err := OpenDevices(filepath.Join(t.TempDir(), "new", "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	tok := NewToken()
	r := NewRelay(tok, t.Logf)
	if err := r.EnablePublic(testPublicURL+"/", store); err != nil {
		t.Fatal(err)
	}
	p := publicRelay{private: httptest.NewServer(r.Handler()), public: httptest.NewServer(r.PublicHandler()), token: tok, devices: store}
	p.admin = Admin{Relay: p.private.URL, Token: tok}
	t.Cleanup(p.private.Close)
	t.Cleanup(p.public.Close)
	return p
}

func (p publicRelay) code(t *testing.T) string {
	t.Helper()
	pr, err := p.admin.Pair(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	code, ok := strings.CutPrefix(pr.Link, testPublicURL+"/#p=")
	if !ok {
		t.Fatalf("link = %q", pr.Link)
	}
	return code
}

type testDevice struct {
	id  string
	key *ecdsa.PrivateKey
}

func newTestDevice(t *testing.T) *testDevice {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &testDevice{key: k}
}

func (d *testDevice) pub() string {
	b, _ := d.key.PublicKey.Bytes()
	return base64.RawURLEncoding.EncodeToString(b)
}

func (d *testDevice) sign(host, nonce string) string {
	sum := sha256.Sum256(deviceMessage(host, nonce))
	r, s, _ := ecdsa.Sign(rand.Reader, d.key, sum[:])
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return base64.RawURLEncoding.EncodeToString(sig)
}

// connect dials the public side and answers the challenge with answer.
func (p publicRelay) connect(t *testing.T, answer func(nonce string) Frame) *phone {
	t.Helper()
	u, _ := WebSocketURL(p.public.URL, "client")
	ws, _, err := websocket.DefaultDialer.Dial(u, http.Header{"Origin": {testPublicURL}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	ph := &phone{t, ws}
	ch := ph.until("challenge", func(f Frame) bool { return f.Type == TypeChallenge })
	if !ch.Public || ch.Nonce == "" {
		t.Fatalf("challenge = %+v", ch)
	}
	ph.send(answer(ch.Nonce))
	return ph
}

func (p publicRelay) pair(t *testing.T) (*testDevice, *phone) {
	t.Helper()
	d, code := newTestDevice(t), p.code(t)
	ph := p.connect(t, func(n string) Frame {
		return Frame{Type: TypePair, Code: code, Name: "Pixel\x1b[2J", Key: d.pub(), Sig: d.sign("relay.example.com", n)}
	})
	d.id = ph.until("paired", func(f Frame) bool { return f.Type == TypePaired }).Device
	ph.until("sessions", func(f Frame) bool { return f.Type == TypeSessions })
	return d, ph
}

func (ph *phone) refused(want string) {
	ph.t.Helper()
	f := ph.until("refusal", func(f Frame) bool { return f.Type == TypeError || f.Type == TypeSessions })
	if f.Type != TypeError || !strings.Contains(f.Error, want) {
		ph.t.Fatalf("got %+v, want error %q", f, want)
	}
}

func TestPublicPairAndAuth(t *testing.T) {
	p := newPublicRelay(t)
	d, _ := p.pair(t)
	ph := p.connect(t, func(n string) Frame {
		return Frame{Type: TypeAuth, Device: d.id, Sig: d.sign("relay.example.com", n)}
	})
	ph.until("sessions", func(f Frame) bool { return f.Type == TypeSessions })

	list, err := p.admin.Devices(context.Background())
	if err != nil || len(list) != 1 || list[0].ID != d.id || strings.Contains(list[0].Name, "\x1b") {
		t.Fatalf("devices = %+v, %v", list, err)
	}
	// Devices survive a restart, in a private file.
	again, err := OpenDevices(p.devices.path)
	if err != nil || !again.has(d.id) {
		t.Fatalf("reloaded store lost the device: %v", err)
	}
	if fi, _ := os.Stat(p.devices.path); fi.Mode().Perm()&0o077 != 0 {
		t.Errorf("devices file mode %v", fi.Mode())
	}
}

func TestPublicRefuses(t *testing.T) {
	p := newPublicRelay(t)
	d, _ := p.pair(t)
	used, other := p.code(t), newTestDevice(t)
	p.connect(t, func(n string) Frame { // a bad signature spends the code
		return Frame{Type: TypePair, Code: used, Key: other.pub(), Sig: d.sign("relay.example.com", n)}
	}).refused("bad device key")

	for name, c := range map[string]struct {
		want   string
		answer func(n string) Frame
	}{
		"relay token": {"unknown device", func(string) Frame { return Frame{Type: TypeAuth, Token: p.token} }},
		"other key": {"unknown device", func(n string) Frame {
			return Frame{Type: TypeAuth, Device: d.id, Sig: other.sign("relay.example.com", n)}
		}},
		"replayed nonce": {"unknown device", func(string) Frame {
			return Frame{Type: TypeAuth, Device: d.id, Sig: d.sign("relay.example.com", "old")}
		}},
		"other host": {"unknown device", func(n string) Frame { return Frame{Type: TypeAuth, Device: d.id, Sig: d.sign("evil.example", n)} }},
		"spent code": {"already used", func(n string) Frame {
			return Frame{Type: TypePair, Code: used, Key: other.pub(), Sig: other.sign("relay.example.com", n)}
		}},
		"empty code": {"already used", func(n string) Frame {
			return Frame{Type: TypePair, Key: other.pub(), Sig: other.sign("relay.example.com", n)}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p.connect(t, c.answer).refused(c.want)
		})
	}
}

func TestPublicCodeAndDeviceExpire(t *testing.T) {
	s, _ := OpenDevices(filepath.Join(t.TempDir(), "d.json"))
	now := time.Now()
	s.now = func() time.Time { return now }
	d := newTestDevice(t)
	code, _, _ := s.NewPairing()
	now = now.Add(PairingTTL)
	if _, err := s.Pair(code, "x", d.pub(), "h", "n", d.sign("h", "n")); err != errPairing {
		t.Fatalf("expired code: %v", err)
	}
	code, _, _ = s.NewPairing()
	dev, err := s.Pair(code, "x", d.pub(), "h", "n", d.sign("h", "n"))
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(DeviceIdle + time.Second)
	if _, err := s.Auth(dev.ID, "h", "n", d.sign("h", "n")); err != errDevice {
		t.Fatalf("idle device: %v", err)
	}
}

func TestRevokeDisconnects(t *testing.T) {
	p := newPublicRelay(t)
	d, ph := p.pair(t)
	if err := p.admin.Revoke(context.Background(), d.id); err != nil {
		t.Fatal(err)
	}
	_ = ph.ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		_, _, err := ph.ws.ReadMessage()
		if err == nil {
			continue
		}
		if ne, ok := err.(interface{ Timeout() bool }); ok && ne.Timeout() {
			t.Fatal("a revoked phone stayed connected")
		}
		break
	}
	p.connect(t, func(n string) Frame {
		return Frame{Type: TypeAuth, Device: d.id, Sig: d.sign("relay.example.com", n)}
	}).refused("unknown device")
	if err := p.admin.Revoke(context.Background(), d.id); err == nil || !strings.Contains(err.Error(), "no such device") {
		t.Errorf("second revoke: %v", err)
	}
}

func TestPublicInputIsMarked(t *testing.T) {
	p := newPublicRelay(t)
	h, err := Dial(p.public.URL, p.token) // the computer may be outside too
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	hostUp(t, h)
	_, ph := p.pair(t)
	attach := func(proto int) {
		h.Send(Frame{Type: TypeHello, Info: &Info{ID: "s", Proto: proto}})
		l := ph.until("session", func(f Frame) bool {
			return f.Type == TypeSessions && len(f.Sessions) == 1 && f.Sessions[0].Proto == proto
		})
		ph.send(Frame{Type: TypeAttach, Session: l.Sessions[0].Session})
	}
	input := func() *Frame {
		select {
		case m := <-h.Msgs():
			return m.Frame
		case <-time.After(5 * time.Second):
			t.Fatal("input never reached the host")
			return nil
		}
	}

	attach(0) // an aig that doesn't know Frame.Public gets no public input
	ph.send(Frame{Type: TypeMessage, Text: "old"})
	ph.until("refusal", func(f Frame) bool { return f.Type == TypeError && strings.Contains(f.Error, "too old") })

	attach(ProtoPublic)
	ph.send(Frame{Type: TypeApprove, ID: 1, Decision: "yes", Password: "pw"})
	if f := input(); f == nil || !f.Public || f.Password != "" || f.ID != 1 {
		t.Fatalf("public input = %+v", f)
	}

	// The private side keeps working with the token, and can't claim to be public.
	pp := dialPhone(t, p.private, p.token)
	l := pp.until("session", func(f Frame) bool { return f.Type == TypeSessions && len(f.Sessions) == 1 })
	pp.send(Frame{Type: TypeAttach, Session: l.Sessions[0].Session})
	pp.send(Frame{Type: TypeMessage, Text: "hi", Public: true})
	if f := input(); f == nil || f.Public || f.Text != "hi" {
		t.Fatalf("private input = %+v", f)
	}
}

func TestPublicSurface(t *testing.T) {
	p := newPublicRelay(t)
	// No device management from outside, even with the token.
	if _, err := (Admin{Relay: p.public.URL, Token: p.token}).Pair(context.Background()); err == nil || !strings.Contains(err.Error(), "private address") {
		t.Errorf("pairing from the public side: %v", err)
	}
	if _, err := (Admin{Relay: p.private.URL, Token: "wrong"}).Pair(context.Background()); err == nil {
		t.Error("pairing with a wrong token should fail")
	}
	// A proxy pointed at the private port is refused.
	req, _ := http.NewRequest("GET", p.private.URL+"/", nil)
	req.Header.Set("Tailscale-Funnel-Request", "?1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("funnelled private port: %d", resp.StatusCode)
	}
	u, _ := WebSocketURL(p.public.URL, "client")
	if _, resp, err := websocket.DefaultDialer.Dial(u, http.Header{"Origin": {"https://evil.example"}}); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-origin: %v", err)
	}
}

func TestPublicHandshakesAreBounded(t *testing.T) {
	p := newPublicRelay(t)
	u, _ := WebSocketURL(p.public.URL, "client")
	for range maxPublicHandshakes {
		ws, _, err := websocket.DefaultDialer.Dial(u, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer ws.Close()
	}
	if _, resp, err := websocket.DefaultDialer.Dial(u, nil); err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("handshake over the limit: %v", err)
	}
}

func TestPlainHTTPOnlyOnPrivateNetworks(t *testing.T) {
	for u, ok := range map[string]bool{
		"http://rhea-nas:7878": true, "http://100.89.143.50:7878": true, "http://127.0.0.1:1": true,
		"http://x.tail1.ts.net": true, "https://relay.example.com": true,
		"http://relay.example.com": false, "http://8.8.8.8:7878": false, "ws://evil.ts.net.example.com": false,
	} {
		if _, err := WebSocketURL(u, "host"); (err == nil) != ok {
			t.Errorf("%s: %v", u, err)
		}
	}
	r := NewRelay("t", t.Logf)
	for _, u := range []string{"http://x.example", "x.example", "https://x.example/path"} {
		if r.EnablePublic(u, nil) == nil {
			t.Errorf("EnablePublic(%q) should fail", u)
		}
	}
}
