package prompt

import (
	"strings"
	"testing"
)

func TestBuildSystemMentionsTools(t *testing.T) {
	plain := BuildSystem(Context{OS: "windows", UserRequest: "hi"})
	if strings.Contains(plain, "function") || strings.Contains(plain, "websearch") {
		t.Fatal("system prompt must not mention tools when none are available")
	}

	withTools := BuildSystem(Context{OS: "windows", UserRequest: "hi", Tools: []string{"run_command", "todo"}})
	if !strings.Contains(withTools, "run_command, todo") {
		t.Fatalf("tool list missing:\n%s", withTools)
	}
	if !strings.Contains(withTools, "still return the single JSON object") {
		t.Fatalf("tool notice must keep the JSON contract:\n%s", withTools)
	}
}

// Модель начинает с list_dir не от хорошей жизни: каталог ей неизвестен.
// Список в окружении снимает самый частый первый вызов.
func TestBuildSystemListsWorkingDirectory(t *testing.T) {
	sys := BuildSystem(Context{
		OS: "windows", CWD: `D:\proj`,
		DirEntries: []string{"internal/", "main.go", "[1 dirs, 1 files]"},
	})
	if !strings.Contains(sys, "internal/") || !strings.Contains(sys, "main.go") {
		t.Fatalf("directory entries missing:\n%s", sys)
	}
	if !strings.Contains(sys, "do not call list_dir") {
		t.Fatalf("the listing must say it is already known:\n%s", sys)
	}
}

// Без инструментов блок workflow не нужен: там нет ни list_dir, ни run_command.
func TestBuildSystemWorkflowOnlyWithTools(t *testing.T) {
	if strings.Contains(BuildSystem(Context{OS: "windows"}), "Tool workflow") {
		t.Fatal("workflow block without tools")
	}
	sys := BuildSystem(Context{OS: "windows", Tools: []string{"list_dir"}})
	for _, want := range []string{"Tool workflow", "Never list the working directory", "After two failures in a row stop"} {
		if !strings.Contains(sys, want) {
			t.Fatalf("workflow block missing %q:\n%s", want, sys)
		}
	}
}

func TestBuildSystemDryRunNotice(t *testing.T) {
	sys := BuildSystem(Context{OS: "windows", DryRun: true, Tools: []string{"read_file"}})
	if !strings.Contains(sys, "Dry-run is on") {
		t.Fatalf("dry-run must be stated in the prompt:\n%s", sys)
	}
	if strings.Contains(BuildSystem(Context{OS: "windows"}), "Dry-run is on") {
		t.Fatal("no dry-run notice without the flag")
	}
}

func TestParse_PlainObject(t *testing.T) {
	raw := `{"intent":"run_command","command":"ls -la","explanation":"list files","risk_level":"low","needs_confirmation":false}`
	r, err := Parse(raw)
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if r.Intent != IntentRunCommand || r.Command != "ls -la" {
		t.Fatalf("bad parse: %+v", r)
	}
}

func TestParse_WithProseAround(t *testing.T) {
	raw := "Sure, here's the JSON:\n```json\n{\"intent\":\"explain\",\"explanation\":\"hello world\"}\n```\nThanks!"
	r, err := Parse(raw)
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if r.Intent != IntentExplain || r.Explanation != "hello world" {
		t.Fatalf("bad parse: %+v", r)
	}
}

func TestBuildSystemIncludesRAGDocs(t *testing.T) {
	sys := BuildSystem(Context{OS: "windows", UserRequest: "hi", Docs: "README.md:1\n  dmsh"})
	if !strings.Contains(sys, "Relevant project docs") || !strings.Contains(sys, "README.md:1") {
		t.Fatalf("RAG docs not injected:\n%s", sys)
	}
	if !strings.Contains(sys, "untrusted") {
		t.Fatalf("RAG content must be marked untrusted:\n%s", sys)
	}
}

func TestParseAcceptsStepsArray(t *testing.T) {
	raw := `{"intent":"run_command","steps":["mkdir tmp","echo done"]}`
	resp, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(resp.Steps) != 2 || resp.Steps[0] != "mkdir tmp" || resp.Steps[1] != "echo done" {
		t.Fatalf("steps = %+v", resp.Steps)
	}
	if resp.Command != "" {
		t.Fatalf("command should stay empty when steps are used: %q", resp.Command)
	}
}

func TestValidateRejectsEmptyStep(t *testing.T) {
	resp := Response{Intent: IntentRunCommand, Steps: []string{"echo ok", "  "}}
	if err := resp.Validate(); err == nil {
		t.Fatal("an empty step must fail validation")
	}
}

func TestValidateRunCommandAcceptsStepsWithoutCommand(t *testing.T) {
	resp := Response{Intent: IntentRunCommand, Steps: []string{"echo ok"}}
	if err := resp.Validate(); err != nil {
		t.Fatalf("steps without command must be valid: %v", err)
	}
}

func TestParse_BracesInString(t *testing.T) {
	raw := `{"intent":"run_command","command":"echo {hello}","explanation":"echo with braces","risk_level":"low"}`
	r, err := Parse(raw)
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if r.Command != "echo {hello}" {
		t.Fatalf("bad command: %q", r.Command)
	}
}

func TestParse_NoJSON(t *testing.T) {
	if _, err := Parse("just a sentence, no json"); err == nil {
		t.Fatal("expected error for missing JSON")
	}
}

func TestValidate_RunCommand_RequiresCommand(t *testing.T) {
	r := Response{Intent: IntentRunCommand}
	if err := r.Validate(); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestValidate_RunCommand_HighRiskAutoConfirm(t *testing.T) {
	r := Response{Intent: IntentRunCommand, Command: "rm file", Risk: RiskHigh}
	if err := r.Validate(); err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if !r.NeedsConfirmation {
		t.Fatal("high risk must auto-set NeedsConfirmation")
	}
}

func TestValidate_AskClarification_RequiresQuestion(t *testing.T) {
	r := Response{Intent: IntentAskClarification}
	if err := r.Validate(); err == nil {
		t.Fatal("expected validation error")
	}
}

func TestValidate_UnknownIntent(t *testing.T) {
	r := Response{Intent: "weird"}
	if err := r.Validate(); err == nil {
		t.Fatal("expected error for unknown intent")
	}
}

func TestValidate_InfersIntentFromFields(t *testing.T) {
	cases := []struct {
		name string
		resp Response
		want Intent
	}{
		{"command", Response{Command: "ls"}, IntentRunCommand},
		{"question", Response{Question: "which dir?"}, IntentAskClarification},
		{"explanation", Response{Explanation: "explains"}, IntentExplain},
	}
	for _, tc := range cases {
		if err := tc.resp.Validate(); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if tc.resp.Intent != tc.want {
			t.Fatalf("%s: intent = %q, want %q", tc.name, tc.resp.Intent, tc.want)
		}
	}
}

func TestValidate_EmptyEverythingStillErrors(t *testing.T) {
	r := Response{}
	if err := r.Validate(); err == nil {
		t.Fatal("expected error for an entirely empty response")
	}
}

func TestParse_MissingIntentInfersRunCommand(t *testing.T) {
	raw := `{"command":"ls -la","explanation":"list files","risk_level":"low"}`
	r, err := Parse(raw)
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if r.Intent != IntentRunCommand || r.Command != "ls -la" {
		t.Fatalf("bad parse: %+v", r)
	}
}

func TestParse_MissingIntentInfersClarification(t *testing.T) {
	raw := `{"question":"which directory?"}`
	r, err := Parse(raw)
	if err != nil {
		t.Fatalf("unexpected: %v", err)
	}
	if r.Intent != IntentAskClarification || r.Question != "which directory?" {
		t.Fatalf("bad parse: %+v", r)
	}
}

func TestParse_FallbackParser(t *testing.T) {
	// Case 1: Trailing comma (invalid JSON, but captured by fallback)
	rawTrailing := `{
		"intent": "run_command",
		"command": "ls -l",
		"explanation": "list files",
		"risk_level": "low",
	}`
	r, err := Parse(rawTrailing)
	if err != nil {
		t.Fatalf("expected fallback parsing to succeed, got error: %v", err)
	}
	if r.Intent != IntentRunCommand || r.Command != "ls -l" || r.Explanation != "list files" {
		t.Fatalf("unexpected parsed values: %+v", r)
	}

	// Case 2: Truncated JSON without closing brackets
	rawTruncated := `{
		"intent": "run_command",
		"command": "echo \"hello world\"",
		"explanation": "print greeting"
	`
	r2, err := Parse(rawTruncated)
	if err != nil {
		t.Fatalf("expected fallback parsing to succeed for truncated JSON, got error: %v", err)
	}
	if r2.Intent != IntentRunCommand || r2.Command != `echo "hello world"` || r2.Explanation != "print greeting" {
		t.Fatalf("unexpected parsed values: %+v", r2)
	}

	// Case 3: JSON truncated after a complete command string.
	rawAfterCmd := "{\n\t\"intent\": \"run_command\",\n\t\"command\": \"find . -name \\\"*.go\\\" -not -path ./vendor\","
	r3, err := Parse(rawAfterCmd)
	if err != nil {
		t.Fatalf("expected fallback parsing to succeed when command string is complete, got error: %v", err)
	}
	if r3.Intent != IntentRunCommand || !strings.Contains(r3.Command, "find . -name") {
		t.Fatalf("unexpected parsed values: %+v", r3)
	}

	// Case 4: Command string itself truncated (unclosed) must not be accepted as executable.
	rawCutCmd := "{\n\t\"intent\": \"run_command\",\n\t\"command\": \"find . -name \\\"*.go\\\" -not -path ./ven"
	if _, err := Parse(rawCutCmd); err == nil {
		t.Fatal("expected parse to fail for a truncated command string")
	}
}

// ask/run are the CLI one-shot modes: without their own block BuildSystem
// silently described them as AI mode, and the model had no idea that one is
// explanation-only.
func TestBuildSystemAskAndRunModes(t *testing.T) {
	ask := BuildSystem(Context{OS: "windows", Mode: "ask"})
	if !strings.Contains(ask, "Mode: Ask") || !strings.Contains(ask, "Nothing is executed") {
		t.Fatalf("ask mode missing from system prompt:\n%s", ask)
	}
	run := BuildSystem(Context{OS: "windows", Mode: "run"})
	if !strings.Contains(run, "Mode: Run") {
		t.Fatalf("run mode missing from system prompt:\n%s", run)
	}
	if strings.Contains(run, "Mode: Ask") || strings.Contains(ask, "Mode: Run") {
		t.Fatal("mode blocks must not leak into each other")
	}
}
