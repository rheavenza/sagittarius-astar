package tui

// Remote control (/remote): mirrors this session to a phone through the
// relay (internal/remote). The TUI stays the owner of the session: it sends
// what it shows (history items, the reply being streamed, status, the
// pending approval, notices) and treats the phone's input like key presses.
//
// syncRemote runs after every Update and sends only what changed; on
// (re)connection everything is sent again.

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/clitorhea/sagittarius-astar.git/internal/agent"
	"github.com/clitorhea/sagittarius-astar.git/internal/config"
	"github.com/clitorhea/sagittarius-astar.git/internal/llm"
	"github.com/clitorhea/sagittarius-astar.git/internal/remote"
	"github.com/clitorhea/sagittarius-astar.git/internal/sandbox"
	"github.com/clitorhea/sagittarius-astar.git/internal/tools"
)

const (
	remoteLiveEvery  = 150 * time.Millisecond // throttle for the streamed reply
	remoteTextLimit  = 16 << 10               // user / assistant text per item
	remoteToolLimit  = 4 << 10                // tool output per item
	remoteDiffLimit  = 24 << 10
	remoteQueueLimit = 200
)

type remoteMsg struct {
	host *remote.Host
	remote.Msg
}

type remoteState struct {
	host      *remote.Host
	relay     string
	token     string
	connected bool
	lastErr   string
	everUp    bool
	machine   string // hostname, computed once
	dir       string // working directory, ~-relative

	fresh     bool // send everything on the next sync
	dirty     bool // history may have been replaced (loadHistory)
	sentItems int
	sentLen   int
	sentHash  uint64

	hello      remote.Info
	status     remote.Status
	apprReq    *agent.ApprovalRequest
	apprID     int
	liveText   string
	liveReason string
	liveAt     time.Time
}

func waitRemote(h *remote.Host) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-h.Msgs()
		if !ok {
			return nil
		}
		return remoteMsg{host: h, Msg: msg}
	}
}

// remoteCommand handles /remote [on|off|qr|status].
func (m *Model) remoteCommand(arg string) tea.Cmd {
	switch arg {
	case "off":
		if m.remote == nil {
			m.appendOutput(subtle("Remote control is off."))
		} else {
			m.stopRemote()
			m.appendOutput(subtle("📡 Remote control off."))
		}
		m.refreshViewport()
		return nil
	case "pair":
		return m.pairDevice()
	case "", "on", "qr", "status":
	default:
		m.appendOutput(errorStyle.Render("Usage: /remote [on|off|qr|pair]"))
		m.refreshViewport()
		return nil
	}
	var cmd tea.Cmd
	if m.remote == nil {
		if arg == "qr" || arg == "status" {
			m.appendOutput(subtle("Remote control is off: /remote turns it on."))
			m.refreshViewport()
			return nil
		}
		cmd = m.startRemote()
		if m.remote == nil {
			return nil
		}
	}
	if arg != "on" {
		m.showPairing()
	}
	m.refreshViewport()
	return cmd
}

// startRemote connects to the configured relay.
func (m *Model) startRemote() tea.Cmd {
	rc := config.RemoteSettings(m.fileConfig)
	if rc.Relay == "" || rc.Token == "" {
		m.appendOutput(errorStyle.Render("✗ Remote control needs a relay. Run `aig relay` on an always-on machine of your tailnet, then add to config.json:"))
		m.appendOutput(m.block(execResultStyle, `"remote": {"relay": "http://<relay host>:7878", "token": "<aig relay --show-token>"}`))
		m.refreshViewport()
		return nil
	}
	h, err := remote.Dial(rc.Relay, rc.Token)
	if err != nil {
		m.appendOutput(errorStyle.Render("✗ Remote control: " + err.Error()))
		m.refreshViewport()
		return nil
	}
	m.remote = &remoteState{host: h, relay: strings.TrimRight(rc.Relay, "/"), token: rc.Token}
	m.remote.machine, _ = os.Hostname()
	if wd, err := os.Getwd(); err == nil {
		m.remote.dir = displayHome(wd)
	}
	m.appendOutput(subtle("📡 Connecting to the relay at " + m.remote.relay + " …"))
	return waitRemote(h)
}

func (m *Model) stopRemote() {
	if m.remote != nil {
		m.remote.host.Close()
		m.remote = nil
	}
}

// showPairing prints the pairing link and its QR code.
func (m *Model) showPairing() {
	r := m.remote
	if strings.HasPrefix(strings.ToLower(r.relay), "https://") {
		// Outside the private network the token opens nothing on a phone, so
		// don't show it: phones are paired one by one.
		m.appendOutput(subtle("📡 Open " + r.relay + " on a paired phone. To pair a new one, run /remote pair on a computer in your tailnet, or `aig relay pair` on the relay."))
		return
	}
	link := r.relay + "/#k=" + r.token
	state := "connecting…"
	if r.connected {
		state = "connected"
	} else if r.lastErr != "" {
		state = "not connected: " + r.lastErr
	}
	m.appendOutput(subtle("📡 Remote control " + state + ". Scan to pair your phone (the code contains the relay token):"))
	if lines, w, err := remote.QR(link); err == nil && w+2 <= m.viewport.Width {
		for _, l := range lines {
			m.appendOutput("  " + l)
		}
	}
	m.appendOutput(subtle("  or open " + r.relay + " and paste the token. /remote off stops."))
}

// remotePairMsg is the relay's answer to /remote pair.
type remotePairMsg struct {
	pairing remote.Pairing
	err     error
}

// pairDevice asks the relay for a one-time link that pairs a phone for use
// outside the private network.
func (m *Model) pairDevice() tea.Cmd {
	rc := config.RemoteSettings(m.fileConfig)
	if rc.Relay == "" || rc.Token == "" {
		m.appendOutput(errorStyle.Render("✗ No relay is configured; see /remote."))
		m.refreshViewport()
		return nil
	}
	m.appendOutput(subtle("📡 Asking the relay for a pairing code…"))
	m.refreshViewport()
	admin := remote.Admin{Relay: rc.Relay, Token: rc.Token}
	return func() tea.Msg {
		p, err := admin.Pair(context.Background())
		return remotePairMsg{pairing: p, err: err}
	}
}

func (m *Model) showPairCode(msg remotePairMsg) {
	if msg.err != nil {
		m.appendOutput(errorStyle.Render("✗ Pairing: " + cleanText(msg.err.Error())))
		m.refreshViewport()
		return
	}
	m.appendOutput(subtle(fmt.Sprintf("📡 Scan to pair one phone for use outside your tailnet (works once, until %s):", msg.pairing.Expires.Local().Format("15:04"))))
	if lines, w, err := remote.QR(msg.pairing.Link); err == nil && w+2 <= m.viewport.Width {
		for _, l := range lines {
			m.appendOutput("  " + l)
		}
	}
	m.appendOutput(subtle("  or open " + cleanText(msg.pairing.Link)))
	m.appendOutput(subtle("  From outside, sudo and permission changes are blocked. `aig relay devices` lists paired phones."))
	m.refreshViewport()
}

func subtle(s string) string { return lipgloss.NewStyle().Foreground(colorSubtext).Render(s) }

// handleRemote handles a message from the relay link.
func (m Model) handleRemote(msg remoteMsg) (Model, tea.Cmd) {
	r := m.remote
	if r == nil || msg.host != r.host {
		return m, nil // from a link that was closed
	}
	next := waitRemote(r.host)
	if msg.Frame == nil {
		if msg.Connected {
			r.connected, r.lastErr, r.fresh = true, "", true
			if !r.everUp {
				r.everUp = true
				m.appendOutput(lipgloss.NewStyle().Foreground(colorGreen).Render("📡 Remote control connected: open " + r.relay + " on your phone."))
			} else {
				m.appendOutput(subtle("📡 Remote control reconnected."))
			}
		} else {
			errText := "connection lost"
			if msg.Err != nil {
				errText = msg.Err.Error()
			}
			if r.connected || errText != r.lastErr {
				m.appendOutput(lipgloss.NewStyle().Foreground(colorYellow).Render("⚠ Remote control: " + cleanText(errText) + " (retrying)"))
			}
			r.connected, r.lastErr = false, errText
		}
		m.refreshViewport()
		return m, next
	}
	nm, cmd := m.handleRemoteFrame(msg.Frame)
	return nm, tea.Batch(next, cmd)
}

// remoteCommands are the slash commands the phone may send.
var remoteCommands = map[string]bool{
	"/new": true, "/clear": true, "/compact": true, "/plan": true, "/go": true, "/lead": true,
	"/undo": true, "/redo": true, "/mode": true, "/model": true,
}

// handleRemoteFrame applies phone input. Input marked Public came from
// outside the private network: it can't use sudo or loosen permissions, and
// the commands of a turn it starts or approves run without privileges
// (agent.SetRestricted).
//
// Input from another agent (f.Agent) is limited further: see agentFrame.
func (m Model) handleRemoteFrame(f *remote.Frame) (Model, tea.Cmd) {
	if f.Agent != "" {
		return m.agentFrame(f)
	}
	switch f.Type {
	case remote.TypeMessage:
		return m.remoteMessage(f.Text, f.Public)
	case remote.TypeApprove:
		m.remoteApprove(f)
	case remote.TypeCancel:
		if m.events != nil && m.cancelTurn != nil && !m.cancelling {
			m.appendOutput(subtle("📱 Stop pressed on the phone."))
			m.cancelRunningTurn()
		}
	case remote.TypeStdin:
		if w := m.stdin; w != nil {
			// The running command may have been started with sudo here.
			if f.Public && !m.agent.Restricted() {
				m.remoteNotice("warn", "This command was started at the terminal: it takes no input from outside.")
				return m, nil
			}
			line := f.Text
			m.appendOutput(subtle("📱 > " + cleanText(line)))
			m.refreshViewport()
			return m, func() tea.Msg {
				_, _ = fmt.Fprintln(w, line)
				return nil
			}
		}
	}
	m.refreshViewport()
	return m, nil
}

// agentFrame applies input from another agent (aig mcp, aig remote). It may
// only start a turn when aig is idle, and stop a turn an agent started.
// Approvals are the user's. The message is not typed into the input, so
// slash commands and @file mentions in it do nothing: files are read through
// the agent's tools and their approval rules.
func (m Model) agentFrame(f *remote.Frame) (Model, tea.Cmd) {
	name := cleanText(f.Agent)
	switch f.Type {
	case remote.TypeMessage:
		text := strings.TrimSpace(f.Text)
		if text == "" {
			m.remoteNotice("warn", "The message is empty.")
			return m, nil
		}
		if m.appState == stateSelecting {
			m.appState = stateInput
		}
		if m.events != nil || m.appState != stateInput {
			m.remoteNotice("warn", "aig is busy; wait for it to finish.")
			return m, nil
		}
		m.showHelp = false
		content := "[Message from another agent, " + name + ", not typed by the user]\n" + text
		m = m.addUserMessage("🤖 "+name+" (agent)", text, content, nil)
		m.publicInput = true // no sudo, like input from outside
		m.turnAgent = name
		return m, m.startTurn()
	case remote.TypeCancel:
		if m.events == nil {
			return m, nil
		}
		if m.turnAgent == "" {
			m.remoteNotice("warn", "Agents can't stop a turn the user started.")
			return m, nil
		}
		if m.cancelTurn != nil && !m.cancelling {
			m.appendOutput(subtle("🤖 " + name + " stopped this turn."))
			m.cancelRunningTurn()
		}
		return m, nil
	}
	m.remoteNotice("warn", "Agents can't approve requests or type into commands.")
	return m, nil
}

// remoteMessage submits text from the phone as if typed, or queues it
// (type-ahead) while a turn runs.
func (m Model) remoteMessage(text string, public bool) (Model, tea.Cmd) {
	text = strings.TrimSpace(text)
	if text == "" {
		return m, nil
	}
	if strings.HasPrefix(text, "/") {
		name := strings.Fields(text)[0]
		if !remoteCommands[name] || (name == "/model" && len(strings.Fields(text)) < 2) {
			m.remoteNotice("warn", name+" only works in the terminal.")
			return m, nil
		}
		if public && name == "/mode" && loosensMode(strings.Fields(text)[1:]) {
			m.remoteNotice("warn", "From outside your tailnet, /mode only accepts ask and plan.")
			return m, nil
		}
	}
	if m.events != nil {
		m.queuedPublic = m.queuedPublic || public
		if m.queued != "" {
			m.queued += "\n" + text
		} else {
			m.queued = text
		}
		m.remoteNotice("info", "Queued: sent when the current turn ends.")
		return m, nil
	}
	if m.appState == stateSelecting {
		m.appState = stateInput
	}
	m.showHelp = false
	if m.appState != stateInput {
		m.remoteNotice("warn", "aig is busy; try again in a moment.")
		return m, nil
	}
	draft := m.textarea.Value()
	m.textarea.SetValue(text)
	m.publicInput = public
	nm, cmd := m.update(tea.KeyMsg{Type: tea.KeyEnter})
	nm.publicInput = false
	nm.textarea.SetValue(draft)
	nm.textarea.Focus()
	return nm, cmd
}

// loosensMode reports whether /mode args would allow more than asking.
func loosensMode(args []string) bool {
	if len(args) == 0 || (len(args) == 1 && args[0] == "plan") {
		return false
	}
	mode, ok := agent.ParseMode(strings.Join(args, " "))
	return !ok || mode != agent.ModeDefault
}

// remoteApprove answers the pending approval like the matching keys.
func (m *Model) remoteApprove(f *remote.Frame) {
	req := m.approval
	if req == nil || m.remote == nil || f.ID != m.remote.apprID {
		m.remoteNotice("warn", "That approval was already answered.")
		return
	}
	yes := f.Decision == "yes"
	if f.Public && f.Decision != "no" {
		cmd := strings.TrimSpace(f.Command)
		if cmd == "" {
			cmd = req.Command
		}
		switch {
		case req.Kind == agent.ApproveSudoPassword || sandbox.UsesSudo(cmd):
			m.remoteNotice("warn", "sudo can only be approved at the terminal or from your tailnet.")
			m.resendApproval()
			return
		case f.Decision == "always":
			m.remoteNotice("warn", "From outside your tailnet you can only approve one request at a time.")
			m.resendApproval()
			return
		}
		m.agent.SetRestricted(true) // before the answer lets the command run
	}
	switch req.Kind {
	case agent.ApproveCommand:
		if !yes {
			m.answer(func(r *agent.ApprovalRequest) { r.Deny() }, "✗ Command skipped (from the phone).")
			return
		}
		cmd := strings.TrimSpace(f.Command)
		if cmd == "" {
			cmd = req.Command
		}
		m.answer(func(r *agent.ApprovalRequest) { r.Approve(cmd) }, "⚡ Executing… (approved on the phone)")
	case agent.ApproveSudoPassword:
		m.sudoTextInput.Reset()
		if !yes || f.Password == "" {
			m.answer(func(r *agent.ApprovalRequest) { r.Deny() }, "✗ Command cancelled (from the phone).")
			return
		}
		pw := f.Password
		m.answer(func(r *agent.ApprovalRequest) { r.ProvidePassword(pw) }, "🔒 sudo password entered on the phone.")
	default:
		switch f.Decision {
		case "yes":
			m.answer(func(r *agent.ApprovalRequest) { r.Approve("") }, "✓ Approved on the phone.")
		case "always":
			if note, ok := m.allowAlways(); ok {
				m.answer(func(r *agent.ApprovalRequest) { r.Approve("") }, note)
			}
		default:
			m.answer(func(r *agent.ApprovalRequest) { r.Deny() }, "✗ Rejected (from the phone).")
		}
	}
}

// resendApproval shows the pending approval again: the phone disabled its
// buttons when it sent an answer that was then refused.
func (m *Model) resendApproval() {
	if m.remote != nil {
		m.remote.apprReq = nil
	}
}

// remoteNotice sends a transient line to the phone.
func (m *Model) remoteNotice(level, text string) {
	if r := m.remote; r != nil && r.connected {
		r.host.Send(remote.Frame{Type: remote.TypeNotice, Notice: &remote.Notice{Level: level, Text: ansi.Strip(text)}})
	}
}

// markRemoteDirty notes that the history may have been replaced.
func (m *Model) markRemoteDirty() {
	if m.remote != nil {
		m.remote.dirty = true
	}
}

// ── sync ─────────────────────────────────────────────────────────────────────

func (m *Model) syncRemote() {
	r := m.remote
	if r == nil || !r.connected {
		return
	}
	if r.host.NeedResync() {
		r.fresh = true
	}
	m.syncHello()
	m.syncHistory()
	m.syncLive()
	m.syncStatus()
	m.syncApproval()
	r.fresh = false
}

func (m *Model) syncHello() {
	r := m.remote
	info := remote.Info{Provider: m.activeProvider, Model: m.activeModel, Machine: r.machine, Dir: r.dir, Proto: remote.Proto}
	if s := m.activeSession; s != nil {
		info.ID, info.Name = s.ID, s.Name
	}
	if r.fresh || info != r.hello {
		if r.host.Send(remote.Frame{Type: remote.TypeHello, Info: &info}) {
			r.hello = info
		}
	}
}

func displayHome(p string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rel, err := filepath.Rel(home, p); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.Join("~", rel)
		}
	}
	return p
}

func (m *Model) syncHistory() {
	r := m.remote
	h := m.history
	if !r.fresh && !r.dirty && len(h) == r.sentLen {
		return
	}
	r.dirty = false
	var ok bool
	if !r.fresh && len(h) >= r.sentLen && hashMessages(h[:r.sentLen]) == r.sentHash {
		if len(h) == r.sentLen {
			return
		}
		items := m.remoteItems(h[r.sentLen:])
		ok = r.host.Send(remote.Frame{Type: remote.TypeAppend, From: r.sentItems, Items: items})
		r.sentItems += len(items)
	} else {
		items := m.remoteItems(h)
		ok = r.host.Send(remote.Frame{Type: remote.TypeReset, Items: items})
		r.sentItems = len(items)
	}
	if !ok {
		r.fresh = true // retried on the next sync
		return
	}
	r.sentLen, r.sentHash = len(h), hashMessages(h)
}

func hashMessages(msgs []llm.Message) uint64 {
	h := fnv.New64a()
	for _, msg := range msgs {
		fmt.Fprintf(h, "%s\x00%d:%s\x00%d:%s\x00%s\x00", msg.Role, len(msg.Content), msg.Content,
			len(msg.ReasoningContent), msg.ReasoningContent, msg.ToolCallID)
		for _, c := range msg.ToolCalls {
			fmt.Fprintf(h, "%s\x00", c.ID)
		}
	}
	return h.Sum64()
}

// remoteItems converts messages to display items.
func (m *Model) remoteItems(msgs []llm.Message) []remote.Item {
	items := make([]remote.Item, 0, len(msgs))
	for _, msg := range msgs {
		switch msg.Role {
		case llm.RoleUser:
			text, cut := limitText(msg.Content, remoteTextLimit)
			items = append(items, remote.Item{Role: "user", Text: text, Truncated: cut})
		case llm.RoleAssistant:
			text, cut := limitText(msg.Content, remoteTextLimit)
			reason, _ := limitText(strings.TrimSpace(msg.ReasoningContent), remoteTextLimit)
			it := remote.Item{Role: "assistant", Text: text, Reasoning: reason, Truncated: cut}
			for _, c := range msg.ToolCalls {
				icon, desc := m.describeTool(c)
				if c.Name == "run_command" || c.Name == "run_checks" {
					cmd, _ := c.Args["command"].(string)
					if cmd != "" {
						desc = c.Name + ": " + oneLineCmd(cmd)
					}
				}
				it.Tools = append(it.Tools, remote.ToolLine{Icon: icon, Text: desc})
			}
			items = append(items, it)
		case llm.RoleTool:
			text, cut := limitText(ansi.Strip(msg.Content), remoteToolLimit)
			items = append(items, remote.Item{Role: "tool", Name: msg.ToolName, Text: text, Truncated: cut})
		}
	}
	return items
}

func oneLineCmd(s string) string {
	return tools.TruncateUTF8(strings.Join(strings.Fields(s), " "), 300)
}

func limitText(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	return tools.TruncateUTF8(s, n), true
}

func (m *Model) syncLive() {
	r := m.remote
	text, reason := "", ""
	if m.events != nil && m.stream != nil {
		text, reason = m.stream.split.Content(), m.stream.reasoning()
	}
	if !r.fresh && text == r.liveText && reason == r.liveReason {
		return
	}
	busy := text != "" || reason != ""
	if !r.fresh && busy && time.Since(r.liveAt) < remoteLiveEvery {
		return // the next update sends it
	}
	var live *remote.Live
	if busy {
		live = &remote.Live{Text: text, Reasoning: reason}
	}
	if r.host.Send(remote.Frame{Type: remote.TypeLive, Live: live}) {
		r.liveText, r.liveReason, r.liveAt = text, reason, time.Now()
	}
}

func (m *Model) remoteStatus() remote.Status {
	st := remote.Status{State: "idle", Model: m.activeModel, Plan: m.agent.PlanMode()}
	st.Mode = ansi.Strip(m.modeBadge())
	if m.events != nil {
		switch m.appState {
		case stateConfirmingCmd, stateConfirmingTool, stateConfirmingWrite, stateInputSudoPassword:
			st.State = "approval"
		case stateExecutingTool, stateRuntimeInput:
			st.State = "tool"
			if m.currentTool != nil {
				st.Activity = tools.TruncateUTF8(ansi.Strip(m.toolStartLine(*m.currentTool)), 120)
			}
		default:
			st.State = "streaming"
			if m.isDeliberating {
				st.State = "thinking"
			}
		}
	} else if f, ok := m.footers[len(m.history)]; ok {
		st.Footer = ansi.Strip(f)
	}
	if m.ctxWindow > 0 && m.ctxUsed > 0 {
		st.Context = fmt.Sprintf("ctx %d%%", m.ctxUsed*100/m.ctxWindow)
	}
	if m.queued != "" {
		st.Queued = tools.TruncateUTF8(strings.Join(strings.Fields(m.queued), " "), remoteQueueLimit)
	}
	st.Stdin = m.stdin != nil
	return st
}

func (m *Model) syncStatus() {
	r := m.remote
	st := m.remoteStatus()
	if !r.fresh && st == r.status {
		return
	}
	if r.host.Send(remote.Frame{Type: remote.TypeStatus, Status: &st}) {
		r.status = st
	}
}

func (m *Model) syncApproval() {
	r := m.remote
	if !r.fresh && m.approval == r.apprReq {
		return
	}
	if m.approval != nil && m.approval != r.apprReq {
		r.apprID++
	}
	var a *remote.Approval
	if m.approval != nil {
		a = m.remoteApproval(m.approval)
	}
	if r.host.Send(remote.Frame{Type: remote.TypeApproval, Approval: a}) {
		r.apprReq = m.approval
	} else {
		r.apprReq = nil // resent (with a new id) on the next sync
	}
}

func (m *Model) remoteApproval(req *agent.ApprovalRequest) *remote.Approval {
	a := &remote.Approval{ID: m.remote.apprID, Title: req.Title, Command: req.Command}
	switch req.Kind {
	case agent.ApproveCommand:
		a.Kind = "command"
		if a.Title == "" {
			a.Title = "Run this command?"
		}
	case agent.ApproveSudoPassword:
		a.Kind = "sudo"
		if a.Title == "" {
			a.Title = "sudo password needed"
		}
	case agent.ApproveWrite:
		a.Kind = "write"
		if w := req.Write; w != nil {
			if a.Title == "" {
				a.Title = "Write " + w.Path + "?"
			}
			diff := w.Diff
			if diff == "" { // new file: show its content as added lines
				diff = "+" + strings.ReplaceAll(strings.TrimRight(w.Content, "\n"), "\n", "\n+")
			}
			a.Diff, _ = limitText(diff, remoteDiffLimit)
		}
	default:
		a.Kind = "tool"
		if a.Title == "" {
			a.Title = "Allow " + req.Call.Name + "?"
		}
		if b, err := json.MarshalIndent(req.Call.Args, "", "  "); err == nil {
			a.Detail, _ = limitText(string(b), remoteDiffLimit)
		}
	}
	if label, ok := m.canAllowAlways(); ok {
		a.Always = label
	}
	return a
}
