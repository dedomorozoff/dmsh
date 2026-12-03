package cli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/dedomorozoff/dmsh/internal/config"
	"github.com/dedomorozoff/dmsh/internal/llm"
	"github.com/dedomorozoff/dmsh/internal/tools"
)

// Chat отдаёт заранее подготовленный ответ. final — ответ на последний
// запрос без инструментов: так проверяется деградация в ответ, когда цикл
// вызовов остановлен.
type toolFakeEngine struct {
	replies []llm.Message
	calls   []llm.ChatRequest
	genOut  string
	final   string
}

func (e *toolFakeEngine) Generate(_ context.Context, _, _ string, _ llm.SamplingOptions) (string, error) {
	return e.genOut, nil
}

func (e *toolFakeEngine) Stream(_ context.Context, _, _ string, _ llm.SamplingOptions, out chan<- string) error {
	defer close(out)
	for _, chunk := range chunkText(e.genOut) {
		out <- chunk
	}
	return nil
}

func (e *toolFakeEngine) Chat(_ context.Context, req llm.ChatRequest) (llm.Message, error) {
	e.calls = append(e.calls, req)
	idx := len(e.calls) - 1
	reply := llm.Message{}
	switch {
	case len(req.Tools) == 0 && e.final != "":
		reply = llm.Message{Role: llm.RoleAssistant, Content: e.final}
	case len(e.replies) > 0:
		if idx >= len(e.replies) {
			idx = len(e.replies) - 1
		}
		reply = e.replies[idx]
	}
	if req.Deltas != nil {
		defer close(req.Deltas)
		for _, chunk := range chunkText(reply.Content) {
			req.Deltas <- chunk
		}
	}
	return reply, nil
}

func (*toolFakeEngine) Close() error { return nil }

func chunkText(s string) []string {
	if s == "" {
		return nil
	}
	const size = 8
	var out []string
	for i := 0; i < len(s); i += size {
		end := i + size
		if end > len(s) {
			end = len(s)
		}
		out = append(out, s[i:end])
	}
	return out
}

// testShell возвращает оболочку, доступную в тестовой среде.
func testShell() string {
	if runtime.GOOS == "windows" {
		return "powershell"
	}
	return "/bin/sh"
}

func newToolSession(t *testing.T, eng llm.Engine) *session {
	t.Helper()
	cfg := config.Config{
		Mode:         config.ModeAI,
		Shell:        testShell(),
		Provider:     config.ProviderPollinations,
		RemoteModel:  "openai",
		SearchModel:  config.DefaultSearchModel,
		ToolsEnabled: true,
		MaxTokens:    128,
		Temperature:  0.1,
		TopP:         0.9,
	}
	s := &session{
		cfg:      cfg,
		provider: config.ProviderPollinations,
		engine:   eng,
		tools:    newToolRegistry(cfg.Shell),
		todos:    tools.NewTodoStore(),
	}
	s.registerOptionalTools()
	return s
}

func decodeToolResult(t *testing.T, raw string) tools.Result {
	t.Helper()
	var res tools.Result
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("tool result must be JSON: %v (%s)", err, raw)
	}
	return res
}

func TestRunCommandToolRefusesInDryRun(t *testing.T) {
	eng := &toolFakeEngine{}
	s := newToolSession(t, eng)
	s.cfg.DryRun = true

	res := decodeToolResult(t, s.runToolCall(context.Background(),
		llm.ToolCall{Name: tools.NameRunCommand, Arguments: `{"command":"echo nope"}`}, os.Stdout))
	if res.OK || !strings.Contains(res.Error, "dry-run") {
		t.Fatalf("result = %+v, want dry-run refusal", res)
	}
}

func TestRunCommandToolBlockedByPolicy(t *testing.T) {
	eng := &toolFakeEngine{}
	s := newToolSession(t, eng)
	s.setAutoYes(true)
	s.cfg.DangerPatterns = []string{`forbidden-word`}

	res := decodeToolResult(t, s.runToolCall(context.Background(),
		llm.ToolCall{Name: tools.NameRunCommand, Arguments: `{"command":"echo forbidden-word"}`}, os.Stdout))
	if res.OK || !strings.Contains(res.Error, "blocked by security policy") {
		t.Fatalf("result = %+v, want policy block", res)
	}
	if len(s.hist) != 0 {
		t.Fatalf("blocked command must not reach history: %+v", s.hist)
	}
}

func TestRunCommandToolNeedsConfirmationWithoutInput(t *testing.T) {
	eng := &toolFakeEngine{}
	s := newToolSession(t, eng)
	s.cfg.SuspiciousPatterns = []string{`maybe-word`}

	res := decodeToolResult(t, s.runToolCall(context.Background(),
		llm.ToolCall{Name: tools.NameRunCommand, Arguments: `{"command":"echo maybe-word"}`}, os.Stdout))
	if res.OK || !strings.Contains(res.Error, "confirmation is required") {
		t.Fatalf("result = %+v, want confirmation required", res)
	}
}

func TestRunCommandToolRunsWithAutoYes(t *testing.T) {
	eng := &toolFakeEngine{}
	s := newToolSession(t, eng)
	s.setAutoYes(true)

	res := decodeToolResult(t, s.runToolCall(context.Background(),
		llm.ToolCall{Name: tools.NameRunCommand, Arguments: `{"command":"echo executed-marker"}`}, os.Stdout))
	if !res.OK {
		t.Fatalf("result = %+v, want success", res)
	}
	if res.ExitCode != 0 || !strings.Contains(res.Content, "executed-marker") {
		t.Fatalf("result = %+v", res)
	}
	if len(s.hist) != 1 || s.hist[0].Source != "tool" {
		t.Fatalf("history = %+v", s.hist)
	}
}

func TestRunCommandToolRejectsBadArguments(t *testing.T) {
	s := newToolSession(t, &toolFakeEngine{})

	if res := decodeToolResult(t, s.runToolCall(context.Background(),
		llm.ToolCall{Name: tools.NameRunCommand, Arguments: "{"}, os.Stdout)); res.OK {
		t.Fatal("broken JSON arguments must fail")
	}
	if res := decodeToolResult(t, s.runToolCall(context.Background(),
		llm.ToolCall{Name: tools.NameRunCommand, Arguments: `{"command":"   "}`}, os.Stdout)); res.OK {
		t.Fatal("empty command must fail")
	}
}

func TestToolEngineRespectsConfigFlag(t *testing.T) {
	s := newToolSession(t, &toolFakeEngine{})
	if _, ok := s.toolEngine(); !ok {
		t.Fatal("tools should be available by default")
	}
	s.cfg.ToolsEnabled = false
	if _, ok := s.toolEngine(); ok {
		t.Fatal("tools_enabled=false must disable the tool loop")
	}
}

func TestToolEngineRequiresCapableEngine(t *testing.T) {
	s := newToolSession(t, &captureEngine{})
	if _, ok := s.toolEngine(); ok {
		t.Fatal("engine without Chat must fall back to plain streaming")
	}
}

func TestNewToolRegistryIncludesRunCommand(t *testing.T) {
	specs := newToolRegistry("powershell").Specs()
	found := false
	for _, spec := range specs {
		if spec.Name == tools.NameRunCommand {
			found = true
		}
	}
	if !found {
		t.Fatal("run_command must be advertised to the model")
	}
}

func TestRegisterOptionalToolsAddsSessionTools(t *testing.T) {
	s := newToolSession(t, &toolFakeEngine{})
	for _, name := range []string{tools.NameAsk, tools.NameWebSearch, tools.NameTodo} {
		if !s.tools.Has(name) {
			t.Fatalf("tool %q must be registered", name)
		}
	}
	names := make([]string, 0, 10)
	for _, spec := range s.tools.Specs() {
		names = append(names, spec.Name)
	}
	want := []string{tools.NameReadFile, tools.NameListDir, tools.NameSystemInfo, tools.NameRunCommand, tools.NameWriteFile, tools.NameEditFile, tools.NameApplyPatch, tools.NameAsk, tools.NameWebSearch, tools.NameTodo}
	if len(names) != len(want) {
		t.Fatalf("tools = %v, want %v", names, want)
	}
	for i, n := range want {
		if names[i] != n {
			t.Fatalf("tool %d = %q, want %q (full: %v)", i, names[i], n, names)
		}
	}
}

// fixedReader — LineReader, отдающий заранее заданные строки.
type fixedReader struct {
	lines []string
	err   error
}

func (r *fixedReader) ReadLine() (string, error) {
	if len(r.lines) == 0 {
		return "", r.errOrEOF()
	}
	line := r.lines[0]
	r.lines = r.lines[1:]
	return line, nil
}

func (r *fixedReader) errOrEOF() error {
	if r.err != nil {
		return r.err
	}
	return io.EOF
}

func TestAskToolReadsUserAnswer(t *testing.T) {
	s := newToolSession(t, &toolFakeEngine{})
	s.SetInput(&fixedReader{lines: []string{" use the staging database "}})

	var out strings.Builder
	res := decodeToolResult(t, s.runToolCall(context.Background(),
		llm.ToolCall{Name: tools.NameAsk, Arguments: `{"question":"which database?","choices":["staging","prod"]}`}, &out))
	if !res.OK || res.Content != "use the staging database" {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(out.String(), "which database?") || !strings.Contains(out.String(), "staging") {
		t.Fatalf("question and choices must be shown: %q", out.String())
	}
}

func TestAskToolRefusedWithoutInput(t *testing.T) {
	s := newToolSession(t, &toolFakeEngine{})
	res := decodeToolResult(t, s.runToolCall(context.Background(),
		llm.ToolCall{Name: tools.NameAsk, Arguments: `{"question":"which database?"}`}, io.Discard))
	if res.OK || !strings.Contains(res.Error, "ask_clarification") {
		t.Fatalf("result = %+v, want a hint to use ask_clarification", res)
	}
}

func TestAskToolEdgeCases(t *testing.T) {
	cases := []struct {
		name  string
		input *fixedReader
		args  string
		want  string
	}{
		{"no input", &fixedReader{}, `{"question":"q"}`, "no answer received"},
		{"blank answer", &fixedReader{lines: []string{"   "}}, `{"question":"q"}`, "answered nothing"},
		{"blank question", &fixedReader{lines: []string{"a"}}, `{"question":"  "}`, "question is required"},
		{"broken args", &fixedReader{lines: []string{"a"}}, `{`, "invalid arguments"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newToolSession(t, &toolFakeEngine{})
			s.SetInput(c.input)
			res := decodeToolResult(t, s.runToolCall(context.Background(),
				llm.ToolCall{Name: tools.NameAsk, Arguments: c.args}, io.Discard))
			if res.OK || !strings.Contains(res.Error, c.want) {
				t.Fatalf("result = %+v, want error mentioning %q", res, c.want)
			}
		})
	}
}
