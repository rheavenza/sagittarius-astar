package remote

// Access from outside the private network. `aig relay --public-url` adds a
// second listener (PublicHandler) on loopback, behind an HTTPS proxy such as
// Tailscale Funnel. What it accepts differs from the private Handler:
//
//   - phones: only paired devices, each with its own key (devices.go). The
//     relay token opens nothing, and pairing codes can't be created here;
//   - aig sessions: the relay token, over TLS;
//   - phone input is marked Frame.Public, and the desktop then refuses sudo
//     and permission changes (tui/remote.go).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxPublicHandshakes bounds unauthenticated connections on the public side.
const maxPublicHandshakes = 32

// public is the relay's configuration for access from outside.
type public struct {
	url     string // https://host, no trailing slash
	host    string // host[:port] of url
	devices *DeviceStore
	slots   chan struct{}
}

// EnablePublic turns on access through publicURL, the HTTPS address whose
// proxy forwards to PublicHandler. Call it before serving.
func (r *Relay) EnablePublic(publicURL string, devices *DeviceStore) error {
	u, err := url.Parse(strings.TrimSpace(publicURL))
	if err != nil || u.Scheme != "https" || u.Host == "" || strings.Trim(u.Path, "/") != "" {
		return fmt.Errorf("public URL %q: want https://host", publicURL)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Host, ":443"))
	r.public = &public{url: "https://" + host, host: host, devices: devices, slots: make(chan struct{}, maxPublicHandshakes)}
	return nil
}

// PublicHandler serves the side that faces the internet. It needs
// EnablePublic.
func (r *Relay) PublicHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", securityHeaders(staticFiles()))
	mux.HandleFunc("/ws/host", func(w http.ResponseWriter, req *http.Request) { r.serveHost(w, req, true) })
	mux.HandleFunc("/ws/client", func(w http.ResponseWriter, req *http.Request) { r.serveClient(w, req, true) })
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		mux.ServeHTTP(w, req)
	})
}

// handshake takes a slot for an unauthenticated public connection; release
// may be called more than once.
func (p *public) handshake() (release func(), ok bool) {
	select {
	case p.slots <- struct{}{}:
		done := false
		return func() {
			if !done {
				done = true
				<-p.slots
			}
		}, true
	default:
		return func() {}, false
	}
}

// refuseProxied rejects requests that a public proxy forwarded to the
// private handler by mistake (a Funnel or tunnel on the wrong port).
func refuseProxied(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Tailscale-Funnel-Request") != "" || req.Header.Get("Cf-Connecting-Ip") != "" {
			http.Error(w, "this is the relay's private port: forward the public one (aig relay --public-url)", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, req)
	})
}

// ── admin API (private handler only) ─────────────────────────────────────────

// Pairing is a new one-time pairing link.
type Pairing struct {
	Link    string    `json:"link"`
	Expires time.Time `json:"expires"`
}

// Recovery is the state of the recovery codes. Codes is only set when they
// have just been made.
type Recovery struct {
	Codes []string `json:"codes,omitempty"`
	Left  int      `json:"left"`
	URL   string   `json:"url"`
}

func (r *Relay) admin(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if !r.hostAuthorized(w, req) {
			return
		}
		if r.public == nil {
			http.Error(w, "access from outside is off: start the relay with --public-url", http.StatusConflict)
			return
		}
		h(w, req)
	}
}

func (r *Relay) adminRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/pair", r.admin(func(w http.ResponseWriter, _ *http.Request) {
		code, exp, err := r.public.devices.NewPairing()
		if err != nil {
			http.Error(w, err.Error(), http.StatusTooManyRequests)
			return
		}
		r.logf("relay: new pairing code")
		writeJSON(w, Pairing{Link: r.public.url + "/#p=" + code, Expires: exp})
	}))
	mux.HandleFunc("POST /api/recovery", r.admin(func(w http.ResponseWriter, _ *http.Request) {
		codes, err := r.public.devices.NewRecovery()
		if err != nil {
			r.logf("relay: recovery codes: %v", err)
			http.Error(w, "the relay could not save the codes", http.StatusInternalServerError)
			return
		}
		r.logf("relay: new recovery codes")
		writeJSON(w, Recovery{Codes: codes, Left: len(codes), URL: r.public.url})
	}))
	mux.HandleFunc("GET /api/recovery", r.admin(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, Recovery{Left: r.public.devices.RecoveryLeft(), URL: r.public.url})
	}))
	mux.HandleFunc("GET /api/devices", r.admin(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, r.public.devices.List())
	}))
	mux.HandleFunc("DELETE /api/devices/{id}", r.admin(func(w http.ResponseWriter, req *http.Request) {
		id := req.PathValue("id")
		found, err := r.public.devices.Revoke(id)
		if err != nil {
			r.logf("relay: revoke: %v", err)
			http.Error(w, "the relay could not save the change", http.StatusInternalServerError)
			return
		}
		if !found {
			http.Error(w, "no such device", http.StatusNotFound)
			return
		}
		r.mu.Lock()
		for c := range r.clients {
			if c.device == id {
				c.close()
			}
		}
		r.mu.Unlock()
		r.logf("relay: device %s revoked", id)
		w.WriteHeader(http.StatusNoContent)
	}))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

// Admin calls a relay's admin API over the private network.
type Admin struct{ Relay, Token string }

func (a Admin) call(ctx context.Context, method, path string, out any) error {
	base := strings.TrimRight(strings.TrimSpace(a.Relay), "/")
	if _, err := WebSocketURL(base, "host"); err != nil { // never send the token in clear text over the internet
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(nil))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.Token)
	client := &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return errors.New("the relay refused the token")
	case resp.StatusCode == http.StatusMethodNotAllowed, resp.StatusCode == http.StatusNotFound && path != "" && !strings.Contains(string(body), "no such device"):
		return errors.New("this address can't manage devices: use the relay's private address (or run the command on the relay machine), and check that the relay is up to date")
	case resp.StatusCode/100 != 2:
		return errors.New(strings.TrimSpace(string(body)))
	case out == nil:
		return nil
	}
	return json.Unmarshal(body, out)
}

// Pair creates a one-time pairing link.
func (a Admin) Pair(ctx context.Context) (p Pairing, err error) {
	err = a.call(ctx, http.MethodPost, "/api/pair", &p)
	return p, err
}

// NewRecovery replaces the recovery codes.
func (a Admin) NewRecovery(ctx context.Context) (r Recovery, err error) {
	err = a.call(ctx, http.MethodPost, "/api/recovery", &r)
	return r, err
}

// Recovery tells how many recovery codes are left.
func (a Admin) Recovery(ctx context.Context) (r Recovery, err error) {
	err = a.call(ctx, http.MethodGet, "/api/recovery", &r)
	return r, err
}

// Devices lists the paired devices.
func (a Admin) Devices(ctx context.Context) (d []Device, err error) {
	err = a.call(ctx, http.MethodGet, "/api/devices", &d)
	return d, err
}

// Revoke removes a device and closes its connections.
func (a Admin) Revoke(ctx context.Context, id string) error {
	return a.call(ctx, http.MethodDelete, "/api/devices/"+url.PathEscape(id), nil)
}

// privateHost reports whether host can only be on this machine or a private
// network, where plain http is acceptable (a tailnet encrypts by itself).
func privateHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip := net.ParseIP(host); ip != nil {
		_, cgnat, _ := net.ParseCIDR("100.64.0.0/10")
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || cgnat.Contains(ip)
	}
	if !strings.Contains(host, ".") {
		return true // localhost, MagicDNS and LAN names
	}
	for _, s := range []string{".ts.net", ".local", ".lan", ".internal", ".home.arpa", ".localhost"} {
		if strings.HasSuffix(host, s) {
			return true
		}
	}
	return false
}
