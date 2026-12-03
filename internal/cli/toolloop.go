package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dedomorozoff/dmsh/internal/llm"
	"github.com/dedomorozoff/dmsh/internal/tools"
)

// A model that repeats a call or a failing command will not get a different
// answer on the fifth try. These budgets stop the tool phase and ask for a
// final answer instead of burning the whole step budget on variations.
const (
	duplicateWarnAfter = 1 // the second identical call is refused, not run
	duplicateStopAfter = 2 // the third one ends the tool phase
	failureStopAfter   = 3 // consecutive failed calls end the tool phase
)

// toolLoop remembers what was called in this turn, so the loop can refuse a
// repeated call and report a model that is going in circles.
type toolLoop struct {
	seen     map[string]int
	failures int
}

func newToolLoop() *toolLoop { return &toolLoop{seen: make(map[string]int, 4)} }

// signature — идентичность вызова: имя инструмента плюс нормализованные
// аргументы. Разница в пробелах не делает вызов новым.
func signature(name, rawArgs string) string {
	args := strings.TrimSpace(rawArgs)
	if args == "" {
		args = "{}"
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, []byte(args)); err == nil {
		args = buf.String()
	}
	return name + " " + args
}

// before решает судьбу вызова: refusal уходит модели вместо выполнения,
// stop завершает фазу инструментов.
func (l *toolLoop) before(call llm.ToolCall) (refusal string, stop bool) {
	sig := signature(call.Name, call.Arguments)
	l.seen[sig]++
	switch n := l.seen[sig]; {
	case n > duplicateStopAfter:
		return fmt.Sprintf("the model repeated %s with the same arguments %d times", call.Name, n), true
	case n > duplicateWarnAfter:
		return fmt.Sprintf("duplicate call: %s with these arguments already ran in this turn and "+
			"its result is in the conversation. Use that result or take a different action.", call.Name), false
	}
	return "", false
}

// after записывает результат и сообщает, не пора ли остановиться.
func (l *toolLoop) after(result string) bool {
	var res tools.Result
	if err := json.Unmarshal([]byte(result), &res); err == nil && res.OK {
		l.failures = 0
		return false
	}
	l.failures++
	return l.failures >= failureStopAfter
}

// toolCallLines — то, что видит пользователь о вызове до его выполнения:
// инструмент, цель и причина. Без причины команда выглядит так, будто
// приложение выполняет её бездумно.
func toolCallLines(call llm.ToolCall, width int) []string {
	var args struct {
		Path     string `json:"path"`
		Command  string `json:"command"`
		Reason   string `json:"reason"`
		Query    string `json:"query"`
		Question string `json:"question"`
	}
	_ = call.DecodeArgs(&args)

	head := fmt.Sprintf("%s[tool]%s %s%s%s", colorAccent, colorReset, colorAccent, call.Name, colorReset)
	if target := toolTarget(args.Path, args.Query, args.Question); target != "" {
		head += "  " + colorGray + target + colorReset
	}
	if strings.TrimSpace(args.Reason) != "" {
		head += "  " + colorGray + "· " + strings.TrimSpace(args.Reason) + colorReset
	}
	lines := []string{fitLine(head, width)}
	if cmd := strings.TrimSpace(args.Command); cmd != "" {
		lines = append(lines, fitLine("  "+colorGray+"$ "+cmd+colorReset, width))
	}
	return lines
}

func toolTarget(path, query, question string) string {
	for _, v := range []string{path, query, question} {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

// fitLine режет строку по ширине, не задевая escape-последовательности.
func fitLine(s string, width int) string {
	if width <= 0 {
		width = 160
	}
	return fitWidth(s, width)
}

// toolFailLine — одна строка об ошибке инструмента: без неё пользователь
// видит только «[tool] read_file» и не понимает, почему модель пошла дальше.
func toolFailLine(result string) string {
	var res tools.Result
	if err := json.Unmarshal([]byte(result), &res); err != nil || res.OK {
		return ""
	}
	text := strings.TrimSpace(res.Error)
	if text == "" {
		text = firstMeaningfulLine(res.Content)
	}
	if text == "" {
		text = "failed"
	}
	return "  " + colorRed + "✗ " + text + colorReset
}

// firstMeaningfulLine пропускает служебные пометки результата ([stderr],
// [output truncated]): пользователю нужна самая первая строка с причиной.
func firstMeaningfulLine(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || (strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]")) {
			continue
		}
		return line
	}
	return ""
}

// toolOKLine — короткая сводка удачного чтения. Для list_dir и read_file она
// заменяет молчание: пользователь видит, что именно прочитано, а не только
// факт вызова.
func toolOKLine(call llm.ToolCall, result string) string {
	var res tools.Result
	if err := json.Unmarshal([]byte(result), &res); err != nil || !res.OK {
		return ""
	}
	content := strings.TrimRight(res.Content, "\n")
	if content == "" {
		return ""
	}
	switch call.Name {
	case tools.NameListDir:
		n := 0
		for _, line := range strings.Split(content, "\n") {
			if strings.TrimSpace(line) != "" {
				n++
			}
		}
		return fmt.Sprintf("  %s%d entries%s", colorGray, n, colorReset)
	case tools.NameReadFile:
		n := len(strings.Split(content, "\n"))
		return fmt.Sprintf("  %s%d lines read%s", colorGray, n, colorReset)
	}
	return ""
}
