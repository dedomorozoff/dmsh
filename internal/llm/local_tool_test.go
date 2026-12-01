package llm

import (
	"strings"
	"testing"
)

func TestParseLocalToolOutputReadsToolCall(t *testing.T) {
	raw := `{"tool_call":{"name":"run_command","arguments":{"command":"echo hi"}}}`
	calls, err := parseLocalToolOutput(raw)
	if err != nil {
		t.Fatalf("parseLocalToolOutput: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(calls))
	}
	if calls[0].Name != "run_command" || calls[0].Type != "function" || calls[0].ID == "" {
		t.Fatalf("call = %+v", calls[0])
	}
	if calls[0].Arguments != `{"command":"echo hi"}` {
		t.Fatalf("arguments = %q", calls[0].Arguments)
	}
}

func TestParseLocalToolOutputLeavesPlainAnswerAlone(t *testing.T) {
	raw := "```json\n" + `{"intent":"explain","explanation":"ok"}` + "\n```"
	calls, err := parseLocalToolOutput(raw)
	if err != nil {
		t.Fatalf("plain answer must not be an error: %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("plain answer produced tool calls: %+v", calls)
	}
}

func TestParseLocalToolOutputRejectsGarbage(t *testing.T) {
	if _, err := parseLocalToolOutput("not json at all"); err == nil {
		t.Fatal("garbage output must be reported")
	}
}

func TestLocalToolInstructionsListNames(t *testing.T) {
	specs := []ToolSpec{{Name: "run_command"}, {Name: "read_file"}}
	got := localToolInstructions(specs)
	for _, want := range []string{"run_command", "read_file", "tool_call"} {
		if !strings.Contains(got, want) {
			t.Fatalf("instructions %q must mention %q", got, want)
		}
	}
}

func TestLocalChatMessagesKeepFullHistory(t *testing.T) {
	req := ChatRequest{Messages: []Message{
		{Role: RoleSystem, Content: "system rules"},
		{Role: RoleUser, Content: "list files"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{Name: "run_command", Arguments: `{"command":"ls"}`}}},
		{Role: RoleTool, Name: "run_command", Content: "a.txt"},
		{Role: RoleUser, Content: "now explain"},
	}}
	msgs := localChatMessages(req, "use tools")
	if len(msgs) != len(req.Messages) {
		t.Fatalf("messages = %d, want %d", len(msgs), len(req.Messages))
	}
	if !strings.Contains(msgs[0].Content, "system rules") || !strings.Contains(msgs[0].Content, "use tools") {
		t.Fatalf("system message lost the tool instruction: %q", msgs[0].Content)
	}
	if !strings.Contains(msgs[2].Content, "run_command") {
		t.Fatalf("assistant tool call lost: %q", msgs[2].Content)
	}
	if msgs[3].Role != string(RoleUser) || !strings.Contains(msgs[3].Content, "a.txt") {
		t.Fatalf("tool result lost: %+v", msgs[3])
	}
	if msgs[4].Content != "now explain" {
		t.Fatalf("last user message = %q", msgs[4].Content)
	}
}

func TestLocalGrammarIsJSONObjectGrammar(t *testing.T) {
	g := localJSONGrammar()
	for _, want := range []string{"root", "object", "string", "value"} {
		if !strings.Contains(g, want) {
			t.Fatalf("grammar must define %q: %s", want, g)
		}
	}
}
