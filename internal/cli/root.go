package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/dedomorozoff/dmsh/internal/config"
	"github.com/dedomorozoff/dmsh/internal/llm"
	"github.com/dedomorozoff/dmsh/internal/model"
	"github.com/dedomorozoff/dmsh/internal/netproxy"
	"github.com/spf13/cobra"
)

func init() {
	// Cobra's "mousetrap" only makes sense for GUI-subsystem binaries that
	// have no console. dmsh is always built as a console app, so launching it
	// from Explorer already gives it a terminal — suppress the splash text.
	cobra.MousetrapHelpText = ""
}

// rootFlags holds common flags shared across subcommands.
type rootFlags struct {
	cfg         config.Config
	preview     bool
	autoYes     bool
	noTools     bool
	jsonOut     bool
	debug       bool
	debugFile   string
	sessionName string
	firstRun    bool
}

// dryRunNotice explains both the refusal and the opt-out at the moment the
// user hits it: a bare "not executed" looked like a failure.
const dryRunNotice = "(dry-run: command not executed; pass --dry-run=false to enable low-risk execution)"

// notifyFirstRun warns once about the safe default. Users with an existing
// config already have an explicit dry_run value written by an older version,
// so only a missing config file needs the notice.
func (rf *rootFlags) notifyFirstRun(cmd *cobra.Command) {
	if !rf.firstRun || rf.jsonOut {
		return
	}
	rf.firstRun = false
	fmt.Fprintln(cmd.ErrOrStderr(), "dmsh: dry-run is on by default: commands are shown, not executed.")
	fmt.Fprintln(cmd.ErrOrStderr(), "      Use --dry-run=false to allow low-risk commands to run (previous behavior).")
}

// providerValue — pflag.Value для провайдера инференса: принимает только
// известные значения и сразу приводит регистр к нижнему.
type providerValue struct{ p *config.Provider }

func (v providerValue) String() string { return string(*v.p) }

func (v providerValue) Set(s string) error {
	norm := config.Provider(strings.ToLower(strings.TrimSpace(s)))
	if !norm.Valid() {
		return fmt.Errorf("invalid provider %q (expected local, pollinations, ollama or auto)", s)
	}
	*v.p = norm
	return nil
}

func (v providerValue) Type() string { return "provider" }

// proxyModeValue — pflag.Value для режима прокси: принимает только auto,
// off и custom.
type proxyModeValue struct{ m *netproxy.Mode }

func (v proxyModeValue) String() string { return string(*v.m) }

func (v proxyModeValue) Set(s string) error {
	m, err := netproxy.ParseMode(s)
	if err != nil {
		return err
	}
	*v.m = m
	return nil
}

func (v proxyModeValue) Type() string { return "proxy-mode" }

// proxyProtoValue — pflag.Value для протокола прокси.
type proxyProtoValue struct{ s *string }

func (v proxyProtoValue) String() string { return *v.s }

func (v proxyProtoValue) Set(s string) error {
	p := strings.ToLower(strings.TrimSpace(s))
	if !netproxy.ValidProto(p) {
		return fmt.Errorf("invalid proxy protocol %q (expected http, https, socks5 or socks5h)", s)
	}
	*v.s = p
	return nil
}

func (v proxyProtoValue) Type() string { return "proxy-proto" }

// proxyAddressValue — pflag.Value для --proxy: принимает адрес целиком и
// раскладывает его по полям (протокол, хост, порт, логин, пароль).
type proxyAddressValue struct{ cfg *config.Config }

func (v proxyAddressValue) String() string { return v.cfg.Proxy().Address() }

func (v proxyAddressValue) Set(s string) error {
	p := v.cfg.Proxy()
	if err := p.ApplyURL(s); err != nil {
		return err
	}
	v.cfg.SetProxy(p)
	return nil
}

func (v proxyAddressValue) Type() string { return "proxy-address" }

// NewRootCmd assembles the root cobra command.
func NewRootCmd() *cobra.Command {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "dmsh: "+err.Error()+" (run `dmsh doctor` for diagnostics)")
	}
	return NewRootCmdWithConfig(cfg, !config.ConfigExists())
}

// NewRootCmdWithConfig собирает корень с уже готовым конфигом. Так делает
// генератор man-страниц: значения по умолчанию печатаются в man, и брать их
// из файла пользователя нельзя — туда уехали бы его путь к модели,
// провайдер и ключ. Необязательный firstRun включается только реальным CLI.
func NewRootCmdWithConfig(cfg config.Config, firstRun ...bool) *cobra.Command {
	rf := &rootFlags{cfg: cfg}
	if len(firstRun) > 0 {
		rf.firstRun = firstRun[0]
	}

	cmd := &cobra.Command{
		Use:   "dmsh [query]",
		Short: "Direct Model Shell — talk to your system naturally",
		Long:  "dmsh is an LLM-powered shell assistant. Inference runs on a local GGUF via llama.cpp, on a local Ollama server, or remotely via Pollinations; with provider=auto, a local GGUF is preferred and Pollinations is the fallback.",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				if rf.jsonOut {
					return fmt.Errorf("interactive mode is not supported with --json; provide a query or use `ask`/`run`")
				}
				return runInteractive(cmd, rf)
			}
			input := strings.TrimSpace(strings.Join(args, " "))
			if input == "" {
				if rf.jsonOut {
					return fmt.Errorf("interactive mode is not supported with --json; provide a query or use `ask`/`run`")
				}
				return runInteractive(cmd, rf)
			}
			return runOneShot(cmd, rf, input)
		},
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRun: func(cmd *cobra.Command, _ []string) {
			if cmd == cmd.Root() || cmd.Name() == "ask" || cmd.Name() == "run" {
				rf.notifyFirstRun(cmd)
			}
			if rf.noTools {
				rf.cfg.ToolsEnabled = false
			}
			// Флаги разобраны только сейчас, поэтому прокси ставим здесь:
			// скачивание GGUF идёт мимо сессии и должно видеть те же
			// настройки, что и удалённый API.
			if err := model.SetProxy(rf.cfg.Proxy()); err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), "dmsh: proxy: "+err.Error())
			}
		},
	}

	pf := cmd.PersistentFlags()
	pf.Var(providerValue{&rf.cfg.Provider}, "provider", "inference provider: local, ollama, pollinations or auto")
	pf.StringVar(&rf.cfg.RemoteModel, "remote-model", rf.cfg.RemoteModel, "model name for the remote provider")
	pf.StringVar(&rf.cfg.RemoteBaseURL, "remote-base-url", rf.cfg.RemoteBaseURL, "base URL of an OpenAI-compatible endpoint (default "+llm.DefaultPollinationsBaseURL+", ollama: "+llm.DefaultOllamaBaseURL+")")
	pf.StringVar(&rf.cfg.RemoteAPIKey, "api-key", rf.cfg.RemoteAPIKey, "API key for the remote provider (prefer the "+config.APIKeyEnv+" env var)")
	pf.StringVar(&rf.cfg.SearchModel, "search-model", rf.cfg.SearchModel, "model used by the websearch tool (default "+config.DefaultSearchModel+")")
	pf.Var(proxyModeValue{&rf.cfg.ProxyMode}, "proxy-mode", "proxy source: auto (HTTP_PROXY/NO_PROXY), off or custom")
	pf.Var(proxyAddressValue{&rf.cfg}, "proxy", "whole proxy address at once: http://, https://, socks5:// or socks5h://")
	pf.Var(proxyProtoValue{&rf.cfg.ProxyProto}, "proxy-proto", "proxy protocol: http, https, socks5 or socks5h")
	pf.StringVar(&rf.cfg.ProxyHost, "proxy-host", rf.cfg.ProxyHost, "proxy host: name or IP")
	pf.IntVar(&rf.cfg.ProxyPort, "proxy-port", rf.cfg.ProxyPort, "proxy port (0 = default for the protocol)")
	pf.StringVar(&rf.cfg.ProxyUser, "proxy-user", rf.cfg.ProxyUser, "proxy login")
	pf.StringVar(&rf.cfg.ProxyPassword, "proxy-password", rf.cfg.ProxyPassword, "proxy password")
	// Секреты из конфига не должны светиться в --help/completion usage.
	for _, name := range []string{"api-key", "proxy-password", "proxy-user"} {
		if f := pf.Lookup(name); f != nil && f.DefValue != "" {
			f.DefValue = ""
		}
	}
	pf.StringVar(&rf.cfg.NoProxy, "no-proxy", rf.cfg.NoProxy, "hosts that bypass the proxy, comma-separated (host, host:port, .suffix or CIDR)")
	pf.BoolVar(&rf.noTools, "no-tools", false, "disable LLM tool (function) calls")
	pf.StringVar(&rf.cfg.ModelPath, "model", rf.cfg.ModelPath, "path to GGUF model file")
	pf.IntVar(&rf.cfg.Threads, "threads", rf.cfg.Threads, "number of inference threads")
	pf.IntVar(&rf.cfg.CtxSize, "ctx-size", rf.cfg.CtxSize, "context size in tokens")
	pf.IntVar(&rf.cfg.GPULayers, "gpu-layers", rf.cfg.GPULayers, "number of layers offloaded to GPU (0 = CPU only)")
	pf.IntVar(&rf.cfg.MaxTokens, "max-tokens", rf.cfg.MaxTokens, "max tokens in model response")
	pf.Float32Var(&rf.cfg.Temperature, "temperature", rf.cfg.Temperature, "sampling temperature")
	pf.Float32Var(&rf.cfg.TopP, "top-p", rf.cfg.TopP, "top-p sampling threshold")
	pf.StringVar(&rf.cfg.Shell, "shell", rf.cfg.Shell, "shell for command execution")
	pf.BoolVar(&rf.cfg.DryRun, "dry-run", rf.cfg.DryRun, "show commands without executing them")
	pf.BoolVar(&rf.preview, "preview", false, "show the command with highlighted options and require confirmation before executing")
	pf.BoolVar(&rf.autoYes, "yes", false, "automatically approve confirmations (for scripting)")
	pf.BoolVar(&rf.cfg.Mouse, "mouse", rf.cfg.Mouse, "mouse in the TUI: click the folder in the status line to change directory (--mouse=false keeps the terminal's own text selection)")
	cmd.Flags().BoolVar(&rf.jsonOut, "json", false, "print the result as JSON to stdout (no banners/colors; diagnostics to stderr)")
	pf.BoolVar(&rf.debug, "debug", false, "write debug log with timings, provider and retry details")
	pf.StringVar(&rf.debugFile, "debug-file", "dmsh-debug.log", "path to debug log file (used with --debug)")
	pf.StringVar(&rf.sessionName, "session", "", "named session for persisted turns")

	cmd.AddCommand(newAskCmd(rf))
	cmd.AddCommand(newRunCmd(rf))
	// `dmsh repl` is kept for compatibility and for discoverability: without
	// it the word would be treated as a one-shot query by ArbitraryArgs.
	cmd.AddCommand(&cobra.Command{
		Use:   "repl",
		Short: "Start the interactive TUI (same as dmsh with no arguments)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runInteractive(cmd, rf)
		},
	})
	cmd.AddCommand(newPlanCmd(rf))
	cmd.AddCommand(newDocCmd(rf))
	cmd.AddCommand(newPluginCmd(rf))
	cmd.AddCommand(newMCPCmd(rf))
	cmd.AddCommand(newVersionCmd())
	cmd.AddCommand(newDoctorCmd())
	cmd.AddCommand(newConfigCmd())
	cmd.AddCommand(newHistoryCmd())
	cmd.AddCommand(newAuditCmd())
	cmd.AddCommand(newSessionCmd())
	addModelCommand(cmd, rf)
	registerCommonFlagCompletions(cmd)

	return cmd
}
