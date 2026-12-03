# Changelog

All notable changes to this project should be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project aims to follow [Conventional Commits](https://www.conventionalcommits.org/) for commit messages.

## [Unreleased]

### Fixed
- Keyboard shortcuts no longer depend on the active layout: the key is matched by its PC-101 position, so `Ctrl+З` opens the palette like `Ctrl+P`, `Alt+К` retries like `Alt+R`, and `н`/`т` answer the confirmation window like `y`/`n`. Terminal mode sends the control byte (`Ctrl+С` = `0x03`) instead of the layout's letter.

## [0.7.0] - 2026-12-03

### Added
- The system prompt carries the working directory's top-level entries (`prompt.Context.DirEntries`) and a tool-workflow block ("use a tool only for a fact this request needs, never to look around; stop after two failures"); the listing removes the most common first call, `list_dir .`.
- TUI visual pass: truecolor palette with semantic roles (`theme.go`), `❯` prompt and user turns, `◆` agent lines, full-width separators, `ready to run` blocks instead of `=== ... ===`, `✓/✗` command results, rounded modal frames with accent titles capped at 88 columns, a welcome screen on an empty session, and a status line whose hints shrink instead of being cut mid-word. `NO_COLOR`, `DMSH_PLAIN=1` and `TERM=dumb` keep the plain-text output.
- MCP client (`internal/mcp`): stdio JSON-RPC, `initialize` → `tools/list` → `tools/call`, timeouts and process-tree shutdown. Servers run only from `mcp_allowlist`; tools appear as `mcp_<server>_<tool>`, are marked untrusted in the prompt, refused in help mode and dry-run, confirmed, audited with `source: mcp`, and never dropped below medium risk (`readOnlyHint`); unannotated tools are high risk. `dmsh mcp list [--probe] [--json]` and `/mcp` show the state; no HTTP transport, resources, prompts or auto-install.
- `cmd/covergate` and a `coverage` CI job: total statement coverage below 65% fails the build (`make cover-check`, `COVER_MIN` overrides). Local run: 70.4%.
- End-to-end tool-loop test (`TestToolLoopAuditsAllowedAndBlockedCommands`): a model tool call goes through policy, the executor and the audit log, and both the allowed and the blocked command land in the audit file with the right decision.
- Plugin manifests: a `dmsh-<name>.json` sidecar declares the tool schema (`parameters`), `positional` arguments, `description` and `capabilities`; typed arguments are validated and mapped to argv without a shell, and capabilities can only raise the call risk. `dmsh plugin list` and the TUI `/plugins` window show discovered plugins, manifest state and capabilities. Plugins without a manifest keep the legacy `args` string.
- MCP-client evaluation (`doc/mcp_evaluation.md`): recommended to defer until v1.0, starting with stdio, an allowlist and read-only tools.
- `/plan resume`: persisted plan (`<session>.plan.json`) restores open steps and runs them; `/plan run` unchanged.
- `internal/rag` SQLite FTS5 full-text indexing with `bm25` ranking; lexical fallback when FTS5 is unavailable; top-k relevant docs auto-injected into the system prompt (`prompt.Context.Docs`, `session.ragContext`), marked untrusted.
- Context budgeting: `RecentTurns` trimmed by approximate token budget from `ctx_size`/`max_tokens`; `/context` shows budget and token usage; `/compact` summarizes conversation into one compact turn.
- Optional `steps` array in the JSON contract: ordered shell commands for multi-step requests; `command` may be omitted; executed one at a time through the same policy/confirmation/audit path; `/plan` and `dmsh plan` accept `steps`.
- `write_file`, `edit_file` and `apply_patch` (unified diff; `apply_patch` also supports multi-file `--- a/file`/`+++ b/file` sections, verified before any write) tools: sandboxed to allowed roots, `.git`/symlink refusal, atomic writes, exact search/replace with `replace_all`, diff preview in the confirmation modal, policy/audit, dry-run refusal, in-memory undo with `/undo`.
- Local GGUF models in a `-tags llama` build now implement `ToolEngine`: full chat history is applied through the model chat template, and tool calls are emitted as JSON constrained by a GBNF grammar (`internal/llm/local_tool.go`); plain answers keep the same JSON contract.
- TUI tool approvals: `run_command`, plugins and `ask` now open a modal from the tool loop and resume with the user's answer instead of returning a refusal to the model.
- Per-command timeouts and output caps (`command_timeout_sec`, `max_output_bytes`): model-run commands are stopped on limit, the user sees a notice, and timed-out commands are not auto-corrected.
- Policy now derives a risk floor from the command itself; a model-supplied `risk_level: low` can no longer downgrade mutating or network commands.

### Fixed
- The tool loop no longer spins: an identical tool call is refused without executing, a third repeat or three failures in a row end the tool phase, and the model gets one tool-free turn to answer instead of a "tool call limit reached" error. Each call now shows its target, the model's stated reason and a one-line result (entries, lines read, the first meaningful error line) in the transcript.
- Dry-run hides `run_command`, the file-writing tools, plugins and MCP tools from the schemas, the same way help mode always did: a tool the model can see gets called, and a call that can never succeed only burns steps.
- `run_command`'s `reason` is now actually surfaced, and `list_dir` output is compact (name plus human size, no timestamps), so a 200-entry listing no longer eats the model's context.
- A command already run through `run_command` in the same turn is not executed again when the final JSON repeats it; the next request clears the set.
- Policy and the allowlist now judge the script the shell will actually run (`executor.Script`), not the wrapper: `pwsh -Command "rm -rf build"` with `pwsh` allowlisted used to drop to low risk and run without confirmation. Both forms are evaluated and the stricter decision wins.
- The debug log and its directory are created owner-only (0600/0700); previously the directory was world-readable (0755).
- Builtin commands (`cd`, `pwd`, `which`, ...) are now written to the audit log with `source: builtin`; they run in-process and previously left no trail.
- `websearch` output is now labelled as model-generated with unverified URLs; lines without a well-formed http(s) URL are omitted and counted instead of looking like fetched results.
- `/export last > file` writes the command with owner-only permissions (0600) instead of 0644.
- `ask` and `run` one-shot modes now have their own system-prompt blocks; previously they fell through to no mode block at all.
- Windows: a cancelled or timed-out command is killed as a whole process tree (Toolhelp snapshot instead of spawning `taskkill.exe`, which cost seconds on a cold runner); the timeout tests no longer measure process start-up.
- File sandbox: `write_file`/`edit_file`/`apply_patch` resolve the nearest existing parent of a not-yet-created path, so a new file under an 8.3 short path (`RUNNER~1`) or behind a symlink is judged by its real location.
- Command timeouts now stop the whole process tree: `exec.CommandContext` killed only the shell, while its child kept the inherited pipe open and `Wait` blocked until that child exited (CI: `TestRunLimitedTimesOut`, `TestRunLimitedCapsOutput`). A bounded `WaitDelay` also covers descendants that leave the process group.
- TUI confirmation: `Enter` cancels as documented (only `y` runs; mouse buttons are explicit). The modal default cursor now sits on "cancel".
- Race in session statistics: auto-correction counter is now updated through the session mutex.
- Updated the documented Go requirement to 1.26+.

## [0.6.0] - 2026-11-24

### Added
- `--debug` / `--debug-file` options for redacted debug logging (request timings, provider/tool diagnostics).
- Extended session statistics (`/stats`): request errors, tool steps, TTFT, request/stream timing and stream counters.
- Config schema versioning with version-dispatch migrations (`config_version`): legacy `proxy_url` is normalized on load and future versions are rejected explicitly.
- Unified CLI error hint/kind/exit-code classification helpers for more consistent diagnostics.
- Centralized secret redaction utilities used for audit/history and diagnostics paths.
- Project documentation: `CONTRIBUTING.md`, `SECURITY.md`, `docs/architecture.md`.
- Release integrity gate: every release now ships verified `SHA256SUMS`, a GPG signature (`SHA256SUMS.asc`) and a CycloneDX SBOM; the publish step fails without them. Reproducible stub build via `make build-stub-repro`.
- Shared diagnostics wording (`internal/diag`) used by both provider errors and CLI hints, so one cause has one phrase.
- Plan mode: `/plan <request>` and `dmsh plan <request>` generate a reviewed checklist in `todo`; `/plan run` / `dmsh plan --run` execute the open steps through the normal policy/confirmation/audit path.
- `dmsh session rename <old> <new>` for named sessions (including the default one), with overwrite protection.
- Feedback hints are now English, matching the rest of the interface; Russian stderr is still recognized as input.
- Local documentation search: `dmsh doc <query>` and TUI `/doc` index Markdown guides into SQLite and return chunks with `file:line` references.
- Plugin support: allowlisted `dmsh-*` executables in `PATH` appear as `plugin_*` tools, with argv-only execution and the same policy/confirmation/audit gates as `run_command`.
- Restored the documented `dmsh repl` command; it now starts the TUI instead of being parsed as a one-shot query.
- `make checksums` / `make release-artifacts` are now cross-platform via `cmd/genhashes` (no dependence on `sha256sum` or a specific PowerShell version).
- `make fmt-check` target that fails when any Go file is not gofmt-clean.

### Changed
- TUI and session internals refactored into smaller modules for maintainability (`tui_*`, `session_*`); no source or test file is now over 600 lines.
- Doctor diagnostics enriched with hints and redacted sensitive details while preserving JSON check output.
- CLI/provider error hints improved for missing model/build, proxy issues, auth failures, Ollama availability, and network errors.
- Go sources normalized to LF line endings via `.gitattributes`; no CRLF churn in diffs on Windows.

### Fixed
- Ctrl+W / Alt+Backspace now actually deletes the previous word in the TUI input; the old helper rebuilt the same slice.
- `/alias` entries now expand before the prompt in one-shot and TUI requests; removed unreachable `/retry` state from the line-based handler and fixed the stale `--session` help.
- Aligned README and REPL help with the safe dry-run default; the refusal message now points to `--dry-run=false` and first runs get a one-time notice about the compatibility flag.
- Redacted secrets in provider notices, setup/model screens and download output; URL credentials are masked at the endpoint source.
- Prevented configured secrets and URL credentials from being persisted in history/audit entries.
- Redacted credentials in proxy-related error messages and doctor details.
- Cobra's Windows "mousetrap" splash text no longer appears when dmsh is launched by double-clicking the executable or from a shortcut.
- Config and session tests now isolate `HOME` alongside `XDG_CONFIG_HOME`/`AppData`, so they pass on macOS where `os.UserConfigDir()` ignores `XDG_CONFIG_HOME`.
- Staticcheck findings resolved: a dead store in the wrap cache, De Morgan rewrite in RAG term splitting, and a tagged switch in plugin argument splitting.

## [0.8.x] - recent work (summary)

### Added
- Model management improvements (verify/remove/prune, catalog handling), transcript search/copy in TUI, shell completions, and CLI JSON output modes for key commands.
- Provider/setup improvements, proxy settings plumbing, and doctor diagnostics.

### Changed
- TUI rendering/performance and interaction improvements (modal flows, action bar behavior, mouse toggle, command handling refinements).

### Fixed
- Background command/output handling in TUI, command wrapping/truncation issues, and platform-specific test/build stability fixes.

> Note: This changelog is being normalized; older historical entries may be incomplete. See git history for detailed per-commit changes.
