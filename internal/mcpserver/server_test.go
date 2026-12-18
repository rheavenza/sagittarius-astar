package mcpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestServer(t *testing.T) {
	started, cancelled := make(chan struct{}), make(chan struct{})
	s := &Server{Name: "x", Version: "1", Tools: []Tool{
		{Name: "echo", Schema: map[string]any{"type": "object"}, Call: func(_ context.Context, client string, args json.RawMessage) (any, error) {
			return map[string]any{"client": client, "args": args}, nil
		}},
		{Name: "fail", Call: func(context.Context, string, json.RawMessage) (any, error) { return nil, errors.New("nope") }},
		{Name: "slow", Call: func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
			close(started)
			<-ctx.Done()
			close(cancelled)
			return nil, ctx.Err()
		}},
	}}
	inR, in := io.Pipe()
	outR, outW := io.Pipe()
	ended := make(chan error, 1)
	go func() { ended <- s.Serve(context.Background(), inR, outW); outW.Close() }()
	out := bufio.NewScanner(outR)
	ask := func(line, want string) {
		t.Helper()
		_, _ = io.WriteString(in, line+"\n")
		if !out.Scan() || !strings.Contains(out.Text(), want) {
			t.Fatalf("%s\n got %s\nwant %s", line, out.Text(), want)
		}
	}
	ask(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2024-11-05","clientInfo":{"name":"codex"}}}`, `"protocolVersion":"2024-11-05"`)
	_, _ = io.WriteString(in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n\n")
	ask(`{"jsonrpc":"2.0","id":"a","method":"tools/list"}`, `"inputSchema":{"type":"object"}`)
	ask(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{"k":1}}}`, `\"client\": \"codex\"`)
	ask(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"fail"}}`, `"isError":true`)
	ask(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"none"}}`, `"code":-32602`)
	ask(`{"jsonrpc":"2.0","id":5,"method":"nope"}`, `"code":-32601`)
	ask(`{bad`, `"code":-32700`)
	// A slow call doesn't block others, and can be cancelled.
	_, _ = io.WriteString(in, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"slow"}}`+"\n")
	<-started
	ask(`{"jsonrpc":"2.0","id":7,"method":"ping"}`, `"id":7`)
	_, _ = io.WriteString(in, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":6}}`+"\n")
	<-cancelled
	ask(`{"jsonrpc":"2.0","id":8,"method":"ping"}`, `"id":8`)
	in.Close()
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
}
