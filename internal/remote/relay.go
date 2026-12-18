package remote

import (
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

//go:embed web
var webFiles embed.FS

const (
	pingEvery    = 25 * time.Second
	readTimeout  = 70 * time.Second // > pingEvery: a pong extends it
	writeTimeout = 10 * time.Second
	authTimeout  = 10 * time.Second

	hostReadLimit   = 32 << 20 // a reset frame carries the whole transcript
	clientReadLimit = 1 << 20
	sendQueue       = 256
	keepNotices     = 20
)

// NewToken returns a random 256-bit token, URL-safe.
func NewToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func tokenOK(got, want string) bool {
	return want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// Relay forwards frames between hosts (aig TUIs) and clients (phones).
type Relay struct {
	token  string
	logf   func(format string, args ...any)
	public *public // nil: private network only

	mu      sync.Mutex
	hosts   map[string]*hostConn
	clients map[*clientConn]bool
}

// NewRelay returns a relay that accepts hosts and clients presenting token.
// logf (nil: log.Printf) gets connection events, never frame contents.
func NewRelay(token string, logf func(string, ...any)) *Relay {
	if logf == nil {
		logf = log.Printf
	}
	return &Relay{token: token, logf: logf, hosts: map[string]*hostConn{}, clients: map[*clientConn]bool{}}
}

// conn is one WebSocket with a single writer goroutine.
type conn struct {
	ws   *websocket.Conn
	send chan []byte
	once sync.Once
	done chan struct{}
}

func newConn(ws *websocket.Conn) *conn {
	c := &conn{ws: ws, send: make(chan []byte, sendQueue), done: make(chan struct{})}
	go c.writer()
	return c
}

func (c *conn) close() {
	c.once.Do(func() {
		close(c.done)
		_ = c.ws.Close()
	})
}

// queue sends b without blocking; a peer too slow to keep up is dropped
// (it reconnects and gets the current state).
func (c *conn) queue(b []byte) {
	select {
	case c.send <- b:
	case <-c.done:
	default:
		c.close()
	}
}

func (c *conn) queueFrame(f Frame) {
	if b, err := json.Marshal(f); err == nil {
		c.queue(b)
	}
}

func (c *conn) writer() {
	t := time.NewTicker(pingEvery)
	defer t.Stop()
	for {
		select {
		case b := <-c.send:
			_ = c.ws.SetWriteDeadline(time.Now().Add(writeTimeout))
			if err := c.ws.WriteMessage(websocket.TextMessage, b); err != nil {
				c.close()
				return
			}
		case <-t.C:
			if err := c.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)); err != nil {
				c.close()
				return
			}
		case <-c.done:
			return
		}
	}
}

func (c *conn) keepAlive(limit int64) {
	c.ws.SetReadLimit(limit)
	_ = c.ws.SetReadDeadline(time.Now().Add(readTimeout))
	c.ws.SetPongHandler(func(string) error { return c.ws.SetReadDeadline(time.Now().Add(readTimeout)) })
}

// hostConn is a connected aig TUI and the state of its session.
type hostConn struct {
	*conn
	id        string
	connected time.Time

	mu       sync.Mutex // guards the state and the clients set
	info     Info
	items    []Item
	live     *Live
	status   *Status
	approval *Approval
	notices  []Notice
	clients  map[*clientConn]bool
}

type clientConn struct {
	*conn
	host   *hostConn // attached session; guarded by Relay.mu
	public bool      // connected from outside
	device string    // paired device id (public only)
	agent  string    // another agent, not a person: limited input
}

func staticFiles() http.Handler {
	static, _ := fs.Sub(webFiles, "web")
	return http.FileServer(http.FS(static))
}

// Handler serves the private side: the phone page, both WebSocket endpoints
// and device management. Anyone with the token has full control, so it must
// only be reachable from a private network (PublicHandler is for the rest).
func (r *Relay) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", securityHeaders(staticFiles()))
	mux.HandleFunc("/ws/host", func(w http.ResponseWriter, req *http.Request) { r.serveHost(w, req, false) })
	mux.HandleFunc("/ws/client", func(w http.ResponseWriter, req *http.Request) { r.serveClient(w, req, false) })
	r.adminRoutes(mux)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok\n")) })
	return refuseProxied(mux)
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hd := w.Header()
		hd.Set("Content-Security-Policy", "default-src 'self'; connect-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		hd.Set("X-Content-Type-Options", "nosniff")
		hd.Set("Referrer-Policy", "no-referrer")
		hd.Set("Cache-Control", "no-cache")
		h.ServeHTTP(w, r)
	})
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  32 << 10,
	WriteBufferSize: 32 << 10,
	// Browsers must be on the relay's own page; the host (aig) sends no Origin.
	CheckOrigin: func(r *http.Request) bool {
		o := r.Header.Get("Origin")
		if o == "" {
			return true
		}
		u, err := url.Parse(o)
		return err == nil && strings.EqualFold(u.Host, r.Host)
	},
}

// hostAuthorized checks the bearer token and answers 401 if it is wrong.
func (r *Relay) hostAuthorized(w http.ResponseWriter, req *http.Request) bool {
	if !tokenOK(strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer "), r.token) {
		r.logf("relay: host from %s: bad token", req.RemoteAddr)
		time.Sleep(time.Second)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

func (r *Relay) serveHost(w http.ResponseWriter, req *http.Request, fromPublic bool) {
	if fromPublic {
		release, ok := r.public.handshake()
		if !ok {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		authorized := r.hostAuthorized(w, req)
		release()
		if !authorized {
			return
		}
	} else if !r.hostAuthorized(w, req) {
		return
	}
	ws, err := upgrader.Upgrade(w, req, nil)
	if err != nil {
		return
	}
	h := &hostConn{conn: newConn(ws), id: NewToken()[:12], connected: time.Now(), clients: map[*clientConn]bool{}}
	h.info = Info{Session: h.id, Connected: h.connected.Unix()}
	h.keepAlive(hostReadLimit)

	r.mu.Lock()
	r.hosts[h.id] = h
	r.mu.Unlock()
	r.logf("relay: host %s connected from %s", h.id, req.RemoteAddr)

	for {
		_, data, err := ws.ReadMessage()
		if err != nil {
			break
		}
		var f Frame
		if json.Unmarshal(data, &f) != nil {
			continue
		}
		if r.hostFrame(h, f, data) {
			r.broadcastSessions()
		}
	}

	h.close()
	r.mu.Lock()
	delete(r.hosts, h.id)
	r.mu.Unlock()
	h.mu.Lock()
	for c := range h.clients {
		c.queueFrame(Frame{Type: TypeEnded, Session: h.id})
	}
	h.clients = map[*clientConn]bool{}
	h.mu.Unlock()
	r.mu.Lock()
	for c := range r.clients {
		if c.host == h {
			c.host = nil
		}
	}
	r.mu.Unlock()
	r.broadcastSessions()
	r.logf("relay: host %s disconnected", h.id)
}

// hostFrame applies a host frame to the session state and forwards it to
// the attached clients. It reports whether the session list changed.
func (r *Relay) hostFrame(h *hostConn, f Frame, raw []byte) (listChanged bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch f.Type {
	case TypeHello:
		if f.Info == nil {
			return false
		}
		info := *f.Info
		info.Session, info.Connected = h.id, h.connected.Unix()
		info.State, info.Approval = h.info.State, h.info.Approval
		h.info = info
		f.Info = &info
		raw, _ = json.Marshal(f)
		listChanged = true
	case TypeReset:
		h.items = append([]Item(nil), f.Items...)
	case TypeAppend:
		if f.From < 0 || f.From > len(h.items) {
			return false // out of sync; the host resets on its next sync
		}
		h.items = append(h.items[:f.From], f.Items...)
	case TypeLive:
		h.live = f.Live
	case TypeStatus:
		if f.Status == nil {
			return false
		}
		h.status = f.Status
		if h.info.State != f.Status.State {
			h.info.State = f.Status.State
			listChanged = true
		}
		if f.Status.Model != "" && h.info.Model != f.Status.Model {
			h.info.Model = f.Status.Model
			listChanged = true
		}
	case TypeApproval:
		h.approval = f.Approval
		if h.info.Approval != (f.Approval != nil) {
			h.info.Approval = f.Approval != nil
			listChanged = true
		}
	case TypeNotice:
		if f.Notice == nil {
			return false
		}
		h.notices = append(h.notices, *f.Notice)
		if len(h.notices) > keepNotices {
			h.notices = h.notices[len(h.notices)-keepNotices:]
		}
	default:
		return false
	}
	for c := range h.clients {
		c.queue(raw)
	}
	return listChanged
}

// snapshot queues the session's current state to a newly attached client.
// Caller holds h.mu.
func (h *hostConn) snapshot(c *clientConn) {
	info := h.info
	c.queueFrame(Frame{Type: TypeHello, Info: &info})
	c.queueFrame(Frame{Type: TypeReset, Items: h.items})
	if h.status != nil {
		c.queueFrame(Frame{Type: TypeStatus, Status: h.status})
	}
	c.queueFrame(Frame{Type: TypeLive, Live: h.live})
	c.queueFrame(Frame{Type: TypeApproval, Approval: h.approval})
	for i := range h.notices {
		c.queueFrame(Frame{Type: TypeNotice, Notice: &h.notices[i]})
	}
	c.queueFrame(Frame{Type: TypeReady})
}

func (r *Relay) sessions() []Info {
	r.mu.Lock()
	hosts := make([]*hostConn, 0, len(r.hosts))
	for _, h := range r.hosts {
		hosts = append(hosts, h)
	}
	r.mu.Unlock()
	out := make([]Info, 0, len(hosts))
	for _, h := range hosts {
		h.mu.Lock()
		if h.info.ID != "" { // has said hello
			out = append(out, h.info)
		}
		h.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Connected > out[j].Connected })
	return out
}

func (r *Relay) broadcastSessions() {
	list := r.sessions()
	r.mu.Lock()
	defer r.mu.Unlock()
	for c := range r.clients {
		c.queueFrame(Frame{Type: TypeSessions, Sessions: list})
	}
}

func (r *Relay) serveClient(w http.ResponseWriter, req *http.Request, fromPublic bool) {
	release := func() {}
	if fromPublic {
		var ok bool
		if release, ok = r.public.handshake(); !ok {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		defer release()
	}
	up := upgrader
	if fromPublic {
		// The proxy may rewrite Host: compare with the configured URL.
		up.CheckOrigin = func(req *http.Request) bool {
			o := req.Header.Get("Origin")
			return o == "" || strings.EqualFold(strings.TrimSuffix(o, ":443"), r.public.url)
		}
	}
	ws, err := up.Upgrade(w, req, nil)
	if err != nil {
		return
	}
	c := &clientConn{conn: newConn(ws), public: fromPublic}
	defer c.close()

	nonce := NewToken()
	c.queueFrame(Frame{Type: TypeChallenge, Public: fromPublic, Nonce: nonce, Proto: Proto})

	// The credentials come in the first frame, not the URL (no logs, no history).
	_ = ws.SetReadDeadline(time.Now().Add(authTimeout))
	ws.SetReadLimit(clientReadLimit)
	var auth Frame
	authErr := ws.ReadJSON(&auth)
	if authErr == nil {
		authErr = r.authClient(c, auth, nonce)
	}
	if authErr != nil {
		r.logf("relay: client from %s refused: %v", req.RemoteAddr, authErr)
		time.Sleep(time.Second)
		c.queueFrame(Frame{Type: TypeError, Error: authErr.Error()})
		time.Sleep(200 * time.Millisecond) // let the writer send it
		return
	}
	if auth.Agent != "" {
		c.agent = cleanName(auth.Agent)
	}
	release()
	c.keepAlive(clientReadLimit)
	r.mu.Lock()
	r.clients[c] = true
	r.mu.Unlock()
	// Revoked between the check and the registration: nobody else closes it.
	if c.public && !r.public.devices.has(c.device) {
		c.close()
	}
	c.queueFrame(Frame{Type: TypeSessions, Sessions: r.sessions()})
	r.logf("relay: client connected from %s", req.RemoteAddr)

	for {
		var f Frame
		if err := ws.ReadJSON(&f); err != nil {
			break
		}
		r.clientFrame(c, f)
	}

	r.mu.Lock()
	delete(r.clients, c)
	h := c.host
	c.host = nil
	r.mu.Unlock()
	if h != nil {
		h.mu.Lock()
		delete(h.clients, c)
		h.mu.Unlock()
	}
	r.logf("relay: client from %s disconnected", req.RemoteAddr)
}

// authClient checks a phone's first frame: the relay token on the private
// side, a paired device's signature (or a pairing code) on the public one.
func (r *Relay) authClient(c *clientConn, f Frame, nonce string) error {
	if !c.public {
		if f.Type != TypeAuth || !tokenOK(f.Token, r.token) {
			return errors.New("bad token")
		}
		return nil
	}
	p := r.public
	switch f.Type {
	case TypeAuth:
		d, err := p.devices.Auth(f.Device, p.host, nonce, f.Sig)
		if err != nil {
			return err
		}
		c.device = d.ID
		return nil
	case TypePair:
		d, err := p.devices.Pair(f.Code, f.Name, f.Key, p.host, nonce, f.Sig)
		if err != nil {
			return err
		}
		c.device = d.ID
		r.logf("relay: paired device %s (%s), %d recovery codes left", d.ID, d.Name, p.devices.RecoveryLeft())
		c.queueFrame(Frame{Type: TypePaired, Device: d.ID})
		return nil
	}
	return errDevice
}

func (r *Relay) clientFrame(c *clientConn, f Frame) {
	switch f.Type {
	case TypeAttach:
		r.mu.Lock()
		h := r.hosts[f.Session]
		old := c.host
		c.host = h
		r.mu.Unlock()
		if old != nil && old != h {
			old.mu.Lock()
			delete(old.clients, c)
			old.mu.Unlock()
		}
		if h == nil {
			c.queueFrame(Frame{Type: TypeEnded, Session: f.Session})
			return
		}
		h.mu.Lock()
		h.clients[c] = true
		h.snapshot(c)
		h.mu.Unlock()
	case TypeDetach:
		r.mu.Lock()
		h := c.host
		c.host = nil
		r.mu.Unlock()
		if h != nil {
			h.mu.Lock()
			delete(h.clients, c)
			h.mu.Unlock()
		}
		c.queueFrame(Frame{Type: TypeSessions, Sessions: r.sessions()})
	case TypeMessage, TypeApprove, TypeCancel, TypeStdin:
		r.mu.Lock()
		h := c.host
		r.mu.Unlock()
		if h == nil {
			c.queueFrame(Frame{Type: TypeError, Error: "not attached to a session"})
			return
		}
		if c.agent != "" {
			h.mu.Lock()
			proto := h.info.Proto
			h.mu.Unlock()
			if proto < ProtoAgent {
				c.queueFrame(Frame{Type: TypeError, Error: "aig on that computer is too old for agents: update it"})
				return
			}
			if f.Type != TypeMessage && f.Type != TypeCancel {
				c.queueFrame(Frame{Type: TypeError, Error: "agents can't approve requests or type into commands: the user does"})
				return
			}
		}
		if c.public {
			h.mu.Lock()
			proto := h.info.Proto
			h.mu.Unlock()
			if proto < ProtoPublic {
				c.queueFrame(Frame{Type: TypeError, Error: "aig on that computer is too old for control from outside: update it"})
				return
			}
			f.Password = "" // sudo is never available from outside
		}
		// Forward only the fields of the input frame.
		h.queueFrame(Frame{Public: c.public, Agent: c.agent, Type: f.Type, Text: f.Text, ID: f.ID, Decision: f.Decision, Command: f.Command, Password: f.Password})
	}
}

// ListenAddrs returns where `aig relay` listens by default: this machine's
// Tailscale addresses (100.64.0.0/10, fd7a:115c:a1e0::/48) when it has a
// Tailscale interface, else loopback (a userspace-networking tailscaled
// forwards tailnet connections to 127.0.0.1). Never the LAN.
func ListenAddrs(port string) []string {
	_, cgnat, _ := net.ParseCIDR("100.64.0.0/10")
	_, ts6, _ := net.ParseCIDR("fd7a:115c:a1e0::/48")
	var out []string
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if ok && (cgnat.Contains(ipn.IP) || ts6.Contains(ipn.IP)) {
			out = append(out, net.JoinHostPort(ipn.IP.String(), port))
		}
	}
	if len(out) == 0 {
		out = []string{net.JoinHostPort("127.0.0.1", port)}
	}
	return out
}
