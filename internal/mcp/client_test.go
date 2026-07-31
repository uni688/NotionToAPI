package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

type rpcRequest struct {
	ID     *int64          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// newTestClient wires the client to an in-process fake server. handle is called
// for every inbound message; it writes raw JSON-RPC lines back via send.
func newTestClient(t *testing.T, handle func(req rpcRequest, send func(string))) *Client {
	t.Helper()

	clientOut, serverW := io.Pipe()
	serverR, clientIn := io.Pipe()

	c := newClient(clientIn, clientOut, func() error {
		_ = serverW.Close()
		return nil
	})
	t.Cleanup(func() { _ = c.Close() })

	go func() {
		defer serverW.Close()
		send := func(line string) {
			_, _ = io.WriteString(serverW, line+"\n")
		}
		scanner := bufio.NewScanner(serverR)
		for scanner.Scan() {
			var req rpcRequest
			if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
				return
			}
			handle(req, send)
		}
	}()
	return c
}

func TestClientRoundTrips(t *testing.T) {
	var gotInitParams, gotCallParams json.RawMessage
	initialized := make(chan struct{}, 1)

	c := newTestClient(t, func(req rpcRequest, send func(string)) {
		switch req.Method {
		case "initialize":
			gotInitParams = req.Params
			send(`{"jsonrpc":"2.0","id":` + itoa(*req.ID) + `,"result":{"protocolVersion":"2024-11-05"}}`)
		case "notifications/initialized":
			initialized <- struct{}{}
		case "tools/list":
			send(`{"jsonrpc":"2.0","id":` + itoa(*req.ID) + `,"result":{"tools":[` +
				`{"name":"search","description":"find things","inputSchema":{"type":"object"}},` +
				`{"name":"fetch"}]}}`)
		case "tools/call":
			gotCallParams = req.Params
			// Interleaved notification must not be mistaken for the reply.
			send(`{"jsonrpc":"2.0","method":"notifications/message","params":{"level":"info"}}`)
			send(`{"jsonrpc":"2.0","id":` + itoa(*req.ID) + `,"result":{"content":[{"type":"text","text":"hello"}]}}`)
		}
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := c.Initialize(ctx); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	select {
	case <-initialized:
	case <-time.After(2 * time.Second):
		t.Fatal("server never received notifications/initialized")
	}

	var initParams struct {
		ProtocolVersion string `json:"protocolVersion"`
		ClientInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"clientInfo"`
	}
	if err := json.Unmarshal(gotInitParams, &initParams); err != nil {
		t.Fatalf("initialize params: %v", err)
	}
	if initParams.ProtocolVersion != "2024-11-05" {
		t.Errorf("protocolVersion = %q", initParams.ProtocolVersion)
	}
	if initParams.ClientInfo.Name != "notion2api" || initParams.ClientInfo.Version != "0.1.0" {
		t.Errorf("clientInfo = %+v", initParams.ClientInfo)
	}

	tools, err := c.RefreshTools(ctx)
	if err != nil {
		t.Fatalf("RefreshTools: %v", err)
	}
	if len(tools) != 2 || tools[0].Name != "search" || tools[1].Name != "fetch" {
		t.Fatalf("tools = %+v", tools)
	}
	if tools[0].Description != "find things" || tools[0].InputSchema["type"] != "object" {
		t.Errorf("tool schema not decoded: %+v", tools[0])
	}
	if got := c.CachedTools(); len(got) != 2 {
		t.Errorf("CachedTools len = %d", len(got))
	}

	res, err := c.CallTool(ctx, "search", map[string]any{"q": "notion"})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if res.IsError {
		t.Error("IsError = true")
	}
	if res.Text() != "hello" {
		t.Errorf("Text() = %q", res.Text())
	}
	if !strings.Contains(string(res.ContentJSON()), `"text":"hello"`) {
		t.Errorf("ContentJSON = %s", res.ContentJSON())
	}

	var callParams struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if err := json.Unmarshal(gotCallParams, &callParams); err != nil {
		t.Fatalf("call params: %v", err)
	}
	if callParams.Name != "search" || callParams.Arguments["q"] != "notion" {
		t.Errorf("call params = %+v", callParams)
	}

	if !c.Alive() {
		t.Error("Alive() = false")
	}
	if err := c.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
	if c.Alive() {
		t.Error("Alive() = true after Close")
	}
}

func TestRequestFailsOnEOF(t *testing.T) {
	c := newTestClient(t, func(req rpcRequest, send func(string)) {
		// Never reply; the deferred serverW.Close() in the fake server ends the
		// read loop once the scanner goroutine returns.
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	type result struct {
		err error
	}
	done := make(chan result, 1)
	go func() {
		_, err := c.ListTools(ctx)
		done <- result{err}
	}()

	// Kill the server side so the client's read loop sees EOF mid-request.
	time.AfterFunc(50*time.Millisecond, func() { _ = c.Close() })

	select {
	case r := <-done:
		if r.err == nil {
			t.Fatal("expected error after EOF, got nil")
		}
		if ctx.Err() != nil {
			t.Fatalf("request hit the context deadline instead of failing fast: %v", r.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("request hung after EOF")
	}
}

func TestToolCache(t *testing.T) {
	var cache ToolCache

	if got := cache.List(); len(got) != 0 {
		t.Fatalf("empty cache List() = %v", got)
	}
	if _, ok := cache.Find("nope"); ok {
		t.Error("Find on empty cache returned ok")
	}

	original := []Tool{{Name: "a"}, {Name: "b", Description: "bee"}}
	cache.Replace(original)

	original[0].Name = "mutated"
	if tool, ok := cache.Find("a"); !ok || tool.Name != "a" {
		t.Errorf("Replace did not copy input: %+v %v", tool, ok)
	}

	tool, ok := cache.Find("b")
	if !ok || tool.Description != "bee" {
		t.Errorf("Find(b) = %+v %v", tool, ok)
	}
	if _, ok := cache.Find("zzz"); ok {
		t.Error("Find(zzz) returned ok")
	}

	listed := cache.List()
	if len(listed) != 2 {
		t.Fatalf("List() len = %d", len(listed))
	}
	listed[0] = Tool{Name: "clobbered"}
	if again := cache.List(); again[0].Name != "a" {
		t.Errorf("List() did not return a copy: %+v", again)
	}

	cache.Replace(nil)
	if got := cache.List(); len(got) != 0 {
		t.Errorf("List() after Replace(nil) = %v", got)
	}
}

func TestCallResultTextSkipsNonText(t *testing.T) {
	res := CallResult{Content: []map[string]any{
		{"type": "text", "text": "first"},
		{"type": "image", "data": "base64=="},
		{"type": "text", "text": ""},
		{"type": "resource", "text": "ignored"},
		{"type": "text", "text": "second"},
	}}
	if got := res.Text(); got != "first\nsecond" {
		t.Errorf("Text() = %q", got)
	}
	if got := (CallResult{}).Text(); got != "" {
		t.Errorf("empty Text() = %q", got)
	}
}

func TestWithDefaultTimeout(t *testing.T) {
	ctx, cancel := WithDefaultTimeout(context.Background())
	defer cancel()
	deadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("no deadline set")
	}
	if d := time.Until(deadline); d <= 29*time.Second || d > 30*time.Second {
		t.Errorf("deadline in %v, want ~30s", d)
	}
}

func itoa(id int64) string {
	b, _ := json.Marshal(id)
	return string(b)
}
