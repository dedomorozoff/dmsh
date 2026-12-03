# План улучшения dmsh (второй цикл)

Состояние на 2026-12-01, ветка `main`, последний коммит `c200324`
(v0.6.0 + release signing key). План составлен по факческой проверке дерева,
а не по README. Предыдущий `doc/improvement_plan.md` считать закрытым: все его
пункты, включая цели v1.0, отмечены выполненными.

Проверено перед составлением (Windows, Go 1.26):

```powershell
go build ./...
go vet ./...
go test ./... -count=1
```

Всё зелёное. Значит улучшать надо не «ещё одну команду», а архитектурные
дыры, которые мешают dmsh быть лучшим AI-шеллом.

## 1. Диагноз (по коду)

| # | Проблема | Где подтверждается |
|---|----------|--------------------|
| 1 | `ToolEngine` реализован только у удалённого OpenAI-движка; локальный GGUF умеет лишь `Generate`/`Stream` с жёсткой парой system+user | `internal/llm/openai.go:291`, `internal/llm/engine_cgo.go:250-296` |
| 2 | Модель может читать файлы, но не может их создавать/править: любой edit — однострочный shell-код без diff и отката | `internal/tools/tools.go:88-94` |
| 3 | В TUI (основной UI) `run_command` и `ask` среднего риска **отказываются** и возвращаются модели как JSON; `openConfirm` завязан на `prompt.Response` | `internal/cli/toolcall.go:166-182,402-419`, `internal/cli/confirm.go:118` |
| 4 | Команды не ограничены по времени и выводу: весь stdout/stderr буферизуется, таймаута нет | `internal/executor/executor.go:63-95` |
| 5 | Основной путь доверяет `risk_level` модели: `"low"` на деструктивной команде даёт автозапуск при `--dry-run=false` | `internal/cli/run.go:103`, `internal/policy/policy.go:134` |
| 6 | Контекст — 5 последних пар без бюджета; RAG доступен только через `/doc` и ищет полным перебором таблицы | `internal/cli/session_history.go:150-159`, `internal/rag/rag.go:174-235` |
| 7 | Контракт запрещает многострочные команды, всё лепится через `&&` | `internal/prompt/prompt.go:53` |
| 8 | Плагины — имя + строка аргументов, без схемы и манифеста | `internal/tools/plugins.go` |

## 2. Приоритеты и треки

### P0 — «Агент работает в TUI» (v0.7, 3–4 дня)

- Обобщить `openConfirm`: не `prompt.Response`, а `pendingAction`
  (command / tool call / plugin / file patch) + callback с решением.
- Дать `runCommandTool` и `runAskTool` мост в TUI: приостановить цикл →
  модалка → возобновить с ответом. Политику и dry-run не ослаблять: меняется
  только способ спросить пользователя.
- Новую модалку добавить в `modalCases()` в `modal_test.go`.

**DoD:** полный цикл «запрос → модель → tool → подтверждение → результат →
финальный JSON» проходит в REPL без фразы «return this command in your JSON
answer instead».

### P0 — «Ресурсы под контролем» (v0.7, 3 дня)

- `config`: `command_timeout_sec`, `max_output_bytes`, безопасные дефолты.
- `executor.RunLimited`: `context.WithTimeout`, потоковый лимит вывода с
  kill процесса (на Windows — дерево процессов), структурированный результат
  `timed_out`.
- Аудит причины отказа/таймаута; тесты на `sleep` и бесконечный вывод.

**DoD:** никакая команда модели не может вешать dmsh или съесть память;
`go test -race ./...` зелёный.

### P0 — «Риск не доверяем модели» (v0.7, 2 дня)

- `policy.Evaluate` классифицирует риск по самой команде; `resp.Risk` — только
  повышающий hint, никогда не понижающий.
- Любая мутация вне разрешённого workspace или работа с сетью — минимум
  `medium` → подтверждение.
- Корпус обходов ≥ 40 кейсов, включая обход через `risk_level: low`.

**DoD:** тест «деструктивная команда с `low` → confirm/blocked».

### P1 — «Модель умеет редактировать файлы» (v0.8, 5 дней)

- Инструменты `write_file`, `edit_file` (search/replace): схемы в
  `internal/tools`, побочные эффекты в `internal/cli/fileedit.go`, тот же
  `Registry.Restrict`, что у `read_file`.
- Атомарная запись через `internal/fsutil`, backup + стек undo, `/undo` и
  `dmsh undo`.
- Diff в окне подтверждения (после P0-моста).

**DoD:** модель создаёт/правит файл в workspace; пользователь видит diff до
применения и может откатить; вне root — отказ с объяснением.

### P1 — «Локальная модель — первоклассная» (v0.8/v0.9, 7 дней)

- Расширить `llm.Engine`/`ToolEngine`: `Chat(ctx, []Message, tools, …)` для
  локального движка.
- GBNF-грамматика llama.cpp под JSON tool-call + chat template с полной
  историей сообщений вместо пары system+user.
- Сохранить совместимость stub-сборки и `Engine` (`Generate`/`Stream` остаются);
  проверить lifecycle `New`/`Generate`/`Close` и отмену.

**DoD:** один tool loop работает на `local`, `ollama`, `pollinations`.

### P1 — «Многошаговые планы как контракт» (v0.8, 3 дня)

- Опциональное поле `steps: []string` в JSON-контракт; `command` остаётся для
  совместимости; `intent=run_command` без `command` валиден при непустых
  `steps`. По правилу `AGENTS.md` — парсер, валидация и тесты вместе.
- Шаги исполняются по одному через `runCommandWithCorrection`; `/plan` и
  `dmsh plan` переходят на этот же механизм.
- `/plan resume` после перезапуска сессии.

### P2 — «Контекст и память» (v0.9, 6 дней)

- Context manager: бюджет токенов, приоритет (последние turns → tool-результаты
  → факты сессии → RAG), `/context`, `/compact`.
- RAG: SQLite FTS5/BM25 вместо полного перебора, индекс кода и пользовательских
  доков, embedding-hook, автоподмешивание топ-chunks в промпт. Контент доков
  помечать как недоверенный (prompt injection).

**DoD:** длинная сессия не деградирует после 5–10 шагов; `/context` показывает,
что именно ушло в модель.

### P3 — «Экосистема» (v1.0)

- Манифест плагина с JSON-схемой инструмента (`dmsh-plugin.<name>`: argv-типы,
  capabilities), `/plugins`, `dmsh plugin list`.
- MCP-client как источник tools — отдельная оценка, не тащить в v0.8.

## 3. Спринты

| Спринт | Треки | Версия |
|--------|-------|--------|
| S1 (2 нед.) | TUI-подтверждение + лимиты + риск | v0.7 |
| S2 (2 нед.) | File tools + undo, multi-step `steps` | v0.8 |
| S3 (2 нед.) | Local ToolEngine (GBNF, история) | v0.8/v0.9 |
| S4 (2 нед.) | Context/RAG | v0.9 |
| S5 | Плагины-манифесты, MCP-оценка | v1.0 |

Оценки — в человеко-днях для одного разработчика.

## 4. KPI / definition of done

- 0 команд без ограничения по времени и выводу.
- Tool loop работает у всех трёх провайдеров (`local`, `ollama`, `pollinations`).
- ≥ 40 кейсов в корпусе обходов политики.
- Покрытие не ниже текущего; `-race` и 3-ОС матрица зелёные.
- Ни одного файла > 600 строк (KPI предыдущего плана держим).

## 5. Риски

- GBNF-грамматика капризна у разных локальных моделей — нужен fallback на
  обычный JSON-парсинг.
- Regex-denylist не является границей безопасности: упор на классификацию
  риска и подтверждение.
- Undo неоднозначен для shell-команд: откатывать только файловые инструменты.
- RAG-контент — потенциальный вектор prompt injection.
- Ужесточение классификации может заблокировать легитимные мутации: только
  `medium` + подтверждение, не жёсткий блок.

## 6. Порядок работы

Начат трек P0. Пункты внутри P0 идут в порядке: риск → лимиты → мост
подтверждения в TUI (каждый шаг — отдельный PR с тестами).

## 7. Дополнительные находки (глубокий аудит 2026-12-01)

- **Enter в окне подтверждения выполнял команду**, хотя README, комментарий
  и название теста обещали отмену. Исправлено в P0: Enter отменяет, `y` запускает.
- **Гонка статистики:** `s.stats.ErrorsFix++` в `repl.go:286` без `mu` — есть
  готовый хелпер `addFixNote()`; заменить вызов.
- **Потеря токенов стрима:** `waitForToken` (`tui_exec.go:416–425`) может
  выбросить уже буферизованные токены, когда `doneCh` готов; `tuiWriter`
  дропает токены при переполнении канала.
- **Политика проверяет строку до `unwrapShellCommand`**, а исполняет после
  (`executor.go:29`) — семантики проверяемой и исполняемой строки расходятся.
  Исправлено: `executor.Script` — единственная точка снятия обёртки, политика
  и allowlist судят именно её, а решение берётся строже из двух форм.
- **Слишком широкие корни файловых инструментов:** CWD + весь home + tmp
  (включая `~/.ssh`, `~/.aws`); нужен список подкаталогов и запрет спецфайлов.
- **Аудит не пишет builtin-команды** (`cd`, `clear`, `which`), а `/export last > file`
  и debug-каталог создаются с правами 0644/0755.
- **Режимы `ask`/`run` не доходят до промпта:** `askWithFollowUp` передаёт их,
  а `prompt.BuildSystem` обрабатывает только `ai/help/shell`.
- **`websearch` — генерация через search-модель, а не поисковый API**; нужно
  честно подписывать результаты и проверять URL.
- **CGO-движок почти без тестов** (один тест с `DMSH_TEST_MODEL`), нет e2e
  «модель → JSON → tool → политика → аудит», нет coverage-gate в CI.
- **README и docs** расходились по Go-версии и Enter; Go исправлен на 1.26+.

Приоритет дополнительных находок: гонка `ErrorsFix` и потеря токенов — в P0;
остальное — распределить по базовым трекам P1/P2.

## 8. Прогресс

Выполнено в первом шаге P0 (все тесты `go test ./... -count=1` зелёные):

- [x] `policy.Evaluate` вычисляет риск-флор по команде; модель не может
      понизить его до low (`internal/policy/policy.go`, тесты в `policy_test.go`
      и `internal/cli/run_policy_test.go`).
- [x] `executor.RunLimited` с таймаутом и капом вывода; настроены дефолты
      120 с / 1 МиБ, ключи `config set command-timeout/max-output`, осознанный
      отказ от автокоррекции при таймауте. Тесты — `executor_test.go`,
      `run_policy_test.go`, `config_test.go`.
- [x] Enter в окне подтверждения отменяет, `y` выполняет; обновлены метки,
      тесты и CHANGELOG.
- [x] Гонка `ErrorsFix` в `runCommandWithCorrection`: инкремент заменён на
      `addFixNote()`; регрессионный тест под `-race` в `run_policy_test.go`.

- [x] Мост подтверждения/вопросов из tool-цикла в TUI: `toolApprover` шлёт
      `toolApprovalMsg` через `Program.Send`, модалка отвечает в канал, цикл
      продолжается. Правила в `AGENTS.md` и README обновлены. Тесты —
      `approval_test.go`, новая модалка добавлена в `modalCases()`.

## 9. Локальный ToolEngine (закрыт 2026-12-02)

- `cgoEngine` реализует `ToolEngine.Chat` (`internal/llm/engine_cgo.go`,
  сборка `-tags llama`); `stubEngine` — намеренно не.
- `internal/llm/local_tool.go` (чистый Go, тесты без CGO): протокол
  `{"tool_call":{"name":...,"arguments":{...}}}`, парсер с tolerance,
  подсказка для модели, сборка истории (tool-результаты как user-сообщения с
  меткой, assistant tool_calls как JSON), GBNF-грамматика JSON-объекта.
- Полная история через `llama_chat_apply_template` с откатом ChatML;
  грамматический sampler `llama_sampler_init_grammar` перед temp/dist.
- Сборка: `go build -tags llama ./...` компилирует; линковка тестов/бинаря
  требует собранных `libllama.a`/`ggml*.a` (`make llama`), smoke-тест модели —
  `DMSH_TEST_MODEL` без модели пропускается.

## 10. Прогресс 2026-12-03: P3 и хвосты §7

Проверено на Windows: `go build ./...`, `go vet ./...`, `go test ./... -count=1`
зелёные.

- [x] **P3, манифесты плагинов.** Sidecar `dmsh-<name>.json` рядом с
      исполнителем: `schema_version`, `name`, `description`, JSON-схема
      `parameters`, `positional`, `capabilities` (`read_only`, `network`,
      `mutating`). Аргументы валидируются (обязательные, типы, enum, лишние
      ключи) и превращаются в argv без шелла; `positional` — голые слова,
      остальное — `--flag value` (bool только при true, массивы повторяют
      флаг). Capabilities могут только повышать риск. Битый манифест не
      показывается модели, но виден в списке. Плагины без манифеста
      сохраняют legacy-схему `args`. Тесты — `internal/tools/plugins_test.go`,
      `internal/cli/plugin_test.go`.
- [x] `/plugins` — окно TUI со списком плагинов, состоянием манифеста,
      capabilities и путём; добавлено в `modalCases()`. `dmsh plugin list
      [--json]` — тот же список в CLI.
- [x] **Потеря токенов стрима.** `waitForToken` при готовом `done` вычитывает
      буфер `tokenCh`, а нефинальный буфер `tuiWriter` едет в `tail`
      завершения; транскрипт получает весь текст. Тесты —
      `TestFinishStreamDrainsBufferedTokens`, `TestStreamedTokensReachTranscriptWhenDoneIsReady`.
- [x] **Песочница файловых инструментов.** Внутри разрешённых корней
      запрещены credential-каталоги (`.ssh`, `.aws`, `.gnupg`, `.kube`,
      `.docker`, `.config/gh`, `.config/gcloud`, keyrings и т.п.), а также
      устройства и DOS-имена (`CON`, `NUL`, `COM1-9`, `\\\\.\\`, `/dev/*`,
      не-regular файлы). Центральная точка — `Registry.checkPath`, поэтому
      правило действует и для write/edit/apply_patch. Тесты —
      `sandbox_test.go`, `sandbox_unix_test.go`.
- [x] `/export last > file` пишет файл с правами 0600 (команда может нести
      токен); тест `TestExportFileIsPrivate`.
- [x] `ask`/`run` — отдельные блоки системного промпта; раньше режимы
      доходили только строкой `Current mode` без инструкций. Тест —
      `TestBuildSystemAskAndRunModes`.
- [x] `websearch` честно подписан: результаты сгенерированы search-моделью,
      URL не загружались; строки без корректного http(s)-URL отбрасываются
      со счётчиком. Тесты — `TestWebSearchLabelsGeneratedResults`,
      `TestHasValidResultURL`.

Осталось по плану:

- [x] MCP-client — оценка (P3): `doc/mcp_evaluation.md`; решение — отложить
      до v1.0, начинать со stdio + allowlist + read-only, без автоустановки.
- [x] Аудит builtin-команд (`cd`, `pwd`, `clear`, `which`): `session.auditBuiltin`
      пишет их с `source: builtin`.
- [x] CGO e2e «модель → JSON → tool → политика → аудит» и coverage-gate в CI —
      закрыто в §11.

## 11. Прогресс 2026-12-03: e2e-контур, coverage-gate и хвост §7

Проверено на Windows: `go build ./...`, `go build -tags llama ./...`,
`go vet ./...`, `go test ./... -count=1`, `go test -race ./... -count=1` зелёные.

- [x] **Coverage-gate.** `cmd/covergate` читает профиль `go test
      -coverprofile`, падает ниже порога (по умолчанию 65%). В CI — отдельная
      джоба `coverage`; локально — `make cover-check` (`COVER_MIN` меняет
      порог). Текущее покрытие — 70.2% (7004/9971). Тесты — `cmd/covergate`.
- [x] **E2e «модель → JSON → tool → политика → аудит».**
      `TestToolLoopAuditsAllowedAndBlockedCommands`: два tool-вызова от
      модели (разрешённый `echo` и запрещённый `rm -rf /`) проходят через
      политику и исполнитель, обе записи попадают в audit-файл с верным
      решением, финальный ответ разбирается как JSON-контракт. CGO не нужен:
      движок за интерфейсом `llm.Engine`, поэтому тест идёт в stub-сборке.
      Сборка `-tags llama` проверяется отдельно (компиляция) — линковку
      с `libllama.a` по-прежнему делает `make llama`.
- [x] **Хвост §7: политика и allowlist судят исполняемую строку.**
      `executor.Script` снимает лишнюю обёртку той же оболочки; `commandPolicy`
      оценивает и сырую строку, и скрипт, беря строгое решение;
      `allowlistedScript` больше не даёт `pwsh` в allowlist
      авто-подтверждать `pwsh -Command "rm -rf build"`. Тесты —
      `command_policy_test.go`.

## 12. Прогресс 2026-12-03: MCP-клиент (первая версия)

Сделано по §4 `doc/mcp_evaluation.md`: предусловие (e2e-контур) закрыто в §11.

- [x] `internal/mcp`: stdio JSON-RPC (`initialize` → `tools/list` → `tools/call`),
      один ожидающий запрос, таймаут на каждый вызов, дерево процессов
      гасится через новый `executor.Stop`. Сервер запускается только из
      `mcp_allowlist`; `mcp_servers` без allowlist — только запись в конфиге.
- [x] Регистрация `mcp_<server>_<tool>`: схема из `inputSchema`, описание
      помечено как untrusted, коллизии с builtin отбрасываются с записью в
      debug-лог, в help-режиме инструменты не объявляются вообще.
- [x] Политика: `runMCPTool` — отказ в help и dry-run, риск medium только при
      `readOnlyHint`, иначе high; allowlist не понижает риск MCP-вызова;
      подтверждение через тот же `toolApprover`, аудит с `source: mcp`.
- [x] `dmsh mcp list [--json] [--probe]`, `/mcp` в REPL и TUI (текстовый
      статус, без отдельной модалки), `config set mcp_allowlist a,b`.
- [x] Тесты: `internal/mcp` (фейковый сервер — тот же тест-бинарь),
      `internal/cli/mcp_test.go` (allowlist, риск, dry-run, help, аудит,
      `--probe`), конфиг. Файлы пакета — меньше 300 строк.

За скоупом первой версии (сознательно): HTTP-транспорт и OAuth,
resources/prompts/sampling, автоустановка серверов, TUI-модалка `/mcp`.
Следующий кандидат — модалка по аналогии с `/plugins`, но она не блокирует
пользу: статус уже виден и в CLI, и в транскрипте.
