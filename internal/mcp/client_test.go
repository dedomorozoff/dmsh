package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

// TestHelperServer is a fake MCP server: it speaks the same newline-delimited
// JSON-RPC as a real one, so the client is tested without network or npm.
func TestHelperServer(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_HELPER") != "1" {
		return
	}
	defer os.Exit(0)

	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64<<10), maxLineBytes)
	out := bufio.NewWriter(os.Stdout)
	for in.Scan() {
		var req struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(in.Bytes(), &req); err != nil {
			continue
		}
		if req.ID == nil {
			continue // notification
		}
		// Каждая известная ветка ниже заполняет result; неизвестные уходят в
		// error и continue, так что начальное значение не нужно.
		var result map[string]any
		switch req.Method {
		case "initialize":
			result = map[string]any{
				"protocolVersion": ProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "helper", "version": "1"},
			}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{
				{
					"name":        "echo",
					"description": "Echo the text back",
					"inputSchema": map[string]any{"type": "object"},
					"annotations": map[string]any{"readOnlyHint": true},
				},
				{
					"name":        "write.note",
					"description": "Write a note",
					"inputSchema": map[string]any{"type": "object"},
				},
				{
					"name":        "boom",
					"description": "Fails on purpose",
					"inputSchema": map[string]any{"type": "object"},
				},
			}}
		case "tools/call":
			var p struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &p)
			switch p.Name {
			case "echo":
				result = map[string]any{"content": []map[string]any{{"type": "text", "text": "echo:" + string(p.Arguments)}}}
			case "boom":
				result = map[string]any{"isError": true, "content": []map[string]any{{"type": "text", "text": "tool failed"}}}
			default:
				_ = json.NewEncoder(out).Encode(map[string]any{
					"jsonrpc": "2.0", "id": *req.ID,
					"error": map[string]any{"code": -32601, "message": "unknown tool"},
				})
				_ = out.Flush()
				continue
			}
		default:
			_ = json.NewEncoder(out).Encode(map[string]any{
				"jsonrpc": "2.0", "id": *req.ID,
				"error": map[string]any{"code": -32601, "message": "unknown method"},
			})
			_ = out.Flush()
			continue
		}
		_ = json.NewEncoder(out).Encode(map[string]any{"jsonrpc": "2.0", "id": *req.ID, "result": result})
		_ = out.Flush()
	}
}

func helperConfig(t *testing.T) ServerConfig {
	t.Helper()
	return ServerConfig{
		Name:    "helper",
		Command: os.Args[0],
		Args:    []string{"-test.run=TestHelperServer", "--"},
		Env:     []string{"GO_WANT_MCP_HELPER=1"},
	}
}

func startHelper(t *testing.T) *Client {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := Start(ctx, helperConfig(t), nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestClientListsToolsWithAnnotations(t *testing.T) {
	c := startHelper(t)
	tools, err := c.Tools(context.Background())
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if len(tools) != 3 {
		t.Fatalf("tools = %d, want 3: %+v", len(tools), tools)
	}
	if !tools[0].ReadOnly {
		t.Fatalf("echo must be read-only: %+v", tools[0])
	}
	if tools[1].ReadOnly {
		t.Fatalf("write.note must not be read-only: %+v", tools[1])
	}
}

func TestClientCallsTool(t *testing.T) {
	c := startHelper(t)
	text, isErr, err := c.Call(context.Background(), "echo", json.RawMessage(`{"text":"hi"}`))
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if isErr || !strings.Contains(text, "hi") {
		t.Fatalf("call result = %q isErr=%v", text, isErr)
	}

	text, isErr, err = c.Call(context.Background(), "boom", nil)
	if err != nil {
		t.Fatalf("Call boom: %v", err)
	}
	if !isErr || !strings.Contains(text, "tool failed") {
		t.Fatalf("tool-level error must surface: %q isErr=%v", text, isErr)
	}

	if _, _, err := c.Call(context.Background(), "missing", nil); err == nil {
		t.Fatal("an unknown tool must return a JSON-RPC error")
	}
}

func TestClientCloseIsIdempotent(t *testing.T) {
	ctx := context.Background()
	c, err := Start(ctx, helperConfig(t), nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestServerConfigValidation(t *testing.T) {
	bad := []ServerConfig{
		{Name: "", Command: "x"},
		{Name: "Bad Name", Command: "x"},
		{Name: "ok", Command: ""},
		{Name: "ok", Command: "x", Env: []string{"NO_EQUALS"}},
	}
	for _, cfg := range bad {
		if err := cfg.Validate(); err == nil {
			t.Fatalf("config %+v must be rejected", cfg)
		}
	}
	if err := (ServerConfig{Name: "fs", Command: "npx"}).Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestToolNameSanitizes(t *testing.T) {
	if got := ToolName("fs", "read.file"); got != "mcp_fs_read_file" {
		t.Fatalf("ToolName = %q", got)
	}
	if got := ToolName("my server", "x"); got != "mcp_my_server_x" {
		t.Fatalf("ToolName = %q", got)
	}
	long := ToolName("srv", strings.Repeat("t", 100))
	if len(long) > maxToolName {
		t.Fatalf("tool name %q is longer than %d", long, maxToolName)
	}
}
