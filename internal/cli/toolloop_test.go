package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/dedomorozoff/dmsh/internal/llm"
	"github.com/dedomorozoff/dmsh/internal/tools"
)

func TestToolLoopSignatureIgnoresFormatting(t *testing.T) {
	a := signature(tools.NameListDir, `{"path":".","limit":1}`)
	b := signature(tools.NameListDir, ` { "path" : "." , "limit" : 1 } `)
	if a != b {
		t.Fatalf("signatures differ for the same call: %q vs %q", a, b)
	}
	if signature(tools.NameListDir, "") != signature(tools.NameListDir, "{}") {
		t.Fatal("empty arguments must equal an empty object")
	}
}

func TestToolLoopGuardRefusesThenStops(t *testing.T) {
	loop := newToolLoop()
	call := llm.ToolCall{Name: tools.NameListDir, Arguments: `{"path":"."}`}

	if refusal, stop := loop.before(call); refusal != "" || stop {
		t.Fatalf("first call must run: %q %v", refusal, stop)
	}
	refusal, stop := loop.before(call)
	if stop || !strings.Contains(refusal, "duplicate call") {
		t.Fatalf("second call must be refused with a hint: %q %v", refusal, stop)
	}
	if refusal, stop := loop.before(call); !stop {
		t.Fatalf("third identical call must stop the loop: %q %v", refusal, stop)
	}
}

func TestToolLoopGuardResetsAfterSuccess(t *testing.T) {
	loop := newToolLoop()
	fail := tools.EncodeResult(tools.Result{OK: false, Error: "boom"})
	ok := tools.EncodeResult(tools.Result{OK: true, Content: "fine"})

	if loop.after(fail) {
		t.Fatal("one failure is not a streak")
	}
	if loop.after(ok) {
		t.Fatal("success must reset the streak")
	}
	for i := 0; i < failureStopAfter-1; i++ {
		if loop.after(fail) {
			t.Fatalf("stopped after %d failures, want %d", i+1, failureStopAfter)
		}
	}
	if !loop.after(fail) {
		t.Fatalf("%d consecutive failures must stop the loop", failureStopAfter)
	}
}

// Пользователь должен видеть, что именно запускается и зачем: причина —
// единственная часть вызова, которую модель пишет для человека.
func TestToolCallLinesShowCommandAndReason(t *testing.T) {
	call := llm.ToolCall{
		Name:      tools.NameRunCommand,
		Arguments: `{"command":"du -ah . | sort -rh | head -5","reason":"find the largest files"}`,
	}
	lines := toolCallLines(call, 100)
	if len(lines) != 2 {
		t.Fatalf("lines = %v", lines)
	}
	plain := ansi.Strip(lines[0])
	if !strings.Contains(plain, "run_command") || !strings.Contains(plain, "find the largest files") {
		t.Fatalf("call line = %q", plain)
	}
	if cmd := ansi.Strip(lines[1]); !strings.Contains(cmd, "$ du -ah .") {
		t.Fatalf("command line = %q", cmd)
	}
	for _, line := range lines {
		if displayWidth(line) > 100 {
			t.Fatalf("line is %d wide, want <= 100", displayWidth(line))
		}
	}
}

func TestToolCallLinesPathOnly(t *testing.T) {
	call := llm.ToolCall{Name: tools.NameReadFile, Arguments: `{"path":"internal/cli/theme.go"}`}
	lines := toolCallLines(call, 0)
	if len(lines) != 1 || !strings.Contains(ansi.Strip(lines[0]), "internal/cli/theme.go") {
		t.Fatalf("lines = %v", lines)
	}
}

func TestToolFailLine(t *testing.T) {
	res := tools.EncodeResult(tools.Result{OK: false, Error: "read x: access denied\nsecond line"})
	line := ansi.Strip(toolFailLine(res))
	if !strings.HasPrefix(line, "  ✗ read x: access denied") {
		t.Fatalf("fail line = %q", line)
	}
	if toolFailLine(tools.EncodeResult(tools.Result{OK: true})) != "" {
		t.Fatal("successful results have no failure line")
	}
}

func TestDirEntriesSummarisesDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"b.txt", "a.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got := dirEntries(dir, 10)
	if len(got) != 4 {
		t.Fatalf("entries = %v", got)
	}
	if got[0] != "a.txt" || got[1] != "b.txt" || got[2] != "sub/" {
		t.Fatalf("entries must be sorted with dirs marked: %v", got)
	}
	if got[3] != "[1 dirs, 2 files]" {
		t.Fatalf("summary = %q", got[3])
	}

	capped := dirEntries(dir, 2)
	if !strings.Contains(strings.Join(capped, " "), "(+1 more)") {
		t.Fatalf("cap must be reported: %v", capped)
	}
	if got := dirEntries(filepath.Join(dir, "missing"), 5); got != nil {
		t.Fatalf("missing dir = %v", got)
	}
}

// Каталог не назвали — значит листинг не нужен: пустой список не должен
// превращаться в строку «Directory: » в промпте.
func TestDirEntriesRejectsEmptyInput(t *testing.T) {
	if got := dirEntries("", 10); got != nil {
		t.Fatalf("empty dir = %v", got)
	}
	if got := dirEntries(".", 0); got != nil {
		t.Fatalf("zero limit = %v", got)
	}
}

func TestToolOKLineSummarisesReads(t *testing.T) {
	dir := tools.EncodeResult(tools.Result{OK: true, Content: "a.txt  2 B\nsub/\n"})
	call := llm.ToolCall{Name: tools.NameListDir}
	if got := ansi.Strip(toolOKLine(call, dir)); !strings.Contains(got, "2 entries") {
		t.Fatalf("list_dir summary = %q", got)
	}

	read := tools.EncodeResult(tools.Result{OK: true, Content: "one\ntwo\nthree"})
	call = llm.ToolCall{Name: tools.NameReadFile}
	if got := ansi.Strip(toolOKLine(call, read)); !strings.Contains(got, "3 lines read") {
		t.Fatalf("read_file summary = %q", got)
	}

	if got := toolOKLine(llm.ToolCall{Name: tools.NameRunCommand}, read); got != "" {
		t.Fatalf("commands need no summary line: %q", got)
	}
	if got := toolOKLine(call, tools.EncodeResult(tools.Result{OK: false, Error: "x"})); got != "" {
		t.Fatalf("failures are not summarised as reads: %q", got)
	}
}

// Служебные пометки результата — не причина сбоя: строка ошибки должна
// нести первую настоящую строку stderr.
func TestToolFailLineSkipsMarkers(t *testing.T) {
	res := tools.EncodeResult(tools.Result{OK: false, Content: "\n[stderr]\nSort-Object : no such parameter\nmore"})
	line := ansi.Strip(toolFailLine(res))
	if !strings.Contains(line, "Sort-Object") || strings.Contains(line, "[stderr]") {
		t.Fatalf("fail line = %q", line)
	}
	if got := ansi.Strip(toolFailLine(tools.EncodeResult(tools.Result{OK: false, Content: "[output truncated]"}))); !strings.HasSuffix(got, "failed") {
		t.Fatalf("no meaningful line must still say failed: %q", got)
	}
}
