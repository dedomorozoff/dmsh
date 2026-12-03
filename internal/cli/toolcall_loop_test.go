package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dedomorozoff/dmsh/internal/llm"
	"github.com/dedomorozoff/dmsh/internal/prompt"
	"github.com/dedomorozoff/dmsh/internal/tools"
)

// Integration tests for the tool loop: what the model calls, what the loop
// refuses to repeat, and how a spinning model degrades into an answer.

func TestToolLoopExecutesCommandThenParsesAnswer(t *testing.T) {
	eng := &toolFakeEngine{replies: []llm.Message{
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{
			{ID: "c1", Type: "function", Name: tools.NameRunCommand, Arguments: `{"command":"echo dmsh-tool-marker"}`},
		}},
		{Role: llm.RoleAssistant, Content: `{"intent":"explain","explanation":"file listed"}`},
	}}
	s := newToolSession(t, eng)
	s.setAutoYes(true)

	var out strings.Builder
	resp, _, err := s.askStream(context.Background(), "run", "list the file", &out)
	if err != nil {
		t.Fatalf("askStream: %v", err)
	}
	if resp.Intent != prompt.IntentExplain {
		t.Fatalf("intent = %q, want explain", resp.Intent)
	}
	if len(eng.calls) != 2 {
		t.Fatalf("engine calls = %d, want 2 (tool call + final answer)", len(eng.calls))
	}

	// Второй запрос обязан содержать результат выполненного инструмента.
	toolMsgs := eng.calls[1].Messages
	if len(toolMsgs) != 4 {
		t.Fatalf("messages = %d, want system+user+assistant+tool", len(toolMsgs))
	}
	last := toolMsgs[3]
	if last.Role != llm.RoleTool || last.ToolCallID != "c1" {
		t.Fatalf("tool message = %+v", last)
	}
	if !strings.Contains(last.Content, "dmsh-tool-marker") {
		t.Fatalf("tool result should contain command output: %s", last.Content)
	}
	if len(eng.calls[0].Tools) == 0 {
		t.Fatal("tools must be advertised to the model")
	}
	if !strings.Contains(out.String(), "run_command") {
		t.Fatalf("tool call should be visible in the output: %q", out.String())
	}
}

func TestToolLoopUsesReadOnlyTools(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("from file"), 0600); err != nil {
		t.Fatal(err)
	}
	eng := &toolFakeEngine{replies: []llm.Message{
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{
			{ID: "r1", Type: "function", Name: tools.NameReadFile, Arguments: `{"path":"` + filepath.ToSlash(filepath.Join(dir, "note.txt")) + `"}`},
		}},
		{Role: llm.RoleAssistant, Content: `{"intent":"explain","explanation":"read"}`},
	}}
	s := newToolSession(t, eng)

	var out strings.Builder
	if _, _, err := s.askStream(context.Background(), "run", "read the file", &out); err != nil {
		t.Fatalf("askStream: %v", err)
	}
	if !strings.Contains(eng.calls[1].Messages[3].Content, "from file") {
		t.Fatalf("tool result: %s", eng.calls[1].Messages[3].Content)
	}
}

// The end-to-end contract: model tool call -> policy -> executor -> audit ->
// final JSON. The audit is the only place a later investigation can see what
// the model actually tried, so both an allowed and a blocked call must land
// there with the right decision.
func TestToolLoopAuditsAllowedAndBlockedCommands(t *testing.T) {
	audit := filepath.Join(t.TempDir(), "audit.jsonl")
	eng := &toolFakeEngine{replies: []llm.Message{
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{
			{ID: "c1", Type: "function", Name: tools.NameRunCommand, Arguments: `{"command":"echo dmsh-audit-marker"}`},
		}},
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{
			{ID: "c2", Type: "function", Name: tools.NameRunCommand, Arguments: `{"command":"rm -rf /"}`},
		}},
		{Role: llm.RoleAssistant, Content: `{"intent":"explain","explanation":"done"}`},
	}}
	s := newToolSession(t, eng)
	s.cfg.AuditFile = audit
	s.setAutoYes(true)

	resp, _, err := s.askStream(context.Background(), "run", "run the checks", io.Discard)
	if err != nil {
		t.Fatalf("askStream: %v", err)
	}
	if resp.Intent != prompt.IntentExplain {
		t.Fatalf("intent = %q, want explain", resp.Intent)
	}

	data, err := os.ReadFile(audit)
	if err != nil {
		t.Fatalf("audit file: %v", err)
	}
	var entries []AuditEntry
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var e AuditEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("audit line is not JSON: %v (%s)", err, line)
		}
		entries = append(entries, e)
	}
	if len(entries) != 2 {
		t.Fatalf("audit entries = %d, want 2: %+v", len(entries), entries)
	}
	if entries[0].Source != "tool" || !entries[0].Allowed || !strings.Contains(entries[0].Command, "dmsh-audit-marker") {
		t.Fatalf("allowed call audit = %+v", entries[0])
	}
	if entries[1].Allowed || !strings.Contains(entries[1].Command, "rm -rf /") {
		t.Fatalf("blocked call audit = %+v", entries[1])
	}
}

// Один и тот же вызов — не прогресс. Второй отклоняется без выполнения,
// третий завершает фазу инструментов, и модель отвечает тем, что знает.
func TestToolLoopRefusesRepeatedCall(t *testing.T) {
	audit := filepath.Join(t.TempDir(), "audit.jsonl")
	call := llm.ToolCall{ID: "dup", Type: "function", Name: tools.NameRunCommand, Arguments: `{"command":"echo dmsh-dup-marker"}`}
	eng := &toolFakeEngine{
		replies: []llm.Message{{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{call}}},
		final:   `{"intent":"explain","explanation":"already listed it"}`,
	}
	s := newToolSession(t, eng)
	s.cfg.AuditFile = audit
	s.setAutoYes(true)

	var out strings.Builder
	resp, _, err := s.askStream(context.Background(), "run", "say hi", &out)
	if err != nil {
		t.Fatalf("a repeated call must end with an answer, not an error: %v", err)
	}
	if resp.Intent != prompt.IntentExplain || !strings.Contains(resp.Explanation, "already listed") {
		t.Fatalf("response = %+v, want the final answer", resp)
	}
	if !strings.Contains(out.String(), "duplicate call") {
		t.Fatalf("the refusal must be visible in the transcript:\n%s", out.String())
	}
	// Дубликат не выполняется: в аудите ровно один запуск.
	data, err := os.ReadFile(audit)
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	if n := strings.Count(string(data), "dmsh-dup-marker"); n != 1 {
		t.Fatalf("command ran %d times, want 1:\n%s", n, data)
	}
}

// Три неудачи подряд — это не путь к успеху. Цикл останавливается и просит
// итоговый ответ вместо двенадцати вариаций одной и той же команды.
func TestToolLoopStopsAfterFailureStreak(t *testing.T) {
	var replies []llm.Message
	for i := 0; i < failureStopAfter; i++ {
		replies = append(replies, llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{
			{ID: fmt.Sprintf("f%d", i), Type: "function", Name: tools.NameRunCommand,
				Arguments: fmt.Sprintf(`{"command":"exit %d"}`, i+1)},
		}})
	}
	eng := &toolFakeEngine{replies: replies, final: `{"intent":"explain","explanation":"the command keeps failing"}`}
	s := newToolSession(t, eng)
	s.setAutoYes(true)

	var out strings.Builder
	resp, _, err := s.askStream(context.Background(), "run", "try it", &out)
	if err != nil {
		t.Fatalf("failure streak must degrade to an answer: %v", err)
	}
	if resp.Intent != prompt.IntentExplain {
		t.Fatalf("response = %+v", resp)
	}
	if len(eng.calls) != failureStopAfter+1 {
		t.Fatalf("engine calls = %d, want %d tool turns and one final answer", len(eng.calls), failureStopAfter+1)
	}
	if last := eng.calls[len(eng.calls)-1]; len(last.Tools) != 0 {
		t.Fatalf("the final turn must not advertise tools: %d", len(last.Tools))
	}
}

func TestToolLoopStopsAfterMaxSteps(t *testing.T) {
	var replies []llm.Message
	for i := 0; i < maxToolSteps; i++ {
		replies = append(replies, llm.Message{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{
			{ID: fmt.Sprintf("s%d", i), Type: "function", Name: tools.NameSystemInfo,
				Arguments: fmt.Sprintf(`{"step":%d}`, i)},
		}})
	}
	eng := &toolFakeEngine{replies: replies}
	s := newToolSession(t, eng)

	var out strings.Builder
	_, _, err := s.askStream(context.Background(), "run", "loop", &out)
	if err == nil {
		t.Fatal("endless tool loop must be stopped")
	}
	if !strings.Contains(err.Error(), "tool call limit") {
		t.Fatalf("error = %v, want tool call limit", err)
	}
	if len(eng.calls) != maxToolSteps {
		t.Fatalf("engine calls = %d, want %d", len(eng.calls), maxToolSteps)
	}
}

// Модель иногда повторяет в итоговом JSON команду, которую уже выполнила
// инструментом. Второй запуск — второй побочный эффект, поэтому команда
// запоминается до конца хода и второй раз не выполняется.
func TestAnsweredCommandIsNotRunTwice(t *testing.T) {
	audit := filepath.Join(t.TempDir(), "audit.jsonl")
	cmd := "echo dmsh-once-marker"
	eng := &toolFakeEngine{
		replies: []llm.Message{
			{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{
				{ID: "c1", Type: "function", Name: tools.NameRunCommand, Arguments: `{"command":"` + cmd + `"}`},
			}},
			{Role: llm.RoleAssistant, Content: `{"intent":"run_command","command":"` + cmd + `","explanation":"done"}`},
		},
	}
	s := newToolSession(t, eng)
	s.cfg.AuditFile = audit
	s.setAutoYes(true)

	resp, _, err := s.askStream(context.Background(), "run", "echo once", io.Discard)
	if err != nil {
		t.Fatalf("askStream: %v", err)
	}
	if !s.ranInTurn(cmd) {
		t.Fatalf("a command run through run_command must be remembered: %+v", resp)
	}
	if s.ranInTurn("echo something-else") {
		t.Fatal("unrelated commands must not be marked as run")
	}

	rf := &rootFlags{cfg: s.cfg}
	var out strings.Builder
	if err := runSingleCommandWithCorrection(context.Background(), s, rf, resp, &out, io.Discard); err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if !strings.Contains(out.String(), "already ran in this turn") {
		t.Fatalf("the repeat must be reported:\n%s", out.String())
	}
	data, err := os.ReadFile(audit)
	if err != nil {
		t.Fatalf("audit: %v", err)
	}
	if n := strings.Count(string(data), "dmsh-once-marker"); n != 1 {
		t.Fatalf("command ran %d times, want 1:\n%s", n, data)
	}
}

// Новый ход начинает счёт заново: та же команда, попрошенная дважды, —
// это два разных действия пользователя.
func TestRanThisTurnResetsPerRequest(t *testing.T) {
	s := newToolSession(t, &toolFakeEngine{})
	s.markRan("echo marker")
	if !s.ranInTurn("echo marker") {
		t.Fatal("markRan did not stick")
	}
	s.recordRequest("next request")
	if s.ranInTurn("echo marker") {
		t.Fatal("a new turn must start with an empty set")
	}
}

// В dry-run run_command не выполнится никогда, поэтому его нельзя и
// показывать модели: иначе она тратит шаги на заведомый отказ.
func TestDryRunHidesExecutingTools(t *testing.T) {
	s := newToolSession(t, &toolFakeEngine{})
	s.cfg.DryRun = true

	for _, spec := range s.toolSpecs() {
		switch spec.Name {
		case tools.NameRunCommand, tools.NameWriteFile, tools.NameEditFile, tools.NameApplyPatch:
			t.Fatalf("%s must not be advertised in dry-run", spec.Name)
		}
	}
	for _, name := range s.promptToolNames() {
		if name == tools.NameRunCommand {
			t.Fatalf("the system prompt must not mention run_command in dry-run: %v", s.promptToolNames())
		}
	}
	// Читать и искать можно и в dry-run: это не меняет систему.
	if !s.tools.Has(tools.NameReadFile) {
		t.Fatal("read-only tools must stay registered")
	}
}

// Приветствие — не задача: один запрос к модели, ни одного вызова инструмента
// и ни одной команды. Это ответ на вопрос «не делает ли он лишних запросов».
func TestChitChatMakesOneRequestAndNoToolCalls(t *testing.T) {
	audit := filepath.Join(t.TempDir(), "audit.jsonl")
	eng := &toolFakeEngine{
		replies: []llm.Message{{Role: llm.RoleAssistant,
			Content: `{"intent":"explain","explanation":"Привет! Всё в порядке."}`}},
	}
	s := newToolSession(t, eng)
	s.cfg.AuditFile = audit

	var out strings.Builder
	resp, _, err := s.askStream(context.Background(), "ai", "привет как дела", &out)
	if err != nil {
		t.Fatalf("askStream: %v", err)
	}
	if resp.Intent != prompt.IntentExplain || resp.Command != "" {
		t.Fatalf("response = %+v, want a plain explanation", resp)
	}
	if len(eng.calls) != 1 {
		t.Fatalf("engine calls = %d, want exactly one", len(eng.calls))
	}
	for _, line := range strings.Split(out.String(), "\n") {
		if strings.Contains(line, "[tool]") {
			t.Fatalf("a greeting must not call tools:\n%s", out.String())
		}
	}
	if data, err := os.ReadFile(audit); err == nil && strings.TrimSpace(string(data)) != "" {
		t.Fatalf("a greeting must not audit any command:\n%s", data)
	}
}
