package executor

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Limits задаёт границы одной команды: ноль означает «без ограничения».
type Limits struct {
	Timeout        time.Duration
	MaxOutputBytes int64
}

// waitDelay ограничивает ожидание вывода после выхода процесса: потомок,
// ушедший из группы (daemon), иначе держит пайп и Wait не дождётся EOF.
const waitDelay = 500 * time.Millisecond

// Result — итог выполнения команды.
type Result struct {
	ExitCode      int
	Stdout        string
	Stderr        string
	Err           error
	TimedOut      bool
	OutputLimited bool
}

// limitedWriter обрезает вывод и останавливает команду при превышении лимита.
// exec.Cmd пишет в stdout и stderr из отдельных горутин, поэтому доступ
// защищён мьютексом.
type limitedWriter struct {
	mu      sync.Mutex
	buf     strings.Builder
	limit   int64
	limited bool
	cancel  context.CancelFunc
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	origLen := len(p)
	if w.limit <= 0 {
		_, _ = w.buf.Write(p)
		return origLen, nil
	}
	remaining := w.limit - int64(w.buf.Len())
	if remaining <= 0 {
		w.limited = true
		if w.cancel != nil {
			w.cancel()
		}
		return origLen, nil
	}
	if int64(len(p)) > remaining {
		p = p[:int(remaining)]
		w.limited = true
	}
	_, _ = w.buf.Write(p)
	if w.limited && w.cancel != nil {
		w.cancel()
	}
	return origLen, nil
}

func (w *limitedWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// prepareCommand создаёт exec.Cmd для shell-команды с учётом платформы.
// На Windows + PowerShell добавляет установку UTF-8 кодировки.
func prepareCommand(ctx context.Context, shell, command string) *exec.Cmd {
	args := shellArgs(shell)
	effective := shell
	if strings.TrimSpace(effective) == "" {
		effective = args[0]
	}
	command = unwrapShellCommand(effective, command)
	if runtime.GOOS == "windows" {
		if strings.Contains(strings.ToLower(args[0]), "powershell") || strings.Contains(strings.ToLower(args[0]), "pwsh") {
			command = "[Console]::OutputEncoding = [System.Text.Encoding]::UTF8; " + command
		}
	}
	return exec.CommandContext(ctx, args[0], append(args[1:], command)...)
}

// exitCode извлекает код завершения из завершённого процесса.
func exitCode(cmd *exec.Cmd, err error) int {
	if cmd.ProcessState != nil {
		return cmd.ProcessState.ExitCode()
	}
	if err != nil {
		return -1
	}
	return 0
}

// RunInteractive исполняет команду в интерактивном режиме с проксированием stdin, stdout, stderr.
func RunInteractive(ctx context.Context, shell, command string) Result {
	if strings.TrimSpace(command) == "" {
		return Result{ExitCode: -1, Err: errEmpty}
	}
	cmd := prepareCommand(ctx, shell, command)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	err := cmd.Run()
	return Result{Err: err, ExitCode: exitCode(cmd, err)}
}

// Run исполняет одну shell-команду без ограничений (для обратной совместимости).
func Run(ctx context.Context, shell, command string) Result {
	return RunLimited(ctx, shell, command, Limits{})
}

// RunLimited исполняет команду с ограничением времени и объёма вывода.
// Превышение лимита останавливает процесс и помечает результат.
func RunLimited(ctx context.Context, shell, command string, limits Limits) Result {
	if strings.TrimSpace(command) == "" {
		return Result{ExitCode: -1, Err: errEmpty}
	}
	if limits.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limits.Timeout)
		defer cancel()
	}
	var stop context.CancelFunc
	stopCtx := ctx
	if limits.MaxOutputBytes > 0 {
		stopCtx, stop = context.WithCancel(ctx)
		defer stop()
	}

	cmd := prepareCommand(stopCtx, shell, command)
	out := &limitedWriter{limit: limits.MaxOutputBytes}
	errOut := &limitedWriter{limit: limits.MaxOutputBytes}
	if stop != nil {
		out.cancel, errOut.cancel = stop, stop
	}
	cmd.Stdout = out
	cmd.Stderr = errOut
	boundCommand(cmd)

	err := cmd.Run()
	ctxErr := stopCtx.Err()
	return Result{
		Stdout:        out.String(),
		Stderr:        errOut.String(),
		Err:           err,
		ExitCode:      exitCode(cmd, err),
		TimedOut:      errors.Is(ctxErr, context.DeadlineExceeded),
		OutputLimited: out.limited || errOut.limited,
	}
}

// RunStream выполняет команду и отдаёт её вывод через onOut порциями, пока
// процесс пишет, — так фоновую команду видно в момент работы, а не после.
// Итоговый Result остаётся полным: аудит, разбор ошибки и автокоррекция
// читают его целиком, поэтому отдача наружу ничего не теряет.
//
// onOut вызывается из горутин, которые читают stdout и stderr, и обязан
// возвращаться быстро: пока он не вернулся, процесс не пишет дальше. Это
// осознанное ограничение — буфер в памяти рос бы вместе с логом сборки.
func RunStream(ctx context.Context, shell, command string, onOut func(text string, stderr bool)) Result {
	if strings.TrimSpace(command) == "" {
		return Result{ExitCode: -1, Err: errEmpty}
	}
	cmd := prepareCommand(ctx, shell, command)

	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if onOut != nil {
		cmd.Stdout = io.MultiWriter(&stdout, writerFunc(func(p []byte) (int, error) {
			onOut(string(p), false)
			return len(p), nil
		}))
		cmd.Stderr = io.MultiWriter(&stderr, writerFunc(func(p []byte) (int, error) {
			onOut(string(p), true)
			return len(p), nil
		}))
	}

	boundCommand(cmd)
	err := cmd.Run()
	return Result{
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		Err:      err,
		ExitCode: exitCode(cmd, err),
	}
}

// RunBinary executes a program directly, without a shell. Plugin arguments
// are passed as argv entries, so shell metacharacters have no meaning here.
func RunBinary(ctx context.Context, path string, args ...string) Result {
	if strings.TrimSpace(path) == "" {
		return Result{ExitCode: -1, Err: errEmpty}
	}
	cmd := exec.CommandContext(ctx, filepath.Clean(path), args...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return Result{
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		Err:      err,
		ExitCode: exitCode(cmd, err),
	}
}

// writerFunc превращает функцию в io.Writer — так MultiWriter получает
// tee-ветку без отдельного типа на каждый случай.
type writerFunc func(p []byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// shellArgs подбирает интерпретатор и флаг для одиночной команды.
func shellArgs(shell string) []string {
	if shell == "" {
		if runtime.GOOS == "windows" {
			return []string{"powershell", "-NoProfile", "-NoLogo", "-Command"}
		}
		return []string{"/bin/sh", "-c"}
	}
	low := strings.ToLower(shell)
	switch {
	case strings.Contains(low, "powershell"), strings.Contains(low, "pwsh"):
		return []string{shell, "-NoProfile", "-NoLogo", "-Command"}
	case strings.HasSuffix(low, "cmd"), strings.HasSuffix(low, "cmd.exe"):
		return []string{shell, "/C"}
	default:
		return []string{shell, "-c"}
	}
}

type errEmptyCommand struct{}

func (errEmptyCommand) Error() string { return "empty command" }

var errEmpty = errEmptyCommand{}
