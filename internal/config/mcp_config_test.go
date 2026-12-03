package config

import (
	"encoding/json"
	"testing"
)

func TestMCPServersLoadFromJSON(t *testing.T) {
	raw := `{
  "config_version": 3,
  "mcp_servers": [
    {"name": "fs", "command": "npx", "args": ["-y", "@modelcontextprotocol/server-filesystem", "."], "env": ["TOKEN=abc"]}
  ],
  "mcp_allowlist": ["fs"]
}`
	var cfg Config
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(cfg.MCPServers) != 1 || cfg.MCPServers[0].Name != "fs" {
		t.Fatalf("servers = %+v", cfg.MCPServers)
	}
	if len(cfg.MCPAllowlist) != 1 || cfg.MCPAllowlist[0] != "fs" {
		t.Fatalf("allowlist = %+v", cfg.MCPAllowlist)
	}
	if err := cfg.MCPServers[0].Validate(); err != nil {
		t.Fatalf("valid server rejected: %v", err)
	}
	if cfg.MCPServers[0].Env[0] != "TOKEN=abc" {
		t.Fatalf("env must pass through: %+v", cfg.MCPServers[0].Env)
	}
}

func TestMCPServersDefaultOff(t *testing.T) {
	cfg := Default()
	if len(cfg.MCPServers) != 0 || len(cfg.MCPAllowlist) != 0 {
		t.Fatalf("MCP must be off by default: %+v %+v", cfg.MCPServers, cfg.MCPAllowlist)
	}
}
