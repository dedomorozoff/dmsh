package mcp

import "strings"

// ToolPrefix marks every tool that comes from an MCP server, so it can never
// collide with a builtin name and stays recognizable in the audit log.
const ToolPrefix = "mcp_"

// maxToolName matches the OpenAI function-name limit shared by the remote
// providers.
const maxToolName = 64

// ToolName builds the dmsh tool name for a server tool: mcp_<server>_<tool>,
// with characters outside [A-Za-z0-9_-] folded to '_'.
func ToolName(server, tool string) string {
	name := ToolPrefix + sanitize(server) + "_" + sanitize(tool)
	if len(name) > maxToolName {
		name = name[:maxToolName]
	}
	return strings.TrimRight(name, "_")
}

func sanitize(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_")
}
