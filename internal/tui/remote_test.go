package tui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/gorilla/websocket"

	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/remote"
)

// pump is runUntil for models with commands that block (waitRemote): every
// queued command runs in its own goroutine and messages are applied as they
// arrive.
func (d *driver) pump(what string, pred func(Model) bool) {
	d.t.Helper()
	if d.results == nil {
		d.results = make(chan tea.Msg, 64)
	}
	deadline := time.After(10 * time.Second)
	for !pred(d.m) {
		for _, c := range d.queue {
			if c != nil {
				go func(c tea.Cmd) { d.results <- c() }(c)
			}
		}
		d.queue = nil
		select {
		case msg := <-d.results:
			switch msg := msg.(type) {
			case nil, spinner.TickMsg:
			case tea.BatchMsg:
				d.queue = append(d.queue, msg...)
			default:
				d.send(msg)
			}
		case <-time.After(20 * time.Millisecond): // re-check (e.g. frames on another link)
		case <-deadline:
			d.t.Fatalf("never reached: %s (state=%d)", what, d.m.appState)
		}
	}
}

type testPhone struct {
	t  *testing.T
	ws *websocket.Conn
	in chan remote.Frame
}

func dialTestPhone(t *testing.T, srvURL, token string) *testPhone {
	t.Helper()
	u, _ := remote.WebSocketURL(srvURL, "client")
	ws, _, err := websocket.DefaultDialer.Dial(u, http.Header{"Origin": {srvURL}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	p := &testPhone{t: t, ws: ws, in: make(chan remote.Frame, 1024)}
	go func() {
		for {
			var f remote.Frame
			if ws.ReadJSON(&f) != nil {
				close(p.in)
				return
			}
			p.in <- f
		}
	}()
	p.send(remote.Frame{Type: remote.TypeAuth, Token: token})
	return p
}

func (p *testPhone) send(f remote.Frame) {
	if err := p.ws.WriteJSON(f); err != nil {
		p.t.Fatal(err)
	}
}

// until waits for a frame matching pred while the TUI keeps running.
func (p *testPhone) until(d *driver, what string, pred func(remote.Frame) bool) remote.Frame {
	p.t.Helper()
	var got remote.Frame
	found := false
	d.pump(what, func(Model) bool {
		for !found {
			select {
			case f, ok := <-p.in:
				if !ok {
					p.t.Fatalf("phone link closed waiting for %s", what)
				}
				if pred(f) {
					got, found = f, true
				}
			default:
				return false
			}
		}
		return true
	})
	return got
}

func TestRemoteControlEndToEnd(t *testing.T) {
	d := newDriver(t, &fakeProvider{replies: []scripted{
		{tokens: []string{"Hello ", "from aig."}},
		{calls: []llm.ToolCall{{ID: "c1", Name: "run_command", Args: map[string]any{"command": "echo remote-ok"}}}},
		{tokens: []string{"Done."}},
	}})
	token := remote.NewToken()
	srv := httptest.NewServer(remote.NewRelay(token, t.Logf).Handler())
	defer srv.Close()
	t.Setenv("AIG_REMOTE_RELAY", srv.URL)
	t.Setenv("AIG_REMOTE_TOKEN", token)
	t.Cleanup(func() { d.m.stopRemote() })

	d.submit("/remote")
	d.pump("connected", func(m Model) bool { return m.remote != nil && m.remote.connected })
	if out := output(d.m); !strings.Contains(out, "Remote control connected") {
		t.Errorf("no connected note:\n%s", out)
	}
	if !strings.Contains(d.m.View(), "📡") {
		t.Error("status bar should show the remote indicator")
	}

	p := dialTestPhone(t, srv.URL, token)
	list := p.until(d, "session list", func(f remote.Frame) bool { return f.Type == remote.TypeSessions && len(f.Sessions) == 1 })
	if s := list.Sessions[0]; s.ID != "test-session" || s.Model != "test-model" {
		t.Fatalf("session = %+v", s)
	}
	p.send(remote.Frame{Type: remote.TypeAttach, Session: list.Sessions[0].Session})
	p.until(d, "status", func(f remote.Frame) bool { return f.Type == remote.TypeStatus && f.Status.State == "idle" })

	// A message from the phone runs a turn; the reply is mirrored back.
	d.m.textarea.SetValue("my draft")
	p.send(remote.Frame{Type: remote.TypeMessage, Text: "hi from the phone"})
	p.until(d, "assistant reply", func(f remote.Frame) bool {
		if f.Type != remote.TypeAppend {
			return false
		}
		for _, it := range f.Items {
			if it.Role == "assistant" && it.Text == "Hello from aig." {
				return true
			}
		}
		return false
	})
	d.pump("turn done", idle)
	if got := d.m.history[1].Content; got != "hi from the phone" {
		t.Fatalf("user message = %q", got)
	}
	if d.m.textarea.Value() != "my draft" {
		t.Errorf("the terminal draft was lost: %q", d.m.textarea.Value())
	}

	// An approval is answered from the phone.
	p.send(remote.Frame{Type: remote.TypeMessage, Text: "run it"})
	ap := p.until(d, "approval", func(f remote.Frame) bool { return f.Type == remote.TypeApproval && f.Approval != nil })
	if ap.Approval.Kind != "command" || ap.Approval.Command != "echo remote-ok" {
		t.Fatalf("approval = %+v", ap.Approval)
	}
	// A stale id is refused.
	p.send(remote.Frame{Type: remote.TypeApprove, ID: ap.Approval.ID + 1, Decision: "yes"})
	p.until(d, "stale notice", func(f remote.Frame) bool {
		return f.Type == remote.TypeNotice && strings.Contains(f.Notice.Text, "already answered")
	})
	p.send(remote.Frame{Type: remote.TypeApprove, ID: ap.Approval.ID, Decision: "yes"})
	p.until(d, "approval cleared", func(f remote.Frame) bool { return f.Type == remote.TypeApproval && f.Approval == nil })
	d.pump("turn done", idle)
	var toolOut string
	for _, m := range d.m.history {
		if m.Role == llm.RoleTool {
			toolOut = m.Content
		}
	}
	if !strings.Contains(toolOut, "remote-ok") {
		t.Fatalf("approved command didn't run: %q", toolOut)
	}
	if !strings.Contains(output(d.m), "approved on the phone") {
		t.Errorf("terminal should say who approved:\n%s", output(d.m))
	}

	// Commands that need the terminal are refused.
	p.send(remote.Frame{Type: remote.TypeMessage, Text: "/quit"})
	p.until(d, "refused command", func(f remote.Frame) bool {
		return f.Type == remote.TypeNotice && strings.Contains(f.Notice.Text, "/quit only works in the terminal")
	})

	// /remote off closes the link.
	d.submit("/remote off")
	if d.m.remote != nil {
		t.Fatal("/remote off should stop remote control")
	}
}

func TestRemoteNeedsConfig(t *testing.T) {
	d := newDriver(t, nil)
	t.Setenv("AIG_REMOTE_RELAY", "")
	t.Setenv("AIG_REMOTE_TOKEN", "")
	d.submit("/remote")
	if d.m.remote != nil || !strings.Contains(output(d.m), "aig relay") {
		t.Fatalf("missing config should explain the setup:\n%s", output(d.m))
	}
}

func TestRemoteAutoFromConfig(t *testing.T) {
	token := remote.NewToken()
	srv := httptest.NewServer(remote.NewRelay(token, t.Logf).Handler())
	defer srv.Close()
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg := filepath.Join(home, ".config", "aig", "config.json")
	os.MkdirAll(filepath.Dir(cfg), 0o755)
	os.WriteFile(cfg, []byte(`{"remote": {"relay": "`+srv.URL+`", "token": "`+token+`", "auto": true}}`), 0o600)
	d := newDriverInHome(t, nil, home)
	t.Cleanup(func() { d.m.stopRemote() })
	if d.m.remote == nil {
		t.Fatal(`"auto": true should start remote control`)
	}
	d.queue = append(d.queue, d.m.Init())
	d.pump("connected", func(m Model) bool { return m.remote.connected })
}
