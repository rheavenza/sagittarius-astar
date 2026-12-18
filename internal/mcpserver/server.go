// Package mcpserver is a small Model Context Protocol server over stdio: it
// offers tools to whatever MCP client started it (Claude Code, Codex, …).
// The client side, which uses other servers' tools, is internal/mcp.
package mcpserver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"sync"
)

// versions are the protocol revisions this server works with, newest first.
var versions = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

const maxMessage = 10 << 20

// Tool is one tool. Call gets the raw arguments and the MCP client's name;
// its result is sent as JSON text, an error as a tool error the model sees.
type Tool struct {
	Name        string
	Description string
	Schema      map[string]any
	ReadOnly    bool
	Call        func(ctx context.Context, client string, args json.RawMessage) (any, error)
}

// Server serves tools to one client.
type Server struct {
	Name, Version string
	Instructions  string
	Tools         []Tool

	mu      sync.Mutex
	out     *json.Encoder
	client  string
	running map[string]context.CancelFunc // request id → cancel
}

type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (s *Server) reply(id json.RawMessage, result any, e *rpcError) {
	m := map[string]any{"jsonrpc": "2.0", "id": id}
	if e != nil {
		m["error"] = e
	} else {
		m["result"] = result
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.out.Encode(m)
}

// Serve handles messages from in until it ends, then cancels running calls.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	var calls sync.WaitGroup
	defer calls.Wait()
	defer cancel()
	s.out = json.NewEncoder(out)
	s.running = map[string]context.CancelFunc{}

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), maxMessage)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var r request
		if err := json.Unmarshal(line, &r); err != nil {
			s.reply(json.RawMessage("null"), nil, &rpcError{-32700, "parse error"})
			continue
		}
		if len(r.ID) == 0 {
			s.notification(r)
			continue
		}
		switch r.Method {
		case "initialize":
			s.reply(r.ID, s.initialize(r.Params), nil)
		case "ping":
			s.reply(r.ID, struct{}{}, nil)
		case "tools/list":
			s.reply(r.ID, map[string]any{"tools": s.list()}, nil)
		case "tools/call":
			cctx, ccancel := context.WithCancel(ctx)
			id := string(r.ID)
			s.mu.Lock()
			s.running[id] = ccancel
			s.mu.Unlock()
			calls.Add(1)
			go func() {
				defer calls.Done()
				result, e := s.call(cctx, r.Params)
				cancelled := cctx.Err() != nil
				s.mu.Lock()
				delete(s.running, id)
				s.mu.Unlock()
				ccancel()
				if !cancelled { // a cancelled request gets no answer
					s.reply(r.ID, result, e)
				}
			}()
		default:
			s.reply(r.ID, nil, &rpcError{-32601, "method not found: " + r.Method})
		}
	}
	return sc.Err()
}

func (s *Server) notification(r request) {
	if r.Method != "notifications/cancelled" {
		return
	}
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(r.Params, &p) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.running[string(p.RequestID)]; c != nil {
		c()
	}
}

func (s *Server) initialize(params json.RawMessage) any {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
		ClientInfo      struct {
			Name string `json:"name"`
		} `json:"clientInfo"`
	}
	_ = json.Unmarshal(params, &p)
	s.mu.Lock()
	s.client = p.ClientInfo.Name
	s.mu.Unlock()
	v := versions[0]
	if slices.Contains(versions, p.ProtocolVersion) {
		v = p.ProtocolVersion
	}
	return map[string]any{
		"protocolVersion": v,
		"capabilities":    map[string]any{"tools": struct{}{}},
		"serverInfo":      map[string]any{"name": s.Name, "version": s.Version},
		"instructions":    s.Instructions,
	}
}

func (s *Server) list() []map[string]any {
	out := make([]map[string]any, 0, len(s.Tools))
	for _, t := range s.Tools {
		out = append(out, map[string]any{
			"name": t.Name, "description": t.Description, "inputSchema": t.Schema,
			"annotations": map[string]any{"readOnlyHint": t.ReadOnly},
		})
	}
	return out
}

func (s *Server) call(ctx context.Context, params json.RawMessage) (any, *rpcError) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &rpcError{-32602, "invalid params"}
	}
	i := slices.IndexFunc(s.Tools, func(t Tool) bool { return t.Name == p.Name })
	if i < 0 {
		return nil, &rpcError{-32602, "unknown tool: " + p.Name}
	}
	if len(p.Arguments) == 0 || string(p.Arguments) == "null" {
		p.Arguments = json.RawMessage("{}")
	}
	s.mu.Lock()
	client := s.client
	s.mu.Unlock()
	res, err := s.Tools[i].Call(ctx, client, p.Arguments)
	if err != nil {
		return toolText(err.Error(), true), nil
	}
	b, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return toolText(errors.New("encoding the result: "+err.Error()).Error(), true), nil
	}
	return toolText(string(b), false), nil
}

func toolText(text string, isError bool) any {
	return map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isError}
}
