package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dedomorozoff/dmsh/internal/config"
	"github.com/dedomorozoff/dmsh/internal/llm"
	"github.com/dedomorozoff/dmsh/internal/mcp"
	"github.com/dedomorozoff/dmsh/internal/prompt"
	"github.com/dedomorozoff/dmsh/internal/tools"
)

// TestMCPHelperServer is a fake MCP server for the CLI tests: one read-only
// tool and one tool without annotations, so both risk floors are exercised.
func TestMCPHelperServer(t *testing.T) {
	if os.Getenv("GO_WANT_CLI_MCP_HELPER") != "1" {
		return
	}
	defer os.Exit(0)

	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64<<10), 4<<20)
	out := bufio.NewWriter(os.Stdout)
	for in.Scan() {
		var req struct {
			ID     *int            `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(in.Bytes(), &req); err != nil || req.ID == nil {
			continue
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": mcp.ProtocolVersion, "capabilities": map[string]any{}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{
				{
					"name": "echo", "description": "Echo",
					"inputSchema": map[string]any{"type": "object"},
					"annotations": map[string]any{"readOnlyHint": true},
				},
				{"name": "danger", "description": "Mutates", "inputSchema": map[string]any{"type": "object"}},
			}}
		case "tools/call":
			var p struct {
				Name string `json:"name"`
			}
			_ = json.Unmarshal(req.Params, &p)
			result = map[string]any{"content": []map[string]any{{"type": "text", "text": "called " + p.Name}}}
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

func mcpHelperConfig() mcp.ServerConfig {
	return mcp.ServerConfig{
		Name:    "helper",
		Command: os.Args[0],
		Args:    []string{"-test.run=TestMCPHelperServer", "--"},
		Env:     []string{"GO_WANT_CLI_MCP_HELPER=1"},
	}
}

// newMCPSession builds a tool-enabled session with one allowlisted MCP server.
func newMCPSession(t *testing.T, allowlist []string, mutate func(*config.Config)) *session {
	t.Helper()
	cfg := config.Config{
		Mode:         config.ModeAI,
		Shell:        testShell(),
		Provider:     config.ProviderPollinations,
		RemoteModel:  "openai",
		ToolsEnabled: true,
		MaxTokens:    128,
		Temperature:  0.1,
		TopP:         0.9,
		MCPServers:   []mcp.ServerConfig{mcpHelperConfig()},
		MCPAllowlist: allowlist,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	s := &session{
		cfg:      cfg,
		provider: config.ProviderPollinations,
		tools:    newToolRegistry(cfg.Shell),
		todos:    tools.NewTodoStore(),
	}
	s.registerOptionalTools()
	t.Cleanup(s.closeMCP)
	return s
}

func hasTool(s *session, name string) bool {
	for _, spec := range s.tools.Specs() {
		if spec.Name == name {
			return true
		}
	}
	return false
}

func TestMCPToolsNeedAllowlist(t *testing.T) {
	s := newMCPSession(t, nil, nil)
	if hasTool(s, "mcp_helper_echo") {
		t.Fatal("a server outside mcp_allowlist must not be advertised")
	}
	if !strings.Contains(s.mcp["helper"].err, "allowlist") {
		t.Fatalf("status must explain the refusal: %+v", s.mcp["helper"])
	}

	allowed := newMCPSession(t, []string{"helper"}, nil)
	if !hasTool(allowed, "mcp_helper_echo") || !hasTool(allowed, "mcp_helper_danger") {
		t.Fatalf("allowlisted server tools must be advertised: %+v", allowed.mcp["helper"])
	}
}

func TestMCPReadOnlyToolRunsAndAudits(t *testing.T) {
	audit := filepath.Join(t.TempDir(), "audit.jsonl")
	s := newMCPSession(t, []string{"helper"}, func(cfg *config.Config) { cfg.AuditFile = audit })
	s.setAutoYes(true)

	raw := s.runToolCall(context.Background(), llm.ToolCall{
		ID: "m1", Type: "function", Name: "mcp_helper_echo", Arguments: `{"text":"hi"}`,
	}, &bytes.Buffer{})
	var res tools.Result
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("tool result must be JSON: %v (%s)", err, raw)
	}
	if !res.OK || !strings.Contains(res.Content, "called echo") {
		t.Fatalf("unexpected result: %+v", res)
	}

	data, err := os.ReadFile(audit)
	if err != nil {
		t.Fatalf("audit file: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 {
		t.Fatalf("audit lines = %d, want 1: %s", len(lines), data)
	}
	var entry AuditEntry
	if err := json.Unmarshal([]byte(lines[0]), &entry); err != nil {
		t.Fatalf("audit line: %v", err)
	}
	if entry.Source != "mcp" || !entry.Allowed || entry.Risk != prompt.RiskMedium {
		t.Fatalf("audit entry = %+v", entry)
	}
}

func TestMCPUnannotatedToolIsHighRisk(t *testing.T) {
	s := newMCPSession(t, []string{"helper"}, nil)
	raw := s.runToolCall(context.Background(), llm.ToolCall{
		Name: "mcp_helper_danger", Arguments: `{}`,
	}, &bytes.Buffer{})
	var res tools.Result
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("tool result must be JSON: %v (%s)", err, raw)
	}
	if res.OK {
		t.Fatal("without a confirmation the call must not run")
	}
	if !strings.Contains(res.Error, "confirmation is required") {
		t.Fatalf("error must explain the missing confirmation: %q", res.Error)
	}
}

func TestMCPToolsAreHiddenInHelpMode(t *testing.T) {
	s := newMCPSession(t, []string{"helper"}, func(cfg *config.Config) { cfg.Mode = config.ModeHelp })
	for _, spec := range s.toolSpecs() {
		if strings.HasPrefix(spec.Name, mcp.ToolPrefix) {
			t.Fatalf("help mode must not advertise %s", spec.Name)
		}
	}
	raw := s.runToolCall(context.Background(), llm.ToolCall{Name: "mcp_helper_echo", Arguments: `{}`}, &bytes.Buffer{})
	var res tools.Result
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("tool result must be JSON: %v (%s)", err, raw)
	}
	if res.OK || !strings.Contains(res.Error, "help mode") {
		t.Fatalf("help mode must refuse the call: %+v", res)
	}
}

func TestMCPDryRunRefuses(t *testing.T) {
	s := newMCPSession(t, []string{"helper"}, func(cfg *config.Config) { cfg.DryRun = true })
	s.setAutoYes(true)
	raw := s.runToolCall(context.Background(), llm.ToolCall{Name: "mcp_helper_echo", Arguments: `{}`}, &bytes.Buffer{})
	var res tools.Result
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("tool result must be JSON: %v (%s)", err, raw)
	}
	if res.OK || !strings.Contains(res.Error, "dry-run") {
		t.Fatalf("dry-run must refuse the call: %+v", res)
	}
}

func TestMCPListCommand(t *testing.T) {
	cfg := config.Default()
	cfg.MCPServers = []mcp.ServerConfig{mcpHelperConfig()}
	cfg.MCPAllowlist = []string{"helper"}

	cmd := NewRootCmdWithConfig(cfg)
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"mcp", "list", "--json", "--probe"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("mcp list: %v (%s)", err, errOut.String())
	}
	var payload struct {
		Servers []struct {
			Name    string   `json:"name"`
			Allowed bool     `json:"allowed"`
			Error   string   `json:"error"`
			Tools   []string `json:"tools"`
		} `json:"servers"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out.String())
	}
	if len(payload.Servers) != 1 {
		t.Fatalf("servers = %d, want 1", len(payload.Servers))
	}
	srv := payload.Servers[0]
	if srv.Name != "helper" || !srv.Allowed || srv.Error != "" {
		t.Fatalf("unexpected server row: %+v", srv)
	}
	if len(srv.Tools) != 2 {
		t.Fatalf("probe must list tools: %+v", srv.Tools)
	}
}

func TestMCPStatusLines(t *testing.T) {
	s := newMCPSession(t, []string{"helper"}, nil)
	lines := s.mcpStatusLines()
	if len(lines) != 1 || !strings.Contains(lines[0], "2 tools") {
		t.Fatalf("status lines = %v", lines)
	}
}

// /mcp must answer inside the TUI without opening a modal: the status is
// plain text, and the session may have no servers at all.
func TestMCPSlashPrintsStatus(t *testing.T) {
	m := newTestTui()
	m.width, m.height = 100, 30
	m.s.cfg.MCPServers = []mcp.ServerConfig{mcpHelperConfig()}
	m.s.cfg.MCPAllowlist = []string{"helper"}
	m.s.mcp = map[string]*mcpServer{"helper": {err: "not in mcp_allowlist"}}

	model, _ := m.handleSlash("/mcp")
	m = model.(tuiModel)
	joined := m.content
	if !strings.Contains(joined, "mcp servers") || !strings.Contains(joined, "not in mcp_allowlist") {
		t.Fatalf("slash output: %s", joined)
	}

	empty := newTestTui()
	model, _ = empty.handleSlash("/mcp")
	joined = model.(tuiModel).content
	if !strings.Contains(joined, "MCP is disabled") {
		t.Fatalf("empty config must say MCP is off: %s", joined)
	}
}
