package remote

// Control by other agents (Claude Code, Codex, scripts): `aig mcp` and
// `aig remote` connect to the relay like a phone, but say which agent they
// are. The relay then forwards only messages and Stop, marked Frame.Agent:
// approvals stay with the user (tui/remote.go enforces the rest).

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// Agent connects to live sessions on behalf of another agent. Every call uses
// its own short connection.
type Agent struct {
	Relay, Token string
	// Name identifies the agent in aig's transcript, e.g. "claude-code".
	Name string
}

// Outcome states.
const (
	StateDone     = "done"             // the turn ended; Reply is the answer
	StateFailed   = "failed"           // the turn ended with an error (Notices)
	StateRunning  = "running"          // still working: wait again
	StateApproval = "waiting_approval" // the user must answer Approval
)

// Outcome is where a session stands after Send or Wait.
type Outcome struct {
	Session  string    `json:"session"` // aig session id
	Name     string    `json:"name,omitempty"`
	Machine  string    `json:"machine,omitempty"`
	State    string    `json:"state"`
	Reply    string    `json:"reply,omitempty"`   // last answer (partial while running)
	Actions  []string  `json:"actions,omitempty"` // tool calls of the turn
	Activity string    `json:"activity,omitempty"`
	Approval *Approval `json:"approval,omitempty"`
	Notices  []string  `json:"notices,omitempty"`
}

// Transcript is a session's recent conversation.
type Transcript struct {
	Outcome
	Dir     string `json:"dir,omitempty"`
	Model   string `json:"model,omitempty"`
	Items   []Item `json:"items"`
	Omitted int    `json:"omitted,omitempty"` // older items left out
}

// agentView is one connection to the relay and the state it has received.
type agentView struct {
	ws       *websocket.Conn
	frames   chan Frame
	done     chan struct{}
	sessions []Info

	info     Info
	items    []Item
	live     *Live
	status   Status
	approval *Approval
	notices  []Notice
}

func (v *agentView) close() {
	close(v.done)
	_ = v.ws.Close()
}

var errRelayGone = errors.New("the relay closed the connection")

// next applies the next frame and returns it.
func (v *agentView) next(ctx context.Context) (Frame, error) {
	select {
	case f, ok := <-v.frames:
		if !ok {
			return f, errRelayGone
		}
		switch f.Type {
		case TypeSessions:
			v.sessions = f.Sessions
		case TypeHello:
			if f.Info != nil {
				v.info = *f.Info
			}
		case TypeReset:
			v.items = f.Items
		case TypeAppend:
			if f.From >= 0 && f.From <= len(v.items) {
				v.items = append(v.items[:f.From:f.From], f.Items...)
			}
		case TypeLive:
			v.live = f.Live
		case TypeStatus:
			if f.Status != nil {
				v.status = *f.Status
			}
		case TypeApproval:
			v.approval = f.Approval
		case TypeNotice:
			if f.Notice != nil {
				v.notices = append(v.notices, *f.Notice)
			}
		case TypeEnded:
			return f, errors.New("the session disconnected")
		case TypeError:
			if f.Error == "bad token" {
				return f, errors.New("the relay refused the token")
			}
			return f, errors.New(f.Error)
		}
		return f, nil
	case <-ctx.Done():
		return Frame{}, ctx.Err()
	}
}

// connect authenticates and receives the session list.
func (a Agent) connect(ctx context.Context) (*agentView, error) {
	u, err := WebSocketURL(a.Relay, "client")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	ws, _, err := websocket.DefaultDialer.DialContext(ctx, u, nil)
	if err != nil {
		return nil, fmt.Errorf("can't reach the relay: %w", err)
	}
	v := &agentView{ws: ws, frames: make(chan Frame, 64), done: make(chan struct{})}
	ws.SetReadLimit(hostReadLimit)
	go func() {
		defer close(v.frames)
		for {
			var f Frame
			if ws.ReadJSON(&f) != nil {
				return
			}
			select {
			case v.frames <- f:
			case <-v.done:
				return
			}
		}
	}()
	fail := func(err error) (*agentView, error) { v.close(); return nil, err }

	ch, err := v.next(ctx)
	switch {
	case err != nil:
		return fail(err)
	case ch.Public:
		return fail(errors.New("agents can only connect over the relay's private address (tailnet), not its public one"))
	case ch.Type != TypeChallenge || ch.Proto < ProtoAgent:
		// An older relay would pass us off as the user's phone.
		return fail(errors.New("the relay is too old for agents: update aig on the relay machine"))
	}
	name := strings.TrimSpace(a.Name)
	if name == "" {
		name = "agent"
	}
	if err := v.send(Frame{Type: TypeAuth, Token: a.Token, Agent: name}); err != nil {
		return fail(err)
	}
	for {
		f, err := v.next(ctx)
		if err != nil {
			return fail(err)
		}
		if f.Type == TypeSessions {
			return v, nil
		}
	}
}

func (v *agentView) send(f Frame) error {
	_ = v.ws.SetWriteDeadline(time.Now().Add(writeTimeout))
	return v.ws.WriteJSON(f)
}

// Sessions lists the live sessions.
func (a Agent) Sessions(ctx context.Context) ([]Info, error) {
	v, err := a.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer v.close()
	return v.sessions, nil
}

// pick finds the session sel names: its id (or a prefix of it), or a part of
// its name, machine or directory. An empty sel means the only live session.
func pick(list []Info, sel string) (Info, error) {
	if len(list) == 0 {
		return Info{}, errors.New("no live aig sessions: run /remote on in aig first")
	}
	sel = strings.ToLower(strings.TrimSpace(sel))
	var exact, loose []Info
	for _, s := range list {
		if sel != "" && (strings.ToLower(s.ID) == sel || strings.ToLower(s.Session) == sel) {
			exact = append(exact, s)
		}
		if strings.HasPrefix(strings.ToLower(s.ID), sel) ||
			strings.Contains(strings.ToLower(s.Name+"\n"+s.Machine+"\n"+s.Dir), sel) {
			loose = append(loose, s)
		}
	}
	found := exact
	if len(found) == 0 {
		found = loose
	}
	if len(found) == 1 {
		return found[0], nil
	}
	what := "several live sessions match"
	if len(found) == 0 {
		what, found = fmt.Sprintf("no live session matches %q", sel), list
	}
	var names []string
	for _, s := range found {
		names = append(names, fmt.Sprintf("%s (%q on %s, %s)", s.ID, s.Name, s.Machine, s.Dir))
	}
	return Info{}, fmt.Errorf("%s; choose one by id: %s", what, strings.Join(names, "; "))
}

// attach connects and receives the current state of the chosen session.
func (a Agent) attach(ctx context.Context, sel string) (*agentView, error) {
	v, err := a.connect(ctx)
	if err != nil {
		return nil, err
	}
	s, err := pick(v.sessions, sel)
	if err == nil && s.Proto < ProtoAgent {
		err = fmt.Errorf("aig on %s is too old for agents: update it", s.Machine)
	}
	if err == nil {
		err = v.send(Frame{Type: TypeAttach, Session: s.Session})
	}
	actx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for err == nil {
		var f Frame
		if f, err = v.next(actx); f.Type == TypeReady && err == nil {
			v.notices = nil // replayed ones are old news
			return v, nil
		}
	}
	v.close()
	return nil, err
}

func (v *agentView) idle() bool { return v.status.State == "idle" || v.status.State == "" }

// outcome describes the session now.
func (v *agentView) outcome() Outcome {
	o := Outcome{Session: v.info.ID, Name: v.info.Name, Machine: v.info.Machine, Approval: v.approval}
	start := 0
	for i, it := range v.items {
		if it.Role == "user" {
			start = i + 1
		}
	}
	for _, it := range v.items[start:] {
		if it.Role != "assistant" {
			continue
		}
		if it.Text != "" {
			o.Reply = it.Text
			if it.Truncated {
				o.Reply += "\n[shortened]"
			}
		}
		for _, t := range it.Tools {
			o.Actions = append(o.Actions, strings.TrimSpace(t.Icon+" "+t.Text))
		}
	}
	failed := false
	for _, n := range v.notices {
		o.Notices = append(o.Notices, n.Text)
		failed = failed || n.Level == "error"
	}
	switch {
	case v.approval != nil:
		o.State = StateApproval
	case !v.idle():
		o.State, o.Activity = StateRunning, v.status.Activity
		if v.live != nil && v.live.Text != "" {
			o.Reply = v.live.Text
		}
	case failed:
		o.State = StateFailed
	default:
		o.State = StateDone
	}
	return o
}

// Read returns the last n transcript items and where the session stands.
func (a Agent) Read(ctx context.Context, sel string, n int) (Transcript, error) {
	v, err := a.attach(ctx, sel)
	if err != nil {
		return Transcript{}, err
	}
	defer v.close()
	if n <= 0 {
		n = 20
	}
	omit := max(len(v.items)-n, 0)
	t := Transcript{Outcome: v.outcome(), Dir: v.info.Dir, Model: v.info.Model, Items: v.items[omit:], Omitted: omit}
	t.Reply, t.Actions = "", nil // already in Items
	if v.live != nil {
		t.Reply = v.live.Text
	}
	return t, nil
}

// Send gives an idle session a message and follows the turn for up to wait.
func (a Agent) Send(ctx context.Context, sel, text string, wait time.Duration) (Outcome, error) {
	if strings.TrimSpace(text) == "" {
		return Outcome{}, errors.New("the message is empty")
	}
	v, err := a.attach(ctx, sel)
	if err != nil {
		return Outcome{}, err
	}
	defer v.close()
	if !v.idle() || v.approval != nil {
		return Outcome{}, errors.New("the session is busy with another turn; wait for it to finish first")
	}
	if err := v.send(Frame{Type: TypeMessage, Text: text}); err != nil {
		return Outcome{}, err
	}
	// aig answers at once: the turn starts, or a notice says why not.
	sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for started := false; !started; {
		f, err := v.next(sctx)
		if errors.Is(err, context.DeadlineExceeded) {
			return Outcome{}, errors.New("aig did not answer; check the session before sending again")
		}
		if err != nil {
			return Outcome{}, err
		}
		switch f.Type {
		case TypeNotice:
			if f.Notice != nil && f.Notice.Level != "info" {
				return Outcome{}, errors.New("aig refused the message: " + f.Notice.Text)
			}
		case TypeStatus:
			started = !v.idle()
		case TypeApproval:
			started = v.approval != nil
		}
	}
	return v.follow(ctx, wait, 0)
}

// Wait follows the session until its turn ends or a new approval is needed,
// for up to wait. An idle session returns at once.
func (a Agent) Wait(ctx context.Context, sel string, wait time.Duration) (Outcome, error) {
	v, err := a.attach(ctx, sel)
	if err != nil {
		return Outcome{}, err
	}
	defer v.close()
	seen := 0
	if v.approval != nil {
		seen = v.approval.ID
	}
	return v.follow(ctx, wait, seen)
}

// follow returns when the turn ends, an approval other than seen is pending,
// or the time is up.
func (v *agentView) follow(ctx context.Context, wait time.Duration, seen int) (Outcome, error) {
	wctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for {
		if v.approval != nil && v.approval.ID != seen || v.approval == nil && v.idle() {
			return v.outcome(), nil
		}
		if _, err := v.next(wctx); err != nil {
			if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
				return v.outcome(), nil
			}
			return Outcome{}, err
		}
	}
}

// Stop cancels the running turn if an agent started it.
func (a Agent) Stop(ctx context.Context, sel string) (Outcome, error) {
	v, err := a.attach(ctx, sel)
	if err != nil {
		return Outcome{}, err
	}
	defer v.close()
	if v.idle() {
		return v.outcome(), nil
	}
	if err := v.send(Frame{Type: TypeCancel}); err != nil {
		return Outcome{}, err
	}
	sctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for !v.idle() {
		f, err := v.next(sctx)
		if err != nil {
			return Outcome{}, err
		}
		if f.Type == TypeNotice && f.Notice != nil && f.Notice.Level == "warn" {
			return Outcome{}, errors.New(f.Notice.Text)
		}
	}
	return v.outcome(), nil
}
