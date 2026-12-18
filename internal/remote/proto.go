// Package remote mirrors a running aig TUI session to a phone.
//
//	aig (TUI) ──ws /ws/host──▶ relay (aig relay) ◀──ws /ws/client── phone browser
//
// The desktop connects out to the relay; it never listens. The relay keeps
// each session's current state in memory (transcript, live text, status,
// pending approval) so a phone that attaches mid-turn sees everything, and
// forwards the phone's input (messages, approvals, Stop) back to the host.
// The agent, the files and the API keys stay on the desktop.
//
// Both links carry JSON Frames, one per WebSocket text message.
package remote

// Frame types.
const (
	// host → relay → phone
	TypeHello    = "hello"    // Info
	TypeReset    = "reset"    // Items: the whole transcript
	TypeAppend   = "append"   // Items appended at index From
	TypeLive     = "live"     // Live: the reply being streamed (nil: none)
	TypeStatus   = "status"   // Status
	TypeApproval = "approval" // Approval (nil: none pending)
	TypeNotice   = "notice"   // Notice
	TypeReady    = "ready"    // relay → phone: the state sent on attach is complete

	// phone → relay → host
	TypeMessage = "message" // Text: a user message (or a few slash commands)
	TypeApprove = "approve" // ID, Decision, Command (edited), Password
	TypeCancel  = "cancel"  // stop the running turn
	TypeStdin   = "stdin"   // Text: a line for the running command's stdin

	// phone ↔ relay
	TypeChallenge = "challenge" // relay → phone, first: Public, Nonce
	TypeAuth      = "auth"      // phone → relay: Token, or (public) Device and Sig
	TypePair      = "pair"      // phone → relay (public): Code, Name, Key, Sig
	TypePaired    = "paired"    // relay → phone: Device
	TypeSessions  = "sessions"  // relay → phone: Sessions
	TypeAttach    = "attach"    // phone → relay: Session
	TypeDetach    = "detach"    // phone → relay
	TypeEnded     = "ended"     // relay → phone: the attached session went away
	TypeError     = "error"     // relay → phone: Error
)

// Frame is one message on either link. Only the fields of its Type are set.
type Frame struct {
	Type string `json:"type"`

	Info     *Info     `json:"info,omitempty"`
	Items    []Item    `json:"items,omitempty"`
	From     int       `json:"from,omitempty"`
	Live     *Live     `json:"live,omitempty"`
	Status   *Status   `json:"status,omitempty"`
	Approval *Approval `json:"approval,omitempty"`
	Notice   *Notice   `json:"notice,omitempty"`

	Text     string `json:"text,omitempty"`
	ID       int    `json:"id,omitempty"`
	Decision string `json:"decision,omitempty"` // yes | no | always
	Command  string `json:"command,omitempty"`
	Password string `json:"password,omitempty"`

	Token    string `json:"token,omitempty"`
	Session  string `json:"session,omitempty"`
	Sessions []Info `json:"sessions,omitempty"`
	Error    string `json:"error,omitempty"`

	// Public marks phone input that came from outside the private network.
	// Only the relay sets it.
	Public bool `json:"public,omitempty"`
	// Agent names the agent (not a person) that sent the input. It comes with
	// auth; the relay then sets it on everything it forwards.
	Agent  string `json:"agent,omitempty"`
	Proto  int    `json:"proto,omitempty"` // challenge: the relay's version
	Nonce  string `json:"nonce,omitempty"`
	Device string `json:"device,omitempty"`
	Code   string `json:"code,omitempty"`
	Name   string `json:"name,omitempty"`
	Key    string `json:"key,omitempty"`
	Sig    string `json:"sig,omitempty"`
}

// ProtoPublic is the first Info.Proto whose host enforces Frame.Public. The
// relay never forwards public input to an older one.
const ProtoPublic = 2

// ProtoAgent is the first version of relay and host that know Frame.Agent.
const ProtoAgent = 3

// Proto is this version, sent in Info.Proto and in the challenge.
const Proto = ProtoAgent

// Info describes a mirrored session.
type Info struct {
	Session   string `json:"session"` // relay connection id (set by the relay)
	ID        string `json:"id"`      // aig session id
	Name      string `json:"name"`
	Machine   string `json:"machine"`
	Dir       string `json:"dir"`
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	State     string `json:"state,omitempty"` // copied from Status by the relay
	Approval  bool   `json:"approval,omitempty"`
	Proto     int    `json:"proto,omitempty"`     // host protocol version
	Connected int64  `json:"connected,omitempty"` // unix seconds, set by the relay
}

// Item is one transcript entry, ready to display.
type Item struct {
	Role      string     `json:"role"` // user | assistant | tool
	Text      string     `json:"text,omitempty"`
	Reasoning string     `json:"reasoning,omitempty"`
	Tools     []ToolLine `json:"tools,omitempty"` // assistant: tool calls
	Name      string     `json:"name,omitempty"`  // tool: tool name
	Truncated bool       `json:"truncated,omitempty"`
}

// ToolLine is a tool call as the TUI describes it ("📖 read x.go:10-40").
type ToolLine struct {
	Icon string `json:"icon"`
	Text string `json:"text"`
}

// Live is the reply being streamed.
type Live struct {
	Text      string `json:"text,omitempty"`
	Reasoning string `json:"reasoning,omitempty"`
}

// Status is the session's state, shown in the phone's header.
type Status struct {
	State    string `json:"state"`              // idle | thinking | streaming | tool | approval
	Activity string `json:"activity,omitempty"` // running tool, e.g. "⚡ go test ./..."
	Mode     string `json:"mode,omitempty"`
	Plan     bool   `json:"plan,omitempty"`
	Model    string `json:"model,omitempty"`
	Context  string `json:"context,omitempty"` // "ctx 34%"
	Footer   string `json:"footer,omitempty"`  // last turn's footer
	Queued   string `json:"queued,omitempty"`  // type-ahead message waiting
	Stdin    bool   `json:"stdin,omitempty"`   // the running command reads stdin
}

// Approval is a pending approval request.
type Approval struct {
	ID      int    `json:"id"`
	Kind    string `json:"kind"` // command | write | tool | sudo
	Title   string `json:"title"`
	Command string `json:"command,omitempty"`
	Diff    string `json:"diff,omitempty"`
	Detail  string `json:"detail,omitempty"`
	Always  string `json:"always,omitempty"` // label of the "always" choice, if offered
}

// Notice is a transient line (warnings, errors, "turn cancelled").
type Notice struct {
	Level string `json:"level"` // info | warn | error
	Text  string `json:"text"`
}
