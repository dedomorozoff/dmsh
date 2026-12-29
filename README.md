# dmsh — Direct Model Shell

![GitHub Release](https://img.shields.io/github/v/release/dedomorozoff/dmsh)
[![Go Version](https://img.shields.io/github/go-mod/go-version/dedomorozoff/dmsh)](https://github.com/dedomorozoff/dmsh)
[![License](https://img.shields.io/github/license/dedomorozoff/dmsh)](https://github.com/dedomorozoff/dmsh/blob/main/LICENSE)
[![Last Commit](https://img.shields.io/github/last-commit/dedomorozoff/dmsh)](https://github.com/dedomorozoff/dmsh)
![GitHub Downloads (all assets, all releases)](https://img.shields.io/github/downloads/dedomorozoff/dmsh/total)

`dmsh` is a shell where you talk to your system in natural language.
A local LLM (GGUF via `llama.cpp`) is embedded directly into the binary
through CGO — no HTTP server, no external processes, no cloud.

It can also talk to a local [Ollama](https://ollama.ai) server, or to the
[Pollinations](https://pollinations.ai) text API. See
[Providers](#providers).

> Cross-platform: Linux, macOS, Windows.

## How it works

1. You type a request like `show all txt files in this dir`.
2. The model returns a strict JSON response (command + explanation + risk).
3. The safety policy layer checks the command (denylist + risk scoring:
   `rm -rf /`, `mkfs`, fork bombs, etc. are blocked outright;
   `sudo`, package changes, etc. require confirmation).
4. If approved, the command runs in your shell and the result is shown.

By default dmsh is in **dry-run** mode: AI-suggested commands are shown but
**not executed**. Pass `--dry-run=false` (or set `dry_run: false` in the
config) to let low-risk commands run automatically, as in earlier versions.

For an extra review layer, pass `--preview`: before execution dmsh shows the
command with its options highlighted and the risk level, then asks for an
explicit y/N confirmation.

## Install

### Packages

Grab a package from [GitHub Releases](https://github.com/dedomorozoff/dmsh/releases):

- `dmsh-<ver>-amd64.deb` — Debian/Ubuntu
- `dmsh-<ver>-1-x86_64.pkg.tar.zst` — Arch Linux (`sudo pacman -U <file>`)
- `dmsh-<ver>-linux-amd64.tar.gz` — generic Linux
- Windows and macOS archives are also attached.

### Arch Linux (from source)

```bash
make dist-arch   # builds the package from the current tree and installs it
```

### From source

```bash
git clone --recurse-submodules https://github.com/dedomorozoff/dmsh.git
cd dmsh
make llama       # build llama.cpp static libs (~10-15 min)
make build       # build bin/dmsh
```

Then install:

```bash
make install       # -> /usr/local/bin/dmsh + man pages (sudo if needed)
make install-user  # -> ~/.local/bin/dmsh, no sudo at all
make install-stub  # same, but without llama.cpp (fast build, remote providers only)
```

`PREFIX` changes the destination (`make install PREFIX=/opt/dmsh`), `DESTDIR`
stages the tree for packaging. On Windows use `powershell -ExecutionPolicy
Bypass -File install.ps1`.

Requirements: Go 1.26+, C/C++ toolchain, CMake, Git.

## Quick start

```bash
dmsh model          # interactive wizard: pick and download a GGUF model
dmsh repl           # start interactive mode
```

Or run one-off requests:

```bash
dmsh ask "how do I find big files?"   # explain only, nothing executes
dmsh run "list png files"             # suggest a command, execute after review
dmsh "show last 20 lines of syslog"   # bare query = one-shot run
cat error.log | dmsh "what's wrong here?"   # stdin is passed to the model
```

Point at a specific model with `--model /path/to/model.gguf`.

## Models

Bare `dmsh model` opens an interactive download wizard. Subcommands:

| Command | Description |
|---------|-------------|
| `dmsh model list` | recommended + downloaded models |
| `dmsh model download [<n>/name/url]` | download from list or direct .gguf URL |
| `dmsh model use <name>` | set downloaded model as default |
| `dmsh model path [name]` | print path to a downloaded model |
| `dmsh pull [...]` | shortcut for `model download` |

Recommended models: Qwopus3.5-9B-coder (Q3/Q4/Q5), Qwen3 4B/8B,
Qwen3 1.7B, Qwen2.5 1.5B/0.5B, Llama 3.2 1B. The wizard shows the RAM
each option needs next to its name; without an explicit choice dmsh
falls back to the smallest model (Qwen2.5 0.5B).

The same list is reachable without the CLI: `Ctrl+O` → local models, and
`Ctrl+P` → setup → `local gguf` → `Enter`. With nothing downloaded yet that
list is not empty — it shows the recommendations marked `not downloaded`, and
`Enter` fetches one, so picking the `local` provider never dead-ends in an
empty directory.

Config and models live under:

| OS | Path |
|----|------|
| Linux | `~/.config/dmsh/` (`config.json`, `models/`) |
| macOS | `~/Library/Application Support/dmsh/` |
| Windows | `%AppData%\dmsh\` |

History is stored alongside (`history.jsonl`). Every executed command is also
logged to `audit.jsonl` (timestamp, command, source, risk, policy decision,
exit code) for accountability. Set `resume_session: true` in the config to
persist the multi-turn dialogue context across restarts.

## Providers

Inference source is chosen by the `provider` setting:

| Provider | Behaviour |
|----------|-----------|
| `auto` (default) | local GGUF if one is found, otherwise a running Ollama server, otherwise Pollinations |
| `local` | local GGUF only; fails with a hint if none is present |
| `ollama` | local [Ollama](https://ollama.ai) server over its OpenAI-compatible endpoint; no API key |
| `pollinations` | Pollinations API; local models are ignored, an API key is optional (without one it answers anonymously from a smaller catalog) |

```bash
dmsh config set provider ollama           # a local Ollama server
dmsh --provider ollama --remote-model qwen3:8b "list big files"
dmsh --remote-base-url http://host:8080/v1 "..."   # any OpenAI-compatible endpoint
dmsh config set provider pollinations     # remote only
dmsh --provider auto "list big files"     # per-run override
dmsh --remote-model openai/gpt-5.4-nano "..."       # any model from the catalog
dmsh --search-model gemini-search "..."   # model behind the websearch tool
```

### Ollama

`ollama serve` listens on `http://127.0.0.1:11434`; dmsh talks to its
OpenAI-compatible `/v1` endpoint, so no key is involved and nothing leaves
the machine. The model defaults to `qwen2.5-coder` — pick another with
`--remote-model` (the name must match `ollama list`, tags included):

```bash
ollama pull qwen2.5-coder
dmsh --provider ollama "find *.go files changed last week"
```

If the server is not running or the model is not pulled, the error says
exactly which of the two it is. Tool calling needs a model that supports it
(`ollama list` shows capabilities).

### Choosing a model

`Ctrl+O` (or `/models` from the palette) opens the model menu. With a
remote provider it shows that provider's live catalog instead of local
files:

- the list is fetched from the provider's `/models` route (no key needed —
  both Pollinations and Ollama serve it openly) and sorted by id;
- typing filters it (`qwen`, `coder`, `5.4`), `Backspace` edits the filter,
  `Esc` clears the filter and closes the window;
- `Enter` switches the session to the chosen model and rebuilds the engine.
  The choice is session-only — `Ctrl+P` → setup → **apply** writes it to
  `config.json` (the same rule the local menu follows);
- if the fetch fails, the error stays on screen: an unreachable Ollama and a
  missing key look very different.

For Pollinations this is the practical way to pick a model from its catalog
of several hundred entries without copying names by hand.

### Pollinations

The endpoint follows the key. With one it is `https://gen.pollinations.ai/v1`:
the full catalog, model IDs like `publisher/model` (for example
`openai/gpt-5.4-nano`), list at <https://gen.pollinations.ai/models>. Without a
key dmsh uses the anonymous endpoint `https://text.pollinations.ai/openai`,
which answers without credentials from a smaller catalog (`openai-fast` and the
aliases it serves); its `/models` route is used to list them. A base URL set by
hand (`--remote-base-url`, `remote_base_url`) always wins over both.

A key is therefore optional — take one at
<https://enter.pollinations.ai/keys> when you want the full catalog. dmsh reads
it from the `POLLINATIONS_API_KEY` environment variable first, and only then
from `remote_api_key` in `config.json`, so the secret does not have to live on
disk at all:

```bash
export POLLINATIONS_API_KEY=sk_...
dmsh --provider pollinations "list big files"
```

A session that runs anonymously says so at startup, endpoint included. A
session whose endpoint needs a key but has none — that is, a host set by hand —
shows `key:none` in the status line next to `proxy:off`, and a click on it (or
`Ctrl+P` → setup) opens the window where the key is entered; the first failed
request repeats the variable name and the page where the key is issued. The key
itself is never printed — only its source (`dmsh /model`, `Ctrl+P` → setup).

With `provider=auto` the choice happens once, at session start, and is reported
in the output: a local GGUF, otherwise an Ollama server that answers on
`127.0.0.1:11434` with at least one model, otherwise Pollinations (anonymously
when there is no key). A local model that fails to load is never silently
replaced.

`/model` (REPL) shows the active provider, model and endpoint. In the TUI,
`Ctrl+P` → **setup** opens the same choice as a window: provider (`auto`,
`local`, `ollama`, `pollinations`), remote model, local GGUF, endpoint and
API key. `←/→` switches the provider, `Enter` on a model row opens that
provider's own list — Ollama's installed models, the Pollinations catalog, or
the local ones: the `.gguf` files in the models directory followed by the
recommended models that are not downloaded yet, where `Enter` starts the
download (progress in the same window, `Esc` cancels and keeps the list) and
the finished file lands in the `local gguf` row — and `Ctrl+E` types a name or
path by hand (a typed name the catalog lacks is accepted as is). **Apply**
rebuilds the engine for this session and writes `config.json`; a failed
switch keeps the engine that was already working. Rows that do not apply to
the chosen provider say so and are not editable (`local gguf` with a remote
provider, `api key` with Ollama), switching the provider drops the previous
provider's default model instead of sending `qwen2.5-coder` to Pollinations,
and an **apply** that points at an endpoint which needs a key without one is
marked as a warning rather than a success. The status line shows
`proxy:on` / `proxy:off`, so it is visible before the first connection error
rather than after it.

## Proxy

Every outgoing request — LLM API, `websearch`, GGUF download — goes through
one proxy setting, chosen by `proxy_mode`:

| Mode | Behaviour |
|------|-----------|
| `auto` (default) | `HTTPS_PROXY` / `HTTP_PROXY` / `ALL_PROXY` / `NO_PROXY` from the environment, direct connection if unset |
| `off` | always direct, environment variables ignored |
| `custom` | the address from `proxy_proto` + `proxy_host` + `proxy_port` + `proxy_user` + `proxy_password` |

`proxy_proto` is `http`, `https`, `socks5` or `socks5h` (`socks5h` resolves
the host name at the proxy, so the local DNS is not needed at all). The port
is left to the protocol default when `proxy_port` is `0`.

`no_proxy` lists hosts that bypass the proxy, comma-separated: `localhost`,
`127.0.0.1`, `api.example.com:8443`, `.corp.example` (host and subdomains),
`10.0.0.0/8`.

```bash
# whole address at once — the same fields, filled from one string
dmsh --proxy socks5://127.0.0.1:1080 "list big files"
dmsh --proxy http://user:pass@proxy.corp:3128 "..."

# or field by field
dmsh --proxy-mode custom --proxy-proto socks5 --proxy-host 10.0.0.1 \
      --proxy-port 1080 --proxy-user dmsh --proxy-password secret "..."

dmsh config set proxy-host 10.0.0.1
dmsh config set proxy-port 1080
dmsh config set proxy-proto socks5
dmsh config set proxy-mode custom
```

In the TUI press `Ctrl+P` and pick **settings: proxy and endpoint**. The
window lists one field per row — mode, protocol, host, port, login,
password, bypass list, endpoint — so a typo in the protocol or the port is
visible immediately. `←/→` switches the mode and the protocol, `Enter` edits
a field, **test connection** sends one real request and reports the route,
and **save** applies the settings to the running session and writes
`config.json`. Edits stay local until you save, and the window always shows
whether the next request goes direct or through which proxy. The password is
shown as a mask everywhere except while typing it.

The old single `proxy_url` setting is still accepted: it is expanded into
the fields on load and replaced by them on the next save.

## Tools (function calling)

Providers that support it can call tools before answering (remote providers, and local GGUF models in a `-tags llama` build; local tool calls are emitted as JSON constrained by a grammar). dmsh offers:

| Tool | What it does |
|------|--------------|
| `run_command` | run one shell command and return exit code, stdout and stderr |
| `read_file` | read a UTF-8 text file (truncated at 8 KB) |
| `list_dir` | list directory entries with size and mtime |
| `system_info` | OS, arch, CPU count, shell, cwd |
| `todo` | keep a checklist of the current task (`add` / `list` / `done` / `clear`) |
| `ask` | ask the user one focused question and wait for the answer |
| `websearch` | search the web through the provider's search model |
| `write_file` | create or overwrite a UTF-8 text file (atomic, diff preview, confirmation, `/undo`) |
| `edit_file` | replace exact `find` text with `replace` in a file (`replace_all`, diff preview, confirmation, `/undo`) |
| `apply_patch` | apply a unified diff to a file (diff preview, confirmation, `/undo`) |

Notes:

- The loop is bounded (12 steps), and `run_command` goes through exactly the
  same path as a normal answer: denylist → allowlist → confirmation (unless
  `--yes`) → audit log. In `--dry-run` mode tools refuse to execute commands
  and the model is told to return the command in its JSON answer instead.
- `todo` lives in the session only (up to 50 items). Look at it with `/todo`,
  drop it with `/todo clear`.
- **Multi-step contract:** a `run_command` response may carry `steps: [...]`
  (ordered single-line commands) instead of `command`; each step runs in order
  through the same denylist → allowlist → confirmation → audit path and stops
  on the first error.
- **Plan mode:** `/plan <request>` (TUI) or `dmsh plan <request>` asks the model
  for a numbered checklist and puts the steps into `todo`. Review or untick
  steps in the `/todo` window, then run the open ones with `/plan run` or
  `dmsh plan --run <request>`. Each step goes through the same policy and
  confirmation path as a typed request; high-risk steps are never auto-run.
  `--json` prints the generated steps.
- In the TUI a tool that needs confirmation (or an answer) opens a modal and
  the tool loop resumes with your reply. `y` approves, `Enter`/`Esc`/`n` cancel;
  questions accept typed answers. In the REPL and one-shot mode `ask` reads
  from stdin. When stdin is piped into dmsh it is already spent on the prompt,
  so `ask` is not offered at all.

### Plugins

External `dmsh-*` executables in `PATH` can be exposed as model tools. List
their names in the config (`plugin_allowlist: ["git"]`); an empty list means the
feature is off. An allowlisted `dmsh-git` becomes the tool `plugin_git`.
Arguments are passed as argv directly to the executable — no shell is involved.
Every call still goes through the same policy check, confirmation and audit log
as `run_command`; in dry-run or help mode no plugin is advertised or executed.

A plugin may describe its arguments with a sidecar manifest, `dmsh-<name>.json`
next to the executable:

```json
{
  "schema_version": 1,
  "name": "git",
  "description": "Inspect a repository",
  "parameters": {
    "type": "object",
    "properties": {
      "action": {"type": "string", "enum": ["status", "log", "diff"]},
      "path": {"type": "string"},
      "short": {"type": "boolean"}
    },
    "required": ["action"]
  },
  "positional": ["action", "path"],
  "capabilities": ["read_only"]
}
```

With a manifest the model sees a typed schema: `positional` fields become bare
argv words in the listed order, other fields become `--flag value` (booleans
only when true, arrays repeat the flag). Unknown, missing or mistyped arguments
are rejected before anything runs. `capabilities` (`read_only`, `network`,
`mutating`) can only raise the risk of a call: `network`/`mutating` are high
risk. A broken manifest is not advertised; `dmsh plugin list` and the TUI
`/plugins` window show the error. Plugins without a manifest keep the legacy
single `args` string.
- `websearch` issues a second request to the same endpoint with a search
  model (`gemini-search` by default, `--search-model` to change). It is only
  available for the `pollinations` provider — that model is hosted there.

Disable all tools with `--no-tools` or `dmsh config set tools false`.

### MCP servers (stdio)

Model Context Protocol servers extend the tool set without building a plugin.
Two settings, both empty by default — MCP is off until you name a server:

```json
{
  "mcp_servers": [
    {"name": "fs", "command": "npx", "args": ["-y", "@modelcontextprotocol/server-filesystem", "."],
     "env": ["TOKEN=..."]}
  ],
  "mcp_allowlist": ["fs"]
}
```

`mcp_servers` only declares how to start a server; `mcp_allowlist` is what
permits it, exactly like `plugin_allowlist`. Secrets go into `env`
(`KEY=VALUE`) and are never stored in audit or debug output. Servers are
spawned lazily at session start with a timeout, so a hung server cannot freeze
the prompt; `dmsh mcp list` shows the configuration, `--probe` starts each
allowlisted server and lists its tools. `/mcp` prints the same status in the
TUI.

Every server tool becomes `mcp_<server>_<tool>` and runs through the same
gate as `run_command`: no MCP in help mode or dry-run, confirmation, audit
(`source: mcp`). A tool without `readOnlyHint` is high risk; `readOnlyHint`
keeps it at medium. Descriptions and schemas from a server are marked in the
system prompt as untrusted data. Only `tools/list` and `tools/call` are
implemented — no resources, prompts or sampling.

Every command run by the model is bounded: `command_timeout_sec` (default 120,
`0` disables the timeout) and `max_output_bytes` (default 1 MiB, `0` disables
the cap). On timeout the command is stopped, the user sees a notice, and no
auto-correction is attempted. Change them with
`dmsh config set command-timeout 60` / `dmsh config set max-output 1048576`.

## REPL

Start with `dmsh repl`. The interface is a full-screen Bubble Tea TUI
with scrollback, live streaming and a status line. Three modes:

- **AI** (default) — generates commands and shows them; nothing runs while
  dry-run is on (the default). With `--dry-run=false`, low-risk commands run
  after the safety check and anything non-trivial asks for confirmation.
- **Help** — shows command + explanation, you run it yourself. The
  `run_command` tool is not even advertised to the model in this mode.
- **Terminal** — a real shell session in a pseudo-terminal, drawn **inside
  the app window**. Colours, interactive programs and window size all work,
  and dmsh keeps its status line: `Shift+Tab` closes the shell and returns to
  the prompt.

Switch with `Shift+Tab` (cycles ai → help → terminal), the command palette
on `Ctrl+P`, `/mode` (opens the mode list) or `/mode ai|help|shell`.

The look is a truecolor palette (indigo accent, dim metadata, semantic
`✓/✗` for results), `❯` for what you typed and `◆` for what the model says;
separators follow the window width, and dialogs are rounded and capped at 88
columns. `NO_COLOR`, `DMSH_PLAIN=1` or `TERM=dumb` give the same layout in
plain text.

Named sessions keep the last few turns separate: start one with
`dmsh --session work`, manage them with `dmsh session list`, `session rename`,
`session path` and `session delete`. A plain `dmsh` session writes its turns
to the default file unless `resume_session` is enabled.

Long commands (composer, tests, a build) run in the background: the prompt
stays free and the output appears in the transcript **while the command is
still writing**, not afterwards. The input row keeps showing what is running
and for how long; `Esc` cancels it. Live output is capped at 64 KB per
command — the full text always goes to the audit log.

### Slash commands

| Command | Description |
|---------|-------------|
| `/help` | full help |
| `/model` | show the model currently in use |
| `/models` | model menu: local .gguf files (install / switch) or, with a remote provider, its live catalog |
| `/setup` | how dmsh connects to the LLM: provider (auto / local / ollama / pollinations), remote model, local GGUF, endpoint, api key — pick one and it rebuilds the engine and writes `config.json` |
| `/settings`, `/proxy` | network settings window: proxy mode, protocol, host, port, login, password, bypass list, endpoint, connection test |
| `/stats` | session statistics |
| `/search [text]`, `/find` | search the output: matches are highlighted, `Enter` keeps them and `Esc` clears; `Ctrl+F` opens it too |
| `/copy [N]` | copy the last output block to the clipboard, or the last `N` lines (no mouse needed) |
| `/export` | copy last command to clipboard or `/export last > file` |
| `/alias` | list aliases; `/alias name="request"`; `/alias -d name` |
| `/history` | show history |
| `/undo` | undo the last file change made by `write_file`/`edit_file` |
| `/context` | show context budget and token usage |
| `/compact` | summarize conversation into a compact note |
| `/cd [path]` | change directory |
| `/pwd` | show current directory |
| `/clear` | clear screen |
| `/shell` | open a shell in this window (also switches to terminal mode) |
| `/bind keys` | show keybindings |
| `/mode` | open the mode list and pick one (`/mode ai|help|shell`) |
| `!command` | execute command directly |
| `/exit`, `/quit` | exit |

Plain words like `help`, `clear`, `pwd`, `history`, `exit`, `quit`,
`cd`, `which` work too, without the slash.

### Keybindings

| Key | Action |
|-----|--------|
| `F1` / `/help` | show help (works from any screen) |
| `Ctrl+P` | command palette as a modal window: every command, mode, the setup and the settings screens, filter by typing |
| `Ctrl+Q` | exit |
| `Esc` / `Ctrl+C` | cancel / stop streaming |
| `Ctrl+A/E/U/K` | start/end/delete-to-start/delete-to-end of line |
| `Ctrl+R/S` | history search |
| `Ctrl+F` | search the output; `Enter` keeps the highlight, `Esc` clears it |
| `F3` / `Shift+F3` | next / previous output match |
| `Ctrl+N` | next history entry |
| `Alt+B/F/D` | move / delete by word |
| `Ctrl+W` | delete word back |
| `Ctrl+L` | clear screen |
| `Ctrl+O` | model menu: local .gguf files (install / switch) or, with a remote provider, its live model catalog |
| `Tab` | complete slash command |
| `Shift+Tab` | cycle modes: ai → help → terminal |
| `↑/↓` | previous / next command from history (persisted across sessions) |
| `PgUp/PgDn` | scroll output |
| mouse wheel | scroll output (the list in a modal window) |
| click the right edge | the scrollbar: click the track to jump through the history |
| click anything | the status line is a row of buttons — folder, `mode:`, `model:`, `proxy:`, `key:` (only while the configured endpoint needs a key and has none), and the `help` / `palette` / `mode` hints. In every window (palette, setup, settings, mode list, folder picker, model menu, todo, confirmation) a row does what `Enter` does on it. One rule for both: a click past a row does nothing, so a misclick never applies a setting |
| `[ retry ]` `[ explain ]` `[ shell ]` | under the answer, after a command ran: rerun the last request, get an explanation in the input line, or open the shell |
| any key (terminal mode) | goes to the shell; `Shift+Tab` returns to the prompt |

Inside the embedded terminal the mouse belongs to the shell: when the program
you launched asks for mouse events (vim, less, fzf, lazygit), dmsh forwards
clicks, drags and the wheel into the pseudo-terminal and stops using the mouse
itself. A plain shell keeps it for dmsh.

Two things stay keyboard-only on purpose: **clearing the todo list** (`c`,
never a click — it is irreversible) and **the scrollback jump** is offered as
a click on the `↓N below` hint next to a running command.

Mouse is on by default. Turn it off with `--mouse=false` or
`dmsh config set mouse false`: while it is on, the terminal sends mouse events
to dmsh instead of selecting text itself, so native selection and copy need
the keyboard.

### Long output and the scrollback

The transcript keeps the last 4000 lines; the trim is announced in place with a
pointer to the audit log, so a truncated build log never looks like a silent
command. While a background command runs, the input row shows `↓N below` when
you have scrolled up — click it to jump back to the end.

### Confirmation

A command that needs confirmation opens a window with the command itself, its
risk level and **the rule that fired** (a danger pattern, a user rule, or "the
model asked"). `y` runs, `Enter` / `Esc` / `n` cancel, and the `[ run ]` /
`[ cancel ]` buttons do the same by mouse.

## Other commands

| Command | Description |
|---------|-------------|
| `dmsh info` | system info: OS, CPU, RAM, GPU + auto-tuned settings |
| `dmsh version` | version, build date, platform, build tags |
| `dmsh config show/set` | view and edit configuration (incl. custom `danger_patterns` / `suspicious_patterns`) |
| `dmsh history` | command history |
| `dmsh audit` | audit log of executed commands (add `--json` for raw lines) |
| `dmsh doc <query>` | search project docs and print `file:line` references (`--dir`, `--limit`, `--json`) |
| `dmsh plan <request>` | build a reviewed checklist and run its steps (`--run`) |
| `dmsh plugin list` | allowlisted `dmsh-*` helpers, their manifests and capabilities (`--json`) |
| `dmsh mcp list` | configured MCP servers; `--probe` starts them and lists tools (`--json`) |

`dmsh doc` indexes the Markdown guides in the current directory into a SQLite
file under the dmsh config directory and ranks chunks lexically; each result
includes the exact `file:line`. The TUI offers the same search as `/doc <query>`.
Embedding-based ranking is not wired in yet because the local llama engine does
not expose an embedding API.

Common flags (all subcommands): `--model`, `--provider`, `--remote-model`,
`--remote-base-url`, `--no-tools`, `--proxy-mode`, `--proxy`,
`--proxy-proto`, `--proxy-host`, `--proxy-port`, `--proxy-user`,
`--proxy-password`, `--no-proxy`, `--threads`, `--ctx-size`,
`--gpu-layers`, `--max-tokens`, `--temperature`, `--top-p`, `--shell`,
`--dry-run`, `--preview`, `--yes`, `--mouse`.

## Auto-detection

dmsh detects hardware on first run and tunes settings:

| Component | Method |
|-----------|--------|
| CPU cores | `runtime.NumCPU()` |
| RAM | WMI (Windows), `/proc/meminfo` (Linux), `sysctl` (macOS) |
| GPU | WMI (Windows), `nvidia-smi` then `lspci` (Linux), `system_profiler` (macOS) |

Default GPU layers: NVIDIA 32, AMD 16, Intel 8, Apple Silicon 32,
CPU-only 0. Override via flags or config file.

## Safety

The policy layer runs before any execution:

- **Denylist** — known-destructive patterns are hard-blocked with no
  override (`rm -rf /`, `mkfs`, `dd of=/dev/*`, fork bombs, piping curl
  into shell, disabling firewalls, registry/system tampering on
  Windows, ...).
- **Risk scoring** — suspicious patterns (`sudo`, package installs,
  `systemctl`, forced pushes, destructive docker ops, ...) raise the
  risk level and trigger a y/N confirmation.
- **Confirmation** — required whenever risk is above low or the model
  itself flags uncertainty. Low-risk commands may run without asking.
- **Allowlist** — add trusted commands to config (`allowlist: ["git status"]`)
  to always treat them as low-risk (no confirmation).
- **Audit log** — every executed command is written to `audit.jsonl` with its
  risk, policy decision and exit code; view it with `dmsh audit` or `/audit`.

You can extend both lists via config (`danger_patterns`,
`suspicious_patterns`). Blocked patterns also apply to commands the
model suggests as corrections.

Note: out of the box dmsh *is* in dry-run mode — commands are displayed but
never executed. That is the strict review-everything workflow. To restore
automatic execution of low-risk commands, pass `--dry-run=false` or set
`dry_run: false` in the config; add `--preview` for a highlighted review
step or `--yes` to auto-approve in scripts.

## Building

```bash
make llama GPU=cuda    # CUDA support
make llama GPU=metal   # Metal (Apple Silicon)
make llama GPU=vulkan  # Vulkan
make build-stub        # no LLM (no CGO) — useful for CI
make build-all         # cross-compile binaries for all platforms
make install           # install to /usr/local (PREFIX=..., sudo if needed)
make install-user      # install to ~/.local, no sudo
make install-stub      # install the no-llama.cpp build instead
make dist-deb          # .deb package
make dist-rpm          # .rpm package
make dist-arch         # Arch package (builds and installs)
make dist-macos        # macOS archive
make dist-windows      # Windows archive
make dist-all          # everything except Arch
make test              # go test ./...
make cover-check       # go test + coverage gate (COVER_MIN, default 65%)
```

See `make help` for flags and details.

## Project structure

```
cmd/dmsh/               CLI entry point
internal/cli/           cobra commands, Bubble Tea TUI
internal/llm/           llama.cpp (CGO) + OpenAI-compatible remote engines
internal/prompt/        system prompt + JSON contract
internal/policy/        safety gate (denylist + risk scoring)
internal/executor/      shell command execution + pseudo-terminal sessions
internal/vt/            minimal terminal screen for the embedded shell
internal/feedback/      post-execution analysis of stdout/stderr/exit code
internal/config/        config loading/saving, hardware detection
internal/model/         model download/management
internal/netproxy/      one proxy setting for every outgoing request
third_party/llama.cpp/  pinned llama.cpp submodule
```

