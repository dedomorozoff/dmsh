package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/dedomorozoff/dmsh/internal/config"
	"github.com/dedomorozoff/dmsh/internal/llm"
	"github.com/dedomorozoff/dmsh/internal/model"
)

// TestMain держит пробу Ollama выключенной: выбор провайдера в тестах не
// должен зависеть от того, установлен ли Ollama на машине, где они идут.
// Тесты, которым нужен ответивший сервер, включают её сами через stubOllama.
func TestMain(m *testing.M) {
	ollamaReachable = func() bool { return false }
	os.Exit(m.Run())
}

// stubOllama подменяет пробу локального сервера на время одного теста.
func stubOllama(t *testing.T, available bool) {
	t.Helper()
	ollamaReachable = func() bool { return available }
	t.Cleanup(func() { ollamaReachable = func() bool { return false } })
}

// newPollinationsTui — сессия на удалённом провайдере без движка: строка
// состояния и предупреждения о ключе не должны зависеть от сети.
func newPollinationsTui(provider config.Provider) (tuiModel, *session) {
	cfg := config.Config{Provider: provider, Mode: config.ModeAI}
	s := &session{cfg: cfg, provider: provider}
	rf := &rootFlags{cfg: cfg}
	return NewTuiModel(rf, s).(tuiModel), s
}

// provider=auto без локальной модели выбирает Pollinations. Ключа нет — и это
// больше не ошибка: запрос уходит на анонимный endpoint. Подсказка о ключе
// остаётся, но как «так шире», а не «так сломано».
func TestResolveProviderAutoFallsBackAnonymously(t *testing.T) {
	isolateModelDir(t)
	t.Setenv(config.APIKeyEnv, "")

	provider, notice, err := resolveProvider(config.Config{Provider: config.ProviderAuto})
	if err != nil {
		t.Fatalf("resolveProvider: %v", err)
	}
	if provider != config.ProviderPollinations {
		t.Fatalf("provider = %q, want pollinations", provider)
	}
	if !strings.Contains(notice, "anonymously") {
		t.Fatalf("the notice must say that the request goes out anonymously, got %q", notice)
	}
	if !strings.Contains(notice, config.APIKeyEnv) {
		t.Fatalf("the notice must say how to get the full catalog, got %q", notice)
	}
	if strings.Contains(notice, "401") {
		t.Fatalf("an anonymous fallback works, a 401 warning is wrong: %q", notice)
	}

	t.Setenv(config.APIKeyEnv, "sk-test")
	if _, notice, err = resolveProvider(config.Config{Provider: config.ProviderAuto}); err != nil {
		t.Fatalf("resolveProvider: %v", err)
	}
	if strings.Contains(notice, "anonymous") {
		t.Fatalf("a configured key must not be reported as anonymous, got %q", notice)
	}
}

// Локальный сервер дешевле сети и не требует ключа: при auto и без GGUF он
// выигрывает у Pollinations.
func TestResolveProviderAutoPrefersOllama(t *testing.T) {
	isolateModelDir(t)
	t.Setenv(config.APIKeyEnv, "")
	stubOllama(t, true)

	provider, notice, err := resolveProvider(config.Config{Provider: config.ProviderAuto})
	if err != nil {
		t.Fatalf("resolveProvider: %v", err)
	}
	if provider != config.ProviderOllama {
		t.Fatalf("provider = %q, want ollama when the server answers", provider)
	}
	if !strings.Contains(notice, llm.DefaultOllamaBaseURL) {
		t.Fatalf("the notice must name the server it picked, got %q", notice)
	}
}

// Скачанный GGUF важнее запущенного Ollama: он не зависит от чужого процесса.
func TestResolveProviderAutoKeepsLocalOverOllama(t *testing.T) {
	isolateModelDir(t)
	writeFakeModel(t, "tiny.gguf")
	stubOllama(t, true)

	provider, _, err := resolveProvider(config.Config{Provider: config.ProviderAuto})
	if err != nil {
		t.Fatalf("resolveProvider: %v", err)
	}
	if provider != config.ProviderLocal {
		t.Fatalf("provider = %q, want local when a gguf exists", provider)
	}
}

// Ключ не обязателен: без него запросы идут на анонимный endpoint, поэтому
// подписи key: в строке нет. Она нужна только там, где адрес задан руками на
// хост, который без ключа отвечает 401.
func TestStatusLineShowsKeyState(t *testing.T) {
	t.Setenv(config.APIKeyEnv, "")

	m, _ := newPollinationsTui(config.ProviderPollinations)
	if line := ansi.Strip(m.statusLine()); strings.Contains(line, "key:") {
		t.Fatalf("an anonymous session needs no key label, got %q", line)
	}
	if m.missingKey() {
		t.Fatal("missingKey must not fire while the anonymous endpoint works")
	}

	// Явно заданный адрес ключ требует.
	m, s := newPollinationsTui(config.ProviderPollinations)
	s.cfg.RemoteBaseURL = llm.DefaultPollinationsBaseURL
	if line := ansi.Strip(m.statusLine()); !strings.Contains(line, "key:none") {
		t.Fatalf("status line = %q, want key:none for a keyed endpoint", line)
	}
	if !m.missingKey() {
		t.Fatal("missingKey must report the absent key for a keyed endpoint")
	}

	t.Setenv(config.APIKeyEnv, "sk-test")
	m, s = newPollinationsTui(config.ProviderPollinations)
	s.cfg.RemoteBaseURL = llm.DefaultPollinationsBaseURL
	if line := ansi.Strip(m.statusLine()); strings.Contains(line, "key:") {
		t.Fatalf("a working key needs no label, got %q", line)
	}

	m, _ = newPollinationsTui(config.ProviderOllama)
	if line := ansi.Strip(m.statusLine()); strings.Contains(line, "key:") {
		t.Fatalf("ollama needs no key, but the status line shows one: %q", line)
	}
}

// Клик по key:none открывает setup: там ключ и задаётся. Подпись и область
// клика считаются одним списком, поэтому проверяется и текст, и попадание.
func TestKeyChipOpensSetup(t *testing.T) {
	t.Setenv(config.APIKeyEnv, "")
	m, s := newPollinationsTui(config.ProviderPollinations)
	s.cfg.RemoteBaseURL = llm.DefaultPollinationsBaseURL
	m.width, m.height = 140, 24

	var chip *clickRegion
	for i := range m.statusRegions() {
		if m.statusRegions()[i].act == clickOpenSetup {
			r := m.statusRegions()[i]
			chip = &r
			break
		}
	}
	if chip == nil {
		t.Fatal("the key label must be clickable")
	}
	if act, _ := m.clickActionAt(chip.x0, chip.y); act != clickOpenSetup {
		t.Fatalf("click at %d,%d gives %v, want clickOpenSetup", chip.x0, chip.y, act)
	}
	mm, _ := m.runClick(clickOpenSetup, 0)
	if got := mm.(tuiModel); got.state != tuiSetup {
		t.Fatalf("state = %v, want tuiSetup", got.state)
	}
}

// Предупреждение о провайдере печатается в stderr до входа в alt screen и
// первым кадром стирается — в транскрипте оно должно оказаться целиком, с
// указанием, где исправлять.
func TestStartupNoticeReachesTranscript(t *testing.T) {
	t.Setenv(config.APIKeyEnv, "")
	m, s := newPollinationsTui(config.ProviderPollinations)
	s.cfg.RemoteBaseURL = llm.DefaultPollinationsBaseURL
	s.notice = "no " + config.APIKeyEnv + " set — Pollinations rejects generation without a key (401)"
	m = NewTuiModel(m.rf, s).(tuiModel)

	if !strings.Contains(m.content, "rejects generation") {
		t.Fatalf("the startup notice must be in the transcript:\n%s", m.content)
	}
	if !strings.Contains(m.content, "Ctrl+P") {
		t.Fatalf("the notice must say where to fix it:\n%s", m.content)
	}
}

// Строки setup, которые ни на что не влияют у выбранного провайдера, нельзя
// редактировать: иначе значение в них выглядело бы настройкой, которой нет.
func TestSetupRowsFollowProvider(t *testing.T) {
	m := newSetupTui()

	m.supProvider = config.ProviderOllama
	if got := m.setupValue(supRowAPIKey); !strings.Contains(got, "not needed") {
		t.Fatalf("api key row for ollama = %q, want a note that it is not needed", got)
	}
	if got := m.setupValue(supRowLocal); !strings.Contains(got, "not used") {
		t.Fatalf("local gguf row for a remote provider = %q, want a note that it is unused", got)
	}

	m.supProvider = config.ProviderLocal
	if got := m.setupValue(supRowEndpoint); !strings.Contains(got, "not used") {
		t.Fatalf("endpoint row for a local model = %q, want a note that it is unused", got)
	}
	m.supIdx = supRowAPIKey
	m = press(m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.supEditing {
		t.Fatal("an unused row must not open an editor")
	}
	if m.supStatus == "" {
		t.Fatal("a refused edit must explain itself")
	}
}

// Маршрут ближайшего запроса: 401 страшен только там, где ключ действительно
// требуется. Анонимный endpoint работает, и предупреждать о нём — врать.
func TestSetupWarnsOnlyForAKeyedEndpoint(t *testing.T) {
	isolateModelDir(t)
	t.Setenv(config.APIKeyEnv, "")
	m := newSetupTui()
	m.supProvider = config.ProviderPollinations
	m.supKey = ""
	if rows := strings.Join(m.setupRows(), "\n"); strings.Contains(rows, "401") {
		t.Fatalf("the anonymous endpoint works without a key, the warning is wrong:\n%s", rows)
	}
	if rows := strings.Join(m.setupRows(), "\n"); !strings.Contains(rows, llm.AnonymousPollinationsBaseURL) {
		t.Fatalf("setup must show the endpoint the request really uses:\n%s", rows)
	}

	m.supEndpoint = llm.DefaultPollinationsBaseURL
	if rows := strings.Join(m.setupRows(), "\n"); !strings.Contains(rows, "401") {
		t.Fatalf("a keyed endpoint without a key must warn about it:\n%s", rows)
	}
	m.supKey = "sk-typed"
	if rows := strings.Join(m.setupRows(), "\n"); strings.Contains(rows, "401") {
		t.Fatalf("a typed key must drop the warning:\n%s", rows)
	}
}

// Применение без ключа на анонимном endpoint — обычный успех: запросы
// работают. Жёлтый статус остаётся для адреса, который ключ требует.
func TestSetupApplyWithoutKeyUsesAnonymousEndpoint(t *testing.T) {
	isolateModelDir(t)
	t.Setenv(config.APIKeyEnv, "")
	m := newSetupTui()
	m.supProvider = config.ProviderPollinations
	m.supIdx = supRowApply
	mm, _ := m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	got := mm.(tuiModel)
	if got.supStatusErr {
		t.Fatalf("apply failed: %s", got.supStatus)
	}
	if got.supStatusWarn {
		t.Fatalf("status = %q, want a plain success on the anonymous endpoint", got.supStatus)
	}

	// Адрес, которому ключ нужен, — это всё ещё предупреждение.
	m = newSetupTui()
	m.supProvider = config.ProviderPollinations
	m.supEndpoint = llm.DefaultPollinationsBaseURL
	m.supIdx = supRowApply
	mm, _ = m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := mm.(tuiModel); !got.supStatusWarn {
		t.Fatalf("status = %q, want a warning about the missing key", got.supStatus)
	}
}

// Дефолт покидаемого провайдера — не выбор пользователя: qwen2.5-coder,
// оставшийся от Ollama, Pollinations отвергает. Своё имя модели при этом
// переживает переключение.
func TestSetupSwitchDropsForeignDefaultModel(t *testing.T) {
	m := newSetupTui()
	m.supProvider = config.ProviderPollinations
	m.supRemote = config.DefaultRemoteModel
	m = press(m, tea.KeyPressMsg{Code: tea.KeyRight})
	if m.supProvider != config.ProviderOllama {
		t.Fatalf("provider = %q, want ollama", m.supProvider)
	}
	if m.supRemote != "" {
		t.Fatalf("remote model = %q, want the new provider's default", m.supRemote)
	}

	m.supRemote = "llama3.2"
	m = press(m, tea.KeyPressMsg{Code: tea.KeyRight})
	if m.supRemote != "llama3.2" {
		t.Fatalf("an explicit model must survive the switch, got %q", m.supRemote)
	}
}

// То же правило на пути apply: при смене провайдера в конфиг не должен уйти
// его чужой дефолт.
func TestSetupApplyDropsForeignDefaultModel(t *testing.T) {
	isolateModelDir(t)
	// Конфиг сессии остался от Ollama, а окно переключает на Pollinations.
	cfg := config.Default()
	cfg.Provider = config.ProviderOllama
	cfg.RemoteModel = config.DefaultOllamaModel
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	s := &session{cfg: cfg, provider: config.ProviderPollinations, engine: &captureEngine{}}
	m := NewTuiModel(&rootFlags{cfg: cfg}, s).(tuiModel).openSetup()
	m.supProvider = config.ProviderPollinations
	m.supIdx = supRowApply
	mm, _ := m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	got := mm.(tuiModel)
	if got.supStatusErr {
		t.Fatalf("apply failed: %s", got.supStatus)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.RemoteModel != config.DefaultRemoteModel {
		t.Fatalf("persisted remote model = %q, want %q", cfg.RemoteModel, config.DefaultRemoteModel)
	}
}

// `--provider` переключает способ подключения, а не модель: дефолт
// покинутого провайдера не должен уехать на новый сервер.
func TestNormalizeDropsForeignDefaultOnProviderSwitch(t *testing.T) {
	isolateModelDir(t)
	cfg := config.Config{Provider: config.ProviderOllama, RemoteModel: config.DefaultOllamaModel}
	got, err := normalizeForProvider(cfg, config.ProviderPollinations)
	if err != nil {
		t.Fatalf("normalizeForProvider: %v", err)
	}
	if got.RemoteModel != config.DefaultRemoteModel {
		t.Fatalf("remote model = %q, want the pollinations default", got.RemoteModel)
	}

	cfg = config.Config{Provider: config.ProviderOllama, RemoteModel: "llama3.2"}
	got, err = normalizeForProvider(cfg, config.ProviderPollinations)
	if err != nil {
		t.Fatalf("normalizeForProvider: %v", err)
	}
	if got.RemoteModel != "llama3.2" {
		t.Fatalf("an explicit model must survive the switch, got %q", got.RemoteModel)
	}
}

// `dmsh config set provider …` — тоже переключение: чужой дефолт модели не
// должен уехать в файл.
func TestConfigSetProviderDropsForeignModel(t *testing.T) {
	isolateModelDir(t)
	cfg := config.Default()
	cfg.Provider = config.ProviderOllama
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if err := config.Save(cfg); err != nil {
		t.Fatalf("Save: %v", err)
	}

	cmd := newConfigCmd()
	var out strings.Builder
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"set", "provider", "pollinations"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("config set: %v\n%s", err, out.String())
	}
	got, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.RemoteModel != config.DefaultRemoteModel {
		t.Fatalf("remote model = %q, want %q", got.RemoteModel, config.DefaultRemoteModel)
	}
}

func catalogServer(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// Enter на строке модели открывает каталог выбранного провайдера: у Ollama
// модели приходят с его собственного /models, а не из константы в коде.
func TestSetupPickerLoadsProviderCatalog(t *testing.T) {
	srv := catalogServer(t, `{"data":[{"id":"qwen3:8b"},{"id":"qwen2.5-coder:latest"}]}`)
	m := newSetupTui()
	m.supProvider = config.ProviderOllama
	m.supEndpoint = srv.URL
	m.supIdx = supRowRemote
	engine := m.s.engine

	mm, cmd := m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = mm.(tuiModel)
	if m.state != tuiModelMenu {
		t.Fatalf("state = %v, want the model list", m.state)
	}
	if !m.modelBusy || !strings.Contains(m.modelStatus, "ollama") {
		t.Fatalf("status = %q, want the fetch in progress", m.modelStatus)
	}
	if cmd == nil {
		t.Fatal("the catalog fetch must be scheduled")
	}
	mm, _ = m.Update(cmd())
	m = mm.(tuiModel)
	if m.modelBusy || len(m.modelItems) != 2 {
		t.Fatalf("items = %+v, want the two catalog entries", m.modelItems)
	}
	if !strings.Contains(ansi.Strip(m.render()), "qwen2.5-coder:latest") {
		t.Fatalf("the catalog should be on screen:\n%s", m.render())
	}

	mm, _ = m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = mm.(tuiModel)
	if m.state != tuiSetup {
		t.Fatalf("state = %v, want setup again", m.state)
	}
	if m.supRemote != "qwen2.5-coder:latest" {
		t.Fatalf("model = %q, want the highlighted entry", m.supRemote)
	}
	if m.s.engine != engine || m.s.cfg.RemoteModel != "" {
		t.Fatal("picking a model must not rebuild the engine: that is apply's job")
	}
}

// Имя, которого нет в каталоге, набирается фильтром и принимается по Enter:
// у своего OpenAI-совместимого сервера список может быть любым.
func TestSetupPickerAcceptsTypedModel(t *testing.T) {
	srv := catalogServer(t, `{"data":[]}`)
	m := newSetupTui()
	m.supProvider = config.ProviderOllama
	m.supEndpoint = srv.URL
	m.supIdx = supRowRemote

	mm, cmd := m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = mm.(tuiModel)
	mm, _ = m.Update(cmd())
	m = mm.(tuiModel)
	m.modelFilter = "my-model"
	mm, _ = m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = mm.(tuiModel)
	if m.state != tuiSetup || m.supRemote != "my-model" {
		t.Fatalf("state=%v model=%q, want the typed name back in setup", m.state, m.supRemote)
	}
}

// Esc в списке — это «назад»: правки окна настройки остаются на месте.
func TestSetupPickerEscapeKeepsEdits(t *testing.T) {
	srv := catalogServer(t, `{"data":[{"id":"qwen3:8b"}]}`)
	m := newSetupTui()
	m.supProvider = config.ProviderOllama
	m.supEndpoint = srv.URL
	m.supKey = "sk-typed"
	m.supIdx = supRowRemote

	mm, cmd := m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = mm.(tuiModel)
	mm, _ = m.Update(cmd())
	m = mm.(tuiModel)
	mm, _ = m.handleKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = mm.(tuiModel)
	if m.state != tuiSetup {
		t.Fatalf("state = %v, want setup", m.state)
	}
	if m.supKey != "sk-typed" || m.supEndpoint != srv.URL {
		t.Fatalf("edits lost: key=%q endpoint=%q", m.supKey, m.supEndpoint)
	}
}

// Локальный GGUF выбирается из файлов в папке моделей: путь набирать руками
// незачем, а его опечатка видна только на запуске.
func TestSetupPickerListsLocalModels(t *testing.T) {
	isolateModelDir(t)
	path := writeFakeModel(t, "tiny.gguf")
	m := newSetupTui()
	m.supProvider = config.ProviderLocal
	m.supIdx = supRowLocal

	mm, _ := m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = mm.(tuiModel)
	if m.state != tuiModelMenu || m.modelBusy {
		t.Fatalf("state=%v busy=%v, want a ready local list", m.state, m.modelBusy)
	}
	if len(m.modelItems) == 0 || m.modelItems[0].name != "tiny.gguf" || !m.modelItems[0].installed {
		t.Fatalf("items = %+v, want the downloaded model first", m.modelItems)
	}
	// После скачанного файла идут рекомендации: строка setup — это ещё и
	// способ поставить локальную модель, а не только выбрать готовую.
	if len(m.modelItems) < 2 || m.modelItems[1].installed || m.modelItems[1].info == nil {
		t.Fatalf("items = %+v, want download offers after the installed file", m.modelItems)
	}
	mm, _ = m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = mm.(tuiModel)
	if m.state != tuiSetup || m.supLocal != path {
		t.Fatalf("state=%v local=%q, want the picked file", m.state, m.supLocal)
	}
}

// Пустая папка моделей раньше была тупиком: выбрать нечего, а путь к
// несуществующему файлу setup не принимает. Теперь там лежит список того, что
// можно скачать, и Enter запускает загрузку.
func TestSetupLocalPickerOffersDownloadWhenEmpty(t *testing.T) {
	isolateModelDir(t)
	m := newSetupTui()
	m.supProvider = config.ProviderLocal
	m.supIdx = supRowLocal

	mm, _ := m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = mm.(tuiModel)
	if len(m.modelItems) == 0 {
		t.Fatal("an empty models directory must still offer models to download")
	}
	for _, it := range m.modelItems {
		if it.installed {
			t.Fatalf("item %q claims to be installed in an empty directory", it.name)
		}
		if it.info == nil {
			t.Fatalf("item %q has no download info, so Enter could not fetch it", it.name)
		}
	}
	rows, _ := m.menuRows()
	got := strings.Join(rows, "\n")
	if !strings.Contains(got, "downloads a missing file") {
		t.Fatalf("the list must say that Enter downloads:\n%s", got)
	}
	if !strings.Contains(got, "no .gguf downloaded yet") {
		t.Fatalf("an empty models directory must say so on screen:\n%s", got)
	}
}

// Enter на нескачанной строке запускает загрузку, а не подставляет путь к
// файлу, которого нет: setup обязан указывать на существующий .gguf.
func TestSetupLocalPickerDownloads(t *testing.T) {
	isolateModelDir(t)
	old := downloadModel
	t.Cleanup(func() { downloadModel = old })
	downloadModel = func(ctx context.Context, info model.ModelInfo, progress func(int, int)) (string, error) {
		progress(50, 100)
		progress(100, 100)
		path := model.New("").ModelPath(info.Name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(path, []byte("fake"), 0o644); err != nil {
			return "", err
		}
		return path, nil
	}

	m := newSetupTui()
	m.supProvider = config.ProviderLocal
	m.supIdx = supRowLocal
	mm, _ := m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = mm.(tuiModel)

	mm, _ = m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = mm.(tuiModel)
	if !m.modelBusy {
		t.Fatalf("state=%v busy=%v, want the download to start", m.state, m.modelBusy)
	}
	done := <-m.modelDoneCh
	if done.err != nil {
		t.Fatalf("download: %v", done.err)
	}
	mm, _ = m.Update(done)
	m = mm.(tuiModel)
	if m.state != tuiSetup {
		t.Fatalf("state = %v, want the setup window back", m.state)
	}
	if m.supLocal != done.path {
		t.Fatalf("local = %q, want the downloaded file %q", m.supLocal, done.path)
	}
	if !strings.Contains(m.supStatus, "apply") {
		t.Fatalf("status = %q, want a hint that apply switches the engine", m.supStatus)
	}
	if m.supStatusErr || m.supStatusWarn {
		t.Fatalf("status = %q, a finished download is neither an error nor a warning", m.supStatus)
	}
}

// Esc во время загрузки отменяет её и оставляет список открытым: иначе файл
// качался бы без прогресса, а окно закрылось бы с пустой строкой.
func TestSetupLocalPickerCancelKeepsList(t *testing.T) {
	isolateModelDir(t)
	old := downloadModel
	t.Cleanup(func() { downloadModel = old })
	downloadModel = func(ctx context.Context, info model.ModelInfo, progress func(int, int)) (string, error) {
		<-ctx.Done()
		return "", ctx.Err()
	}

	m := newSetupTui()
	m.supProvider = config.ProviderLocal
	m.supIdx = supRowLocal
	mm, _ := m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = mm.(tuiModel)
	mm, _ = m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = mm.(tuiModel)

	mm, _ = m.handleKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	m = mm.(tuiModel)
	if m.state != tuiModelMenu {
		t.Fatalf("state = %v, Esc during a download must not close the list", m.state)
	}
	if !strings.Contains(m.modelStatus, "cancel") {
		t.Fatalf("status = %q, want a cancelling note", m.modelStatus)
	}
	done := <-m.modelDoneCh
	mm, _ = m.Update(done)
	m = mm.(tuiModel)
	if m.state != tuiModelMenu || !strings.Contains(m.modelStatus, "cancelled") {
		t.Fatalf("state=%v status=%q, want the list with a cancelled note", m.state, m.modelStatus)
	}
}
