package executor

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

// testShell возвращает оболочку, доступную в тестовой среде.
func testShell() string {
	if runtime.GOOS == "windows" {
		return "powershell"
	}
	return "/bin/sh"
}

// slowEcho печатает первый маркер, ждёт и печатает второй.
func slowEcho(first, second string) string {
	if runtime.GOOS == "windows" {
		return "echo " + first + "; Start-Sleep -Milliseconds 700; echo " + second
	}
	return "echo " + first + "; sleep 1; echo " + second
}

func TestRunBinaryPassesArgsDirectly(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go toolchain not on PATH")
	}
	res := RunBinary(context.Background(), goBin, "version")
	if res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("RunBinary = %+v", res)
	}
	if !strings.HasPrefix(res.Stdout, "go version") {
		t.Fatalf("stdout = %q", res.Stdout)
	}
	if empty := RunBinary(context.Background(), "", "version"); empty.ExitCode != -1 {
		t.Fatalf("empty path must fail, got %+v", empty)
	}
}

// Главное свойство RunStream: кусок вывода приходит, пока процесс ещё
// работает. Иначе «фоновая» команда снова станет молчаливой до конца.
func TestRunStreamReportsOutputBeforeExit(t *testing.T) {
	chunks := make(chan string, 16)
	results := make(chan Result, 1)
	go func() {
		results <- RunStream(context.Background(), testShell(), slowEcho("stream-first", "stream-second"),
			func(text string, stderr bool) { chunks <- text })
	}()

	select {
	case text := <-chunks:
		if !strings.Contains(text, "stream-first") {
			t.Fatalf("first chunk = %q, want the first line", text)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the first chunk never arrived: the command did not stream")
	}
	// Процесс ещё не завершён — в этом весь смысл.
	select {
	case res := <-results:
		t.Fatalf("the command finished before streaming: stdout=%q", res.Stdout)
	default:
	}

	var res Result
	select {
	case res = <-results:
	case <-time.After(30 * time.Second):
		t.Fatal("the command never finished")
	}
	if !strings.Contains(res.Stdout, "stream-first") || !strings.Contains(res.Stdout, "stream-second") {
		t.Fatalf("the result must keep the whole output: %q", res.Stdout)
	}
	if res.ExitCode != 0 {
		t.Fatalf("exit code = %d, want 0", res.ExitCode)
	}
}

// stderr не теряется и помечается: разбор ошибки и автокоррекция смотрят на
// Result, а интерфейс красит stderr отдельно.
func TestRunStreamMarksStderr(t *testing.T) {
	command := "echo to-stderr 1>&2"
	if runtime.GOOS == "windows" {
		command = "[Console]::Error.WriteLine('to-stderr')"
	}
	var gotErr bool
	var text strings.Builder
	res := RunStream(context.Background(), testShell(), command, func(chunk string, stderr bool) {
		if stderr {
			gotErr = true
		}
		text.WriteString(chunk)
	})
	if !strings.Contains(res.Stderr, "to-stderr") {
		t.Fatalf("stderr must stay in the result: %q", res.Stderr)
	}
	if !gotErr {
		t.Fatal("stderr chunks must be reported as stderr")
	}
	if !strings.Contains(text.String(), "to-stderr") {
		t.Fatalf("the callback must see the stderr text: %q", text.String())
	}
}

// Пустая команда не должна ни запускаться, ни звать отдачу вывода.
func TestRunStreamRejectsEmptyCommand(t *testing.T) {
	called := false
	res := RunStream(context.Background(), testShell(), "   ", func(string, bool) { called = true })
	if called {
		t.Fatal("an empty command must not report output")
	}
	if res.Err == nil {
		t.Fatal("an empty command must be an error")
	}
}

// Команда модели не должна вешать шелл: лимит времени завершает её и
// помечает результат, чтобы диагноз попал в аудит и ответ модели.
// Запас в 10с — на холодный старт процесса в CI: важно, что команда не
// дожидается своих 30с, а не сколько стоит CreateProcess.
func TestRunLimitedTimesOut(t *testing.T) {
	command := "sleep 30"
	if runtime.GOOS == "windows" {
		command = "Start-Sleep -Seconds 30"
	}
	start := time.Now()
	res := RunLimited(context.Background(), testShell(), command, Limits{Timeout: 100 * time.Millisecond})
	if !res.TimedOut {
		t.Fatalf("result must be marked as timed out: %+v", res)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("command ran for %s after a 100ms timeout", elapsed)
	}
}

// Шелл — не единственный, кого надо гасить: `sleep & wait` оставляет
// потомка, который держит унаследованный пайп. Если убить только шелл, Wait
// ждёт потомка до конца и таймаут не соблюдается — этим падал CI.
func TestRunLimitedKillsDescendants(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix: шелл оставляет sleep отдельным процессом")
	}
	start := time.Now()
	res := RunLimited(context.Background(), "/bin/sh", "sleep 10 & wait", Limits{Timeout: 200 * time.Millisecond})
	if !res.TimedOut {
		t.Fatalf("result must be marked as timed out: %+v", res)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("descendant survived the timeout: %s", elapsed)
	}
}

// Бесконечный вывод тоже должен обрываться, а не съедать память.
func TestRunLimitedCapsOutput(t *testing.T) {
	command := "yes xxxxxx"
	if runtime.GOOS == "windows" {
		command = "while ($true) { 'xxxxxx' }"
	}
	res := RunLimited(context.Background(), testShell(), command, Limits{
		Timeout:        3 * time.Second,
		MaxOutputBytes: 1024,
	})
	if !res.OutputLimited {
		t.Fatalf("result must report a capped output: %+v", res)
	}
	if got := len(res.Stdout) + len(res.Stderr); got > 2048 {
		t.Fatalf("captured output = %d bytes, want at most 2048", got)
	}
}

func TestUnwrapShellCommand(t *testing.T) {
	tests := []struct {
		name    string
		shell   string
		command string
		want    string
	}{
		{
			name:    "powershell double wrapped quoted",
			shell:   "powershell",
			command: `powershell -NoProfile -Command "Get-Date"`,
			want:    "Get-Date",
		},
		{
			name:    "pwsh exe with c flag",
			shell:   "pwsh",
			command: `pwsh.exe -NoLogo -c "Write-Output hi"`,
			want:    "Write-Output hi",
		},
		{
			name:    "powershell preserves inner script with variables",
			shell:   "powershell",
			command: "powershell -NoProfile -Command \"$s=@('a','b'); $s\"",
			want:    "$s=@('a','b'); $s",
		},
		{
			name:    "cmd double wrapped",
			shell:   "cmd",
			command: `cmd /c "echo hi"`,
			want:    "echo hi",
		},
		{
			name:    "bash double wrapped",
			shell:   "/bin/bash",
			command: `bash -c "echo hi"`,
			want:    "echo hi",
		},
		{
			name:    "no unwrap different shell kind",
			shell:   "powershell",
			command: `cmd /c echo hi`,
			want:    `cmd /c echo hi`,
		},
		{
			name:    "no unwrap plain command",
			shell:   "powershell",
			command: `Get-ChildItem -Path .`,
			want:    `Get-ChildItem -Path .`,
		},
		{
			name:    "unwrap unquoted rest",
			shell:   "powershell",
			command: `powershell -Command Get-Date`,
			want:    "Get-Date",
		},
		{
			name:    "default windows shell resolved",
			shell:   "powershell",
			command: `PowerShell.exe -Command "Write-Output ok"`,
			want:    "Write-Output ok",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := unwrapShellCommand(tt.shell, tt.command); got != tt.want {
				t.Fatalf("unwrapShellCommand(%q, %q) = %q, want %q", tt.shell, tt.command, got, tt.want)
			}
		})
	}
}
