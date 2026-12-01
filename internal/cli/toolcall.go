package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/dedomorozoff/dmsh/internal/config"
	"github.com/dedomorozoff/dmsh/internal/executor"
	"github.com/dedomorozoff/dmsh/internal/llm"
	"github.com/dedomorozoff/dmsh/internal/policy"
	"github.com/dedomorozoff/dmsh/internal/prompt"
	"github.com/dedomorozoff/dmsh/internal/tools"
)

// maxToolSteps ограничивает длину цепочки вызовов инструментов: защита от
// situations, когда модель ходит по кругу и тратит токены впустую.
const maxToolSteps = 12

// toolEngine возвращает движок, если инструменты разрешены и он их умеет.
// Локальный llama.cpp без постобработки tools не поддерживает, поэтому
// запрос идёт обычным путём.
func (s *session) toolEngine() (llm.ToolEngine, bool) {
	if !s.cfg.ToolsEnabled {
		return nil, false
	}
	tc, ok := s.engine.(llm.ToolEngine)
	if !ok {
		return nil, false
	}
	return tc, true
}

// chatWithTools выполняет диалог с вызовами инструментов. Пока модель
// просит инструменты, она получает результаты их работы; когда вызовов
// больше нет, накопленный текст разбирается как обычный JSON-контракт.
func (s *session) chatWithTools(
	ctx context.Context,
	tc llm.ToolEngine,
	system, user string,
	opts llm.SamplingOptions,
	pr *streamPrinter,
	out io.Writer,
) error {
	specs := s.toolSpecs()
	msgs := []llm.Message{
		{Role: llm.RoleSystem, Content: system},
		{Role: llm.RoleUser, Content: user},
	}

	for step := 0; step < maxToolSteps; step++ {
		msg, err := s.chatStep(ctx, tc, msgs, specs, opts, pr)
		if err != nil {
			return err
		}
		if len(msg.ToolCalls) == 0 {
			return nil
		}

		msgs = append(msgs, msg)
		for _, call := range msg.ToolCalls {
			s.recordToolStep()
			s.debugf("tool call name=%s", call.Name)
			fmt.Fprintf(out, "\n%s[tool]%s %s%s%s\n", cyan, reset, cyan, call.Name, reset)
			result := s.runToolCall(ctx, call, out)
			okRes := strings.Contains(result, `"ok":true`)
			s.debugf("tool result name=%s ok=%v bytes=%d", call.Name, okRes, len(result))
			// Список todo — состояние пользователя: без этой строки он видит
			// только пустую строку и метку [tool], а результат уходит одной
			// модели.
			if call.Name == tools.NameTodo {
				if line := todoResultLine(result); line != "" {
					fmt.Fprintf(out, "  %s%s%s\n", gray, line, reset)
				}
			}
			msgs = append(msgs, llm.NewToolResult(call, result))
		}
	}
	return fmt.Errorf("tool call limit reached after %d steps", maxToolSteps)
}

// todoResultLine возвращает первую строку результата todo: короткое
// подтверждение («added [1] …»), первую строку списка или текст ошибки —
// молчаливый отказ хуже любого текста.
func todoResultLine(result string) string {
	var res tools.Result
	if err := json.Unmarshal([]byte(result), &res); err != nil {
		return ""
	}
	text := strings.TrimSpace(res.Content)
	if text == "" {
		text = strings.TrimSpace(res.Error)
	}
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = text[:i]
	}
	return text
}

// chatStep делает один запрос к модели и параллельно печатает приходящие
// дельты текста. Дельты читаются до возврата Chat: иначе движок упёрся бы
// в буфер канала и не смог бы дописать остаток ответа.
func (s *session) chatStep(
	ctx context.Context,
	tc llm.ToolEngine,
	msgs []llm.Message,
	specs []llm.ToolSpec,
	opts llm.SamplingOptions,
	pr *streamPrinter,
) (llm.Message, error) {
	type outcome struct {
		msg llm.Message
		err error
	}

	deltas := make(chan string, 64)
	done := make(chan outcome, 1)

	go func() {
		msg, err := tc.Chat(ctx, llm.ChatRequest{
			Messages: msgs,
			Tools:    specs,
			Options:  opts,
			Deltas:   deltas,
		})
		done <- outcome{msg: msg, err: err}
	}()

	// Реализация ToolEngine обязана закрыть deltas перед возвратом.
	for d := range deltas {
		pr.feed(d)
	}
	res := <-done
	if res.err != nil {
		return llm.Message{}, res.err
	}
	if res.msg.Role == "" {
		res.msg.Role = llm.RoleAssistant
	}
	return res.msg, nil
}

// runToolCall выполняет инструмент, выбранный моделью. Результат всегда
// возвращается текстом, а не ошибкой: модель должна увидеть отказ и
// попробовать другой путь.
func (s *session) runToolCall(ctx context.Context, call llm.ToolCall, out io.Writer) string {
	switch call.Name {
	case tools.NameRunCommand:
		return s.runCommandTool(ctx, call, out)
	case tools.NameAsk:
		return s.runAskTool(call, out)
	case tools.NameWebSearch:
		return s.runWebSearchTool(ctx, call)
	case tools.NameWriteFile:
		return s.runWriteFileTool(ctx, call, out)
	case tools.NameEditFile:
		return s.runEditFileTool(ctx, call, out)
	case tools.NameApplyPatch:
		return s.runApplyPatchTool(ctx, call, out)
	}
	if strings.HasPrefix(call.Name, "plugin_") {
		return s.runPluginTool(ctx, call, out)
	}
	return s.tools.Call(ctx, call.Name, call.Arguments)
}

// runAskTool задаёт пользователю один вопрос и ждёт ответа. В TUI ввода
// нет — там модель должна задать вопрос сама, через intent=ask_clarification.
func (s *session) runAskTool(call llm.ToolCall, out io.Writer) string {
	var args tools.AskArgs
	if err := call.DecodeArgs(&args); err != nil {
		return tools.EncodeResult(tools.Result{OK: false, Error: "invalid arguments: " + err.Error()})
	}
	question := strings.TrimSpace(args.Question)
	if question == "" {
		return tools.EncodeResult(tools.Result{OK: false, Error: "question is required"})
	}
	if s.approver != nil {
		ans := s.approver.Approve(context.Background(), approvalRequest{
			Kind: approvalAsk, Text: question, Choices: args.Choices,
		})
		if ans.Err != nil {
			return tools.EncodeResult(tools.Result{OK: false, Error: ans.Err.Error()})
		}
		if !ans.OK {
			return tools.EncodeResult(tools.Result{OK: false, Error: "the user declined to answer; proceed with a sensible default"})
		}
		return tools.EncodeResult(tools.Result{OK: true, Content: ans.Text})
	}
	if s.input == nil {
		return tools.EncodeResult(tools.Result{
			OK:    false,
			Error: "the user cannot be asked mid-task in this UI: return intent=ask_clarification with this question instead",
		})
	}

	fmt.Fprintf(out, "\n%s[ask]%s %s%s%s\n", cyan, reset, cyan, question, reset)
	for _, choice := range args.Choices {
		choice = strings.TrimSpace(choice)
		if choice == "" {
			continue
		}
		fmt.Fprintf(out, "  %s-%s %s\n", gray, reset, choice)
	}
	flushOutput(out)

	answer, err := s.input.ReadLine()
	if err != nil {
		return tools.EncodeResult(tools.Result{
			OK:    false,
			Error: "no answer received: " + err.Error() + ". Proceed with the most sensible default instead.",
		})
	}
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return tools.EncodeResult(tools.Result{
			OK:    false,
			Error: "the user answered nothing. Proceed with the most sensible default instead.",
		})
	}
	if strings.HasPrefix(answer, "/") {
		// Ответ вида "/var/log" — обычный текст, а не команда: слэш-команды
		// во время выполнения инструментов не обрабатываются.
		fmt.Fprintf(out, "%s[ask]%s %s%s%s\n", gray, reset, gray, answer, reset)
	}
	return tools.EncodeResult(tools.Result{OK: true, Content: answer})
}

// searchTimeout ограничивает один веб-поиск: поиск — вспомогательная
// операция, ждать его вечно не нужно.
const searchTimeout = 60 * time.Second

// runWebSearchTool ищет в вебе через search-модель того же провайдера.
// Отдельный движок создаётся лениво: обычный движок занят текущим запросом.
func (s *session) runWebSearchTool(ctx context.Context, call llm.ToolCall) string {
	var args tools.WebSearchArgs
	if err := call.DecodeArgs(&args); err != nil {
		return tools.EncodeResult(tools.Result{OK: false, Error: "invalid arguments: " + err.Error()})
	}
	query := strings.TrimSpace(args.Query)
	if query == "" {
		return tools.EncodeResult(tools.Result{OK: false, Error: "query is required"})
	}
	if s.provider != config.ProviderPollinations {
		// Поисковая модель живёт только у Pollinations: у Ollama её нет, а
		// локальный GGUF не выходит в сеть.
		return tools.EncodeResult(tools.Result{
			OK:    false,
			Error: "websearch needs the Pollinations provider; answer from local sources instead",
		})
	}
	eng, err := s.searchEngineFor()
	if err != nil {
		return tools.EncodeResult(tools.Result{OK: false, Error: err.Error()})
	}

	limit := args.MaxResults
	if limit <= 0 {
		limit = 5
	}
	if limit > 10 {
		limit = 10
	}
	prompt := fmt.Sprintf("Search the web for: %s\n\nReturn at most %d results as plain text, one per line:\n"+
		"<title> — <url> — <one-sentence snippet>\nNo preamble, no markdown.", query, limit)

	out, err := eng.Generate(ctx, searchSystemPrompt, prompt, llm.SamplingOptions{
		MaxTokens:   800,
		Temperature: 0.2,
		TopP:        0.9,
	})
	if err != nil {
		return tools.EncodeResult(tools.Result{OK: false, Error: "search failed: " + err.Error()})
	}
	out = strings.TrimSpace(out)
	if out == "" {
		return tools.EncodeResult(tools.Result{OK: false, Error: "search returned nothing"})
	}
	return tools.EncodeResult(tools.Result{
		OK:      true,
		Content: out,
		Error:   fmt.Sprintf("query: %s (model: %s)", query, s.searchModel()),
	})
}

// searchSystemPrompt ограничивает ответ рамками поисковой выдачи.
const searchSystemPrompt = "You are a web search backend. Answer with search results only: " +
	"title, url and a one-sentence snippet per line, no commentary."

// searchEngineFor возвращает (создавая при первом обращении) движок
// search-модели.
func (s *session) searchEngineFor() (llm.Engine, error) {
	if s.searchEngine != nil {
		return s.searchEngine, nil
	}
	eng, err := llm.New(llm.Params{
		Provider:      llm.ProviderPollinations,
		RemoteModel:   s.searchModel(),
		RemoteBaseURL: s.cfg.RemoteBaseURL,
		Proxy:         s.cfg.Proxy(),
		Timeout:       searchTimeout,
	})
	if err != nil {
		return nil, fmt.Errorf("search engine: %w", err)
	}
	s.searchEngine = eng
	return eng, nil
}

func (s *session) searchModel() string {
	if m := strings.TrimSpace(s.cfg.SearchModel); m != "" {
		return m
	}
	return config.DefaultSearchModel
}

// toolSpecs возвращает схемы инструментов, видимые модели в текущем режиме.
// В help-режиме run_command исключён: режим учит и ничего не выполняет, и
// модель не должна даже видеть такую возможность.
func (s *session) toolSpecs() []llm.ToolSpec {
	if s.cfg.Mode == config.ModeHelp {
		skip := []string{tools.NameRunCommand, tools.NameWriteFile, tools.NameEditFile, tools.NameApplyPatch}
		for name := range s.plugins {
			skip = append(skip, name)
		}
		return s.tools.SpecsWithout(skip...)
	}
	return s.tools.Specs()
}

// runCommandAllowed сообщает, можно ли выполнять команды прямо сейчас.
// Проверяется и при объявлении схем, и при самом вызове: режим могли
// переключить между двумя шагами диалога.
func (s *session) runCommandAllowed() error {
	if s.cfg.Mode == config.ModeHelp {
		return errors.New("run_command is disabled in help mode: explain the command instead of running it")
	}
	if s.cfg.DryRun {
		return errors.New("dry-run is enabled: commands are not executed, answer with the command in your JSON instead")
	}
	return nil
}

// promptToolNames возвращает имена инструментов, о которых стоит сказать
// модели в системном промпте. Пусто, если tools не поддерживаются движком:
// тогда промпт остаётся прежним, без упоминаний о несуществующих функциях.
func (s *session) promptToolNames() []string {
	if _, ok := s.toolEngine(); !ok {
		return nil
	}
	specs := s.toolSpecs()
	names := make([]string, 0, len(specs))
	for _, spec := range specs {
		names = append(names, spec.Name)
	}
	return names
}

// discoveredPlugins ищет разрешённые в конфиге dmsh-* утилиты в PATH.
func discoveredPlugins(allowlist []string) map[string]tools.Plugin {
	out := make(map[string]tools.Plugin)
	for _, p := range tools.DiscoverPlugins(os.Getenv("PATH"), allowlist) {
		out[tools.PluginToolName(p.Name)] = p
	}
	return out
}

// registerOptionalTools добавляет инструменты, которым нужен доступ к
// сессии: вопрос пользователю, веб-поиск и плагины из PATH. Вызывается один раз при старте.
func (s *session) registerOptionalTools() {
	s.tools.Register(tools.AskSpec(), func(context.Context, string) (string, error) {
		return "", errors.New("ask must be answered by the user")
	})
	s.tools.Register(tools.WebSearchSpec(s.searchModel()), func(context.Context, string) (string, error) {
		return "", errors.New("websearch must go through the provider search model")
	})
	s.tools.Register(tools.TodoSpec(), tools.NewTodoRunner(s.todos))
	for name := range s.plugins {
		pluginName := strings.TrimPrefix(name, "plugin_")
		s.tools.Register(tools.PluginSpec(pluginName), func(context.Context, string) (string, error) {
			return "", errors.New("plugins must run through the policy gate")
		})
	}
}

// runCommandTool исполняет команду, запрошенную моделью через
// run_command. Путь ровно тот же, что и у обычного ответа модели:
// политика безопасности, allowlist, подтверждение, аудит.
func (s *session) runCommandTool(ctx context.Context, call llm.ToolCall, out io.Writer) string {
	var args tools.RunCommandArgs
	if err := call.DecodeArgs(&args); err != nil {
		return tools.EncodeResult(tools.Result{OK: false, Error: "invalid arguments: " + err.Error()})
	}
	command := strings.TrimSpace(args.Command)
	if command == "" {
		return tools.EncodeResult(tools.Result{OK: false, Error: "command is required"})
	}

	if err := s.runCommandAllowed(); err != nil {
		return tools.EncodeResult(tools.Result{OK: false, Error: err.Error()})
	}

	dec := policy.Evaluate(command, prompt.RiskMedium, s.cfg.DangerPatterns, s.cfg.SuspiciousPatterns)
	if dec.Allowed && allowlisted(command, s.cfg.Allowlist) {
		dec.Risk = prompt.RiskLow
	}
	if !dec.Allowed {
		s.audit(command, "tool", dec, executor.Result{})
		return tools.EncodeResult(tools.Result{
			OK:    false,
			Error: "blocked by security policy: " + dec.Reason,
		})
	}

	if dec.Risk != prompt.RiskLow && !s.autoYes {
		if s.approver != nil {
			ans := s.approver.Approve(ctx, approvalRequest{
				Kind: approvalCommand, Text: command, Risk: dec.Risk, Reason: dec.Reason,
			})
			if ans.Err != nil {
				return tools.EncodeResult(tools.Result{OK: false, Error: ans.Err.Error()})
			}
			if !ans.OK {
				return tools.EncodeResult(tools.Result{OK: false, Error: "user declined to run the command"})
			}
		} else {
			// Без TUI-диалога подтверждение читается из строки ввода; если её
			// нет, команда возвращается модели в JSON вместо тихого отказа.
			if s.input == nil {
				return tools.EncodeResult(tools.Result{
					OK:    false,
					Error: "confirmation is required, but dmsh is running interactively: return this command in your JSON answer instead",
				})
			}
			ok, err := s.confirmOK(out, "execute tool command?")
			if err != nil {
				return tools.EncodeResult(tools.Result{OK: false, Error: err.Error()})
			}
			if !ok {
				return tools.EncodeResult(tools.Result{OK: false, Error: "user declined to run the command"})
			}
		}
	}

	res := executor.RunLimited(ctx, s.cfg.Shell, command, commandLimits(&s.cfg))
	s.addRecentAndHistory(command, "tool")
	s.audit(command, "tool", dec, res)

	content := res.Stdout
	if res.Stderr != "" {
		content += "\n[stderr]\n" + res.Stderr
	}
	if content == "" && res.Err != nil {
		content = res.Err.Error()
	}
	ok := res.ExitCode == 0 && res.Err == nil
	if res.TimedOut {
		content += "\n[command timed out]"
		ok = false
	}
	if res.OutputLimited {
		content += "\n[output truncated]"
	}
	return tools.EncodeResult(tools.Result{
		OK:       ok,
		Content:  content,
		ExitCode: res.ExitCode,
	})
}

// runPluginTool runs an allowlisted dmsh-* helper. It goes through the same
// gates as run_command: mode/dry-run, policy, confirmation, audit. Arguments
// are passed as argv to exec, never through a shell.
func (s *session) runPluginTool(ctx context.Context, call llm.ToolCall, out io.Writer) string {
	plugin, ok := s.plugins[call.Name]
	if !ok {
		return tools.EncodeResult(tools.Result{OK: false, Error: "plugin is not allowlisted: " + call.Name})
	}
	var args tools.PluginArgs
	if err := call.DecodeArgs(&args); err != nil {
		return tools.EncodeResult(tools.Result{OK: false, Error: "invalid arguments: " + err.Error()})
	}
	argv, err := tools.SplitArgs(args.Args)
	if err != nil {
		return tools.EncodeResult(tools.Result{OK: false, Error: err.Error()})
	}
	if err := s.runCommandAllowed(); err != nil {
		return tools.EncodeResult(tools.Result{OK: false, Error: err.Error()})
	}

	display := tools.PluginPrefix + plugin.Name
	if len(argv) > 0 {
		display += " " + args.Args
	}
	dec := policy.Evaluate(display, prompt.RiskMedium, s.cfg.DangerPatterns, s.cfg.SuspiciousPatterns)
	if dec.Allowed && allowlisted(display, s.cfg.Allowlist) {
		dec.Risk = prompt.RiskLow
	}
	if !dec.Allowed {
		s.audit(display, "tool", dec, executor.Result{})
		return tools.EncodeResult(tools.Result{
			OK:    false,
			Error: "blocked by security policy: " + dec.Reason,
		})
	}
	if dec.Risk != prompt.RiskLow && !s.autoYes {
		if s.approver != nil {
			ans := s.approver.Approve(ctx, approvalRequest{
				Kind: approvalPlugin, Text: display, Risk: dec.Risk, Reason: dec.Reason,
			})
			if ans.Err != nil {
				return tools.EncodeResult(tools.Result{OK: false, Error: ans.Err.Error()})
			}
			if !ans.OK {
				return tools.EncodeResult(tools.Result{OK: false, Error: "user declined to run the plugin"})
			}
		} else {
			if s.input == nil {
				return tools.EncodeResult(tools.Result{
					OK:    false,
					Error: "plugin confirmation is required, but dmsh is running interactively: return this call in your JSON answer instead",
				})
			}
			ok, cerr := s.confirmOK(out, "run plugin "+display+"?")
			if cerr != nil {
				return tools.EncodeResult(tools.Result{OK: false, Error: cerr.Error()})
			}
			if !ok {
				return tools.EncodeResult(tools.Result{OK: false, Error: "user declined to run the plugin"})
			}
		}
	}

	res := executor.RunBinary(ctx, plugin.Path, argv...)
	s.addRecentAndHistory(display, "tool")
	s.audit(display, "tool", dec, res)
	content := res.Stdout
	if res.Stderr != "" {
		content += "\n[stderr]\n" + res.Stderr
	}
	if content == "" && res.Err != nil {
		content = res.Err.Error()
	}
	return tools.EncodeResult(tools.Result{
		OK:       res.ExitCode == 0 && res.Err == nil,
		Content:  content,
		ExitCode: res.ExitCode,
	})
}
