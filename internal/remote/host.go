package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Msg is what a Host delivers to the front-end: a frame from the phone, or
// a change of the connection state.
type Msg struct {
	Frame     *Frame // input from the phone
	Connected bool   // state change (Frame == nil)
	Err       error  // why the connection was lost or refused
}

// Host is the desktop end of the link. It keeps (re)connecting to the relay
// until Close; frames sent while disconnected are dropped, and the
// front-end resends its whole state on every Connected message.
type Host struct {
	wsURL string
	token string

	out    chan []byte
	msgs   chan Msg
	ctx    context.Context
	cancel context.CancelFunc

	connected atomic.Bool
	resync    atomic.Bool
	closeOnce sync.Once
}

// HostQueue is how many frames may wait for the relay.
const HostQueue = 1024

// WebSocketURL turns the relay's page URL (http://rhea:7878) into its
// endpoint URL (ws://rhea:7878/ws/<path>).
func WebSocketURL(relay, path string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(relay))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("relay URL %q: want http://host:port", relay)
	}
	switch u.Scheme {
	case "http", "ws":
		u.Scheme = "ws"
	case "https", "wss":
		u.Scheme = "wss"
	default:
		return "", fmt.Errorf("relay URL %q: want http:// or https://", relay)
	}
	if u.Scheme == "ws" && !privateHost(u.Hostname()) {
		return "", fmt.Errorf("relay URL %q: use https:// outside a private network (the token would be sent unencrypted)", relay)
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/ws/" + path
	u.RawQuery, u.Fragment = "", ""
	return u.String(), nil
}

// Dial starts connecting to the relay at relayURL.
func Dial(relayURL, token string) (*Host, error) {
	ws, err := WebSocketURL(relayURL, "host")
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, errors.New("no relay token")
	}
	ctx, cancel := context.WithCancel(context.Background())
	h := &Host{wsURL: ws, token: token, out: make(chan []byte, HostQueue), msgs: make(chan Msg, 64), ctx: ctx, cancel: cancel}
	go h.run()
	return h, nil
}

// Msgs delivers phone input and connection changes. It is closed after Close.
func (h *Host) Msgs() <-chan Msg { return h.msgs }

// Connected reports whether the relay link is up.
func (h *Host) Connected() bool { return h.connected.Load() }

// Send queues f for the relay without blocking. It returns false when f was
// dropped: not connected, or the queue was full (then NeedResync is set).
func (h *Host) Send(f Frame) bool {
	if !h.connected.Load() {
		return false
	}
	b, err := json.Marshal(f)
	if err != nil {
		return false
	}
	select {
	case h.out <- b:
		return true
	default:
		h.resync.Store(true)
		return false
	}
}

// NeedResync reports (and clears) whether frames were dropped since the
// last call: the front-end must then send its whole state again.
func (h *Host) NeedResync() bool { return h.resync.Swap(false) }

// Close stops the link.
func (h *Host) Close() { h.closeOnce.Do(h.cancel) }

func (h *Host) deliver(m Msg) {
	select {
	case h.msgs <- m:
	case <-h.ctx.Done():
	}
}

func (h *Host) run() {
	defer close(h.msgs)
	backoff := time.Second
	for {
		err := h.session()
		if h.ctx.Err() != nil {
			return
		}
		h.deliver(Msg{Connected: false, Err: err})
		if err == nil { // was connected: retry quickly
			backoff = time.Second
		}
		select {
		case <-time.After(backoff):
		case <-h.ctx.Done():
			return
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

// session runs one connection. It returns nil if the link was up and then
// dropped, or the dial error.
func (h *Host) session() error {
	dctx, cancel := context.WithTimeout(h.ctx, 15*time.Second)
	defer cancel()
	hdr := http.Header{"Authorization": {"Bearer " + h.token}}
	ws, resp, err := websocket.DefaultDialer.DialContext(dctx, h.wsURL, hdr)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return errors.New("the relay refused the token")
		}
		return err
	}

	// Drop frames queued before this connection: the front-end resends
	// everything on Connected.
	for len(h.out) > 0 {
		<-h.out
	}
	h.connected.Store(true)
	defer h.connected.Store(false)
	h.deliver(Msg{Connected: true})

	ws.SetReadLimit(clientReadLimit)
	_ = ws.SetReadDeadline(time.Now().Add(readTimeout))
	ws.SetPongHandler(func(string) error { return ws.SetReadDeadline(time.Now().Add(readTimeout)) })
	ws.SetPingHandler(func(data string) error {
		_ = ws.SetReadDeadline(time.Now().Add(readTimeout))
		return ws.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(writeTimeout))
	})

	done := make(chan struct{})
	// Wait for the reader before returning: it must not deliver after run
	// closes msgs.
	defer func() { _ = ws.Close(); <-done }()
	go func() { // reader
		defer close(done)
		for {
			var f Frame
			if err := ws.ReadJSON(&f); err != nil {
				return
			}
			switch f.Type {
			case TypeMessage, TypeApprove, TypeCancel, TypeStdin:
				h.deliver(Msg{Frame: &f})
			}
		}
	}()

	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	for {
		select {
		case b := <-h.out:
			_ = ws.SetWriteDeadline(time.Now().Add(writeTimeout))
			if err := ws.WriteMessage(websocket.TextMessage, b); err != nil {
				return nil
			}
		case <-ping.C:
			if err := ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)); err != nil {
				return nil
			}
		case <-done:
			return nil
		case <-h.ctx.Done():
			_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
			return nil
		}
	}
}
