package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"charm.land/bubbletea/v2"
	"github.com/dedomorozoff/dmsh/internal/config"
	"github.com/dedomorozoff/dmsh/internal/llm"
	"github.com/dedomorozoff/dmsh/internal/model"
)

// modelMenuItem — одна строка меню моделей (Ctrl+O).
type modelMenuItem struct {
	name      string
	info      *model.ModelInfo // задан для рекомендуемых, ещё не скачанных
	installed bool
	isCurrent bool
	sizeBytes int64
	// remote отличает модели удалённого провайдера от локальных файлов: у
	// них нет размера на диске, и их не «загружают», а переключают.
	remote bool
	// note — необязательная подпись провайдера (владелец модели).
	note string
}

type modelProgMsg struct {
	pct int // -1 — неизвестный размер
}

type modelDoneMsg struct {
	path       string
	downloaded bool
	loaded     bool
	verified   bool     // проверка целостности завершена
	removed    bool     // модель удалена
	pruned     bool     // недокачанные .tmp удалены
	status     string   // текст результата проверки
	names      []string // удалённые .tmp
	err        error
}

// remoteModelsMsg — каталог моделей удалённого провайдера. Ошибка приходит
// тем же сообщением: список либо получен, либо нет.
type remoteModelsMsg struct {
	models []llm.RemoteModel
	err    error
}

// waitForModel прокачивает прогресс скачивания/загрузки до завершения.
func waitForModel(ch <-chan modelProgMsg, done <-chan modelDoneMsg) tea.Cmd {
	return func() tea.Msg {
		select {
		case p := <-ch:
			return p
		case d := <-done:
			return d
		}
	}
}

// openModelMenu открывает меню моделей. Удалённый провайдер показывает свой
// каталог, поэтому список приходится запрашивать: у Pollinations их сотни,
// и вбивать имя руками — не способ.
func (m tuiModel) openModelMenu() (tuiModel, tea.Cmd) {
	m.state = tuiModelMenu
	m.pickerSetup = false
	m.pickerLocal = false
	m.modelFilter = ""
	m.modelIdx = 0
	m.modelItems = nil

	if m.remoteMenu() {
		m.modelBusy = true
		m.modelProgress = -1
		m.modelStatus = "loading the model list from " + string(m.provider()) + "…"
		ctx, cancel := context.WithCancel(context.Background())
		m.modelCancel = cancel
		cfg := m.s.cfg
		provider := m.provider()
		// Каталог возвращается сообщением, а не кладётся в канал: bubbletea
		// доставляет в Update только возврат команды, а канал без читателя
		// оставлял меню висеть на «loading…» навсегда.
		return m, func() tea.Msg {
			models, err := llm.ListRemoteModels(llm.Params{
				Provider:      toLLMProvider(provider),
				RemoteModel:   cfg.RemoteModel,
				RemoteBaseURL: cfg.RemoteBaseURL,
				APIKey:        cfg.APIKey(),
				Proxy:         cfg.Proxy(),
			})
			if ctx.Err() != nil {
				err = context.Canceled
			}
			return remoteModelsMsg{models: models, err: err}
		}
	}

	m.modelItems = m.buildModelMenu()
	for i, it := range m.modelItems {
		if it.isCurrent {
			m.modelIdx = i
		}
	}
	return m, nil
}

// provider — провайдер, на котором реально работает сессия.
func (m tuiModel) provider() config.Provider {
	return currentProvider(m.s, m.rf.cfg.Provider)
}

// localModelPath — путь к локальной модели: та же цепочка, что в /model и в
// статусной строке.
func (m tuiModel) localModelPath() string {
	if m.s != nil && m.s.cfg.ModelPath != "" {
		return m.s.cfg.ModelPath
	}
	return m.rf.cfg.ModelPath
}

// remoteMenu сообщает, что меню должно показать каталог удалённого
// провайдера, а не локальные файлы. Правило то же, что в /model: auto с
// локальной моделью — это локальные файлы.
func (m tuiModel) remoteMenu() bool {
	if m.pickerSetup {
		return !m.pickerLocal
	}
	return showsRemoteProvider(m.provider(), m.localModelPath())
}

// pickerProvider — провайдер, чей каталог показывает setup. У auto удалённая
// сторона — Pollinations, у неё и спрашиваем список.
func (m tuiModel) pickerProvider() config.Provider {
	if m.supProvider == config.ProviderAuto {
		return config.ProviderPollinations
	}
	return m.supProvider
}

// openSetupPicker открывает список моделей для строки setup: у провайдера —
// его каталог, у локального GGUF — скачанные файлы. Раньше Enter на этой
// строке давал пустое поле, и имя модели приходилось знать наизусть.
func (m tuiModel) openSetupPicker(row int) (tuiModel, tea.Cmd) {
	m.pickerSetup = true
	m.pickerLocal = row == supRowLocal
	m.state = tuiModelMenu
	m.modelFilter = ""
	m.modelIdx = 0
	m.modelItems = nil
	m.modelStatus = ""
	m.modelProgress = -1
	m.modelBusy = false
	if m.modelCancel != nil {
		m.modelCancel()
		m.modelCancel = nil
	}

	if m.pickerLocal {
		m.modelItems = m.localPickerItems()
		for i, it := range m.modelItems {
			if it.isCurrent {
				m.modelIdx = i
			}
		}
		if len(m.modelItems) == 0 {
			m.modelStatus = colorGray + "no .gguf in the models directory and no recommendations to download — Esc goes back" + colorReset
		} else if !m.anyLocalInstalled() {
			// Пустая папка моделей — не тупик: ниже лежит список того, что
			// можно скачать, и Enter на строке запускает загрузку.
			m.modelStatus = colorGray + "no .gguf downloaded yet — Enter downloads the highlighted model" + colorReset
		}
		return m, nil
	}

	cfg := m.pickerConfig()
	provider := cfg.Provider
	m.modelBusy = true
	m.modelStatus = "loading the model list from " + string(provider) + "…"
	ctx, cancel := context.WithCancel(context.Background())
	m.modelCancel = cancel
	return m, func() tea.Msg {
		models, err := llm.ListRemoteModels(llm.Params{
			Provider:      toLLMProvider(provider),
			RemoteModel:   cfg.RemoteModel,
			RemoteBaseURL: cfg.RemoteBaseURL,
			APIKey:        cfg.APIKey(),
			Proxy:         cfg.Proxy(),
		})
		if ctx.Err() != nil {
			err = context.Canceled
		}
		return remoteModelsMsg{models: models, err: err}
	}
}

// pickerConfig — провайдер и адрес из строк setup, а не из сессии: список
// должен относиться к тому окну, которое пользователь видит.
func (m tuiModel) pickerConfig() config.Config {
	cfg := m.rf.cfg
	if m.s != nil {
		cfg = m.s.cfg
	}
	cfg.Provider = m.pickerProvider()
	cfg.RemoteBaseURL = m.supEndpoint
	cfg.RemoteModel = m.supRemote
	if m.supKey != "" {
		cfg.RemoteAPIKey = m.supKey
	}
	return cfg
}

// localPickerItems — локальные модели для строки setup: сначала скачанные
// файлы, затем рекомендованные, которых ещё нет на диске. Без второй половины
// пустая папка моделей оставляла единственный выход — набирать путь руками к
// файлу, которого нет.
func (m tuiModel) localPickerItems() []modelMenuItem {
	d := model.New("")
	infos, err := d.ListAllModels()
	if err != nil {
		infos = nil
	}
	cur := filepath.Base(firstNonEmpty(m.supLocal, m.localModelPath()))
	items := make([]modelMenuItem, 0, len(infos)+len(model.RecommendedModels))
	seen := make(map[string]bool, len(infos))
	for _, inf := range infos {
		var size int64 = -1
		if fi, err := os.Stat(d.ModelPath(inf.Name)); err == nil {
			size = fi.Size()
		}
		items = append(items, modelMenuItem{
			name:      inf.Name,
			installed: true,
			sizeBytes: size,
			isCurrent: inf.Name == cur,
		})
		seen[inf.Name] = true
	}
	for i := range model.RecommendedModels {
		rec := model.RecommendedModels[i]
		if seen[rec.Name] {
			continue
		}
		items = append(items, modelMenuItem{
			name:      rec.Name,
			info:      &model.RecommendedModels[i],
			sizeBytes: int64(rec.SizeMB) * 1024 * 1024,
			isCurrent: rec.Name == cur,
		})
	}
	return items
}

// anyLocalInstalled — в папке моделей есть хотя бы один .gguf. По нему
// отличается «список для выбора» от «список на скачивание».
func (m tuiModel) anyLocalInstalled() bool {
	for _, it := range m.modelItems {
		if it.installed && !it.remote {
			return true
		}
	}
	return false
}

// useSetupModel возвращает выбор в окно setup: движок пересобирает только
// apply, поэтому меняется одна строка.
func (m tuiModel) useSetupModel(name string) tuiModel {
	if m.pickerLocal {
		m.supLocal = model.New("").ModelPath(name)
	} else {
		m.supRemote = name
	}
	return m.backToSetup()
}

// backToSetup закрывает список и возвращает окно настройки с прежними
// правками: Esc в списке — это «назад», а не «выйти из настройки».
func (m tuiModel) backToSetup() tuiModel {
	if m.modelCancel != nil {
		m.modelCancel()
		m.modelCancel = nil
	}
	m.state = tuiSetup
	m.pickerSetup = false
	m.pickerLocal = false
	m.modelBusy = false
	m.modelProgress = -1
	m.modelStatus = ""
	m.modelFilter = ""
	m.modelItems = nil
	m.supEditing = false
	return m
}

// buildRemoteMenu превращает каталог провайдера в строки меню. Текущая
// модель помечается, чтобы её нельзя было выбрать случайно дважды.
func (m tuiModel) buildRemoteMenu(models []llm.RemoteModel) []modelMenuItem {
	cur := strings.TrimSpace(m.s.cfg.RemoteModel)
	items := make([]modelMenuItem, 0, len(models))
	for _, rm := range models {
		items = append(items, modelMenuItem{
			name:      rm.ID,
			note:      rm.Note,
			remote:    true,
			installed: true,
			isCurrent: rm.ID == cur,
		})
	}
	return items
}

// applyRemoteModelsMsg кладёт каталог в меню. Ошибка остаётся на экране, а
// не теряется: «сервер не запущен» и «нужен ключ» пользователю нужны.
func (m *tuiModel) applyRemoteModelsMsg(msg remoteModelsMsg) {
	m.modelBusy = false
	if m.modelCancel != nil {
		m.modelCancel()
		m.modelCancel = nil
	}
	m.modelProgress = -1
	if msg.err != nil {
		m.modelStatus = colorRed + msg.err.Error() + colorReset
		return
	}
	m.modelStatus = ""
	m.modelItems = m.buildRemoteMenu(msg.models)
	m.modelIdx = 0
	for i, it := range m.modelItems {
		if it.isCurrent {
			m.modelIdx = i
		}
	}
	if len(m.modelItems) == 0 {
		m.modelStatus = colorGray + "the provider reported no models" + colorReset
	}
}

// buildModelMenu собирает список: установленные .gguf из папки моделей, затем
// рекомендуемые, которые ещё не скачаны.
func (m tuiModel) buildModelMenu() []modelMenuItem {
	d := model.New("")
	items := make([]modelMenuItem, 0, len(model.RecommendedModels)+4)
	seen := make(map[string]bool, 8)

	if installed, err := d.ListAllModels(); err == nil {
		for _, inf := range installed {
			var size int64 = -1
			if fi, err := os.Stat(d.ModelPath(inf.Name)); err == nil {
				size = fi.Size()
			}
			items = append(items, modelMenuItem{name: inf.Name, installed: true, sizeBytes: size})
			seen[inf.Name] = true
		}
	}

	for i := range model.RecommendedModels {
		rec := model.RecommendedModels[i]
		if seen[rec.Name] {
			continue
		}
		items = append(items, modelMenuItem{
			name:      rec.Name,
			info:      &model.RecommendedModels[i],
			sizeBytes: int64(rec.SizeMB) * 1024 * 1024,
		})
	}

	cur := fmt.Sprint(m.s.cfg.ModelPath)
	if cur == "" {
		cur = m.rf.cfg.ModelPath
	}
	cur = filepath.Base(cur)
	for i := range items {
		items[i].isCurrent = items[i].name == cur
	}
	return items
}

// visibleModelItems — строки меню после фильтра. Фильтр обязателен:
// каталог Pollinations длинный, и искать его стрелками невозможно.
func (m tuiModel) visibleModelItems() []modelMenuItem {
	f := strings.ToLower(strings.TrimSpace(m.modelFilter))
	if f == "" {
		return m.modelItems
	}
	out := make([]modelMenuItem, 0, len(m.modelItems))
	for _, it := range m.modelItems {
		if strings.Contains(strings.ToLower(it.name), f) {
			out = append(out, it)
		}
	}
	return out
}

// modelItemNote собирает подпись справа от имени модели: у скачанного файла —
// размер и хеш из .sha256, у каталога — заметка провайдера, у рекомендации —
// примерный размер, нужная память и то, что файла ещё нет на диске.
func modelItemNote(it modelMenuItem) string {
	if it.remote {
		return it.note
	}
	if it.installed {
		size := humanSize(it.sizeBytes)
		hash := localModelHash(it.name)
		switch {
		case size != "" && hash != "":
			return size + ", " + hash
		case hash != "":
			return hash
		case size != "":
			return size
		}
		return "installed"
	}
	size := humanSize(it.sizeBytes)
	ram := ""
	if it.info != nil {
		if it.info.MinRAM > 0 {
			ram = fmt.Sprintf(", %d+ GB RAM", it.info.MinRAM)
		}
		if it.info.SizeMB > 0 {
			size = fmt.Sprintf("~%.1f GB", float64(it.info.SizeMB)/1024)
		}
	}
	if size == "" {
		return "not downloaded"
	}
	return size + ram + " — not downloaded"
}

// localModelHash читает sidecar рядом с моделью и возвращает короткую метку.
// Полную проверку содержимого делает verify (F5): здесь важна подсказка, а не
// чтение гигабайтов на каждый кадр.
func localModelHash(name string) string {
	path := model.New("").ModelPath(name)
	sum, err := model.ReadSHA256Sidecar(model.SHA256SidecarPath(path))
	if err != nil || sum == "" {
		return "no checksum"
	}
	if len(sum) > 12 {
		sum = sum[:12] + "…"
	}
	return "sha256:" + sum
}

// menuMaxVisible — сколько моделей помещается в меню. Список едет за
// выделением через scrollWindow: каталог провайдера длиннее экрана, и
// выбранная модель обязана быть видна.
const menuMaxVisible = 10

// menuWindow — полуинтервал показанных моделей. Считается отдельно от
// отрисовки, но теми же числами: по нему клик сопоставляет строку экрана с
// моделью.
func (m tuiModel) menuWindow() (start, end int) {
	return scrollWindow(m.modelIdx, len(m.visibleModelItems()), menuMaxVisible)
}

// menuRows — строки, показываемые вместо строки ввода, когда открыто меню.
// Второе значение — номер строки первого пункта в срезе. Каждая строка
// ровно одна, поэтому по этому номеру считаются и выделение, и попадание
// клика.
func (m tuiModel) menuRows() ([]string, int) {
	title := "model menu"
	source := "ctrl+o"
	switch {
	case m.pickerLocal:
		title, source = "local gguf", "setup"
	case m.pickerSetup:
		title, source = "models on "+string(m.pickerProvider()), "setup"
	}
	items := m.visibleModelItems()

	rows := make([]string, 0, len(items)+3)
	// Строки меню обрезаются по ширине, а не переносятся: перенос занял бы
	// две строки и сдвинул бы выделение с кликом на соседний пункт.
	rows = append(rows, fitWidth(fmt.Sprintf("%s=== %s%s%s (%s) ===%s",
		colorBold+colorCyan, title, colorReset, colorGray, source, colorReset), m.width))

	if m.modelFilter != "" {
		rows = append(rows, fitWidth(fmt.Sprintf("%sfilter:%s %s",
			colorGray, colorGreen, m.modelFilter)+colorReset, m.width))
	}
	first := len(rows)
	start, end := m.menuWindow()
	for i := start; i < end; i++ {
		it := items[i]
		marker, style := "  ", colorGray
		if i == m.modelIdx {
			marker, style = "> ", colorYellow+colorBold
		}
		cur := ""
		if it.isCurrent {
			cur = " (current)"
		}
		note := modelItemNote(it)
		line := fmt.Sprintf("%s%s%s%s", style, marker, it.name, colorReset)
		if tail := strings.TrimSpace(note + cur); tail != "" {
			line += " " + colorGray + tail + colorReset
		}
		rows = append(rows, fitWidth(line, m.width))
	}
	rows = append(rows, m.listFooter(start, end, len(items), menuMaxVisible)...)

	// Состояние списка печатается всегда, когда оно есть: ошибка каталога и
	// заметка «ещё ничего не скачано» бесполезны, если строка уходит в никуда.
	if !m.modelBusy && m.modelStatus != "" {
		rows = append(rows, fitWidth(m.modelStatus, m.width))
	}

	switch {
	case m.modelBusy:
		bar := progressBar(m.modelProgress)
		rows = append(rows, fitWidth(fmt.Sprintf("%s%s%s %s%s", colorGray, bar, colorReset, m.modelStatus, colorReset), m.width))
	case len(items) == 0:
		// Пустой список — это либо ошибка загрузки (она уже на экране),
		// либо честное «ничего не найдено», либо введённое вручную имя,
		// которого в каталоге нет.
		text := ""
		switch {
		case m.pickerSetup && !m.pickerLocal && strings.TrimSpace(m.modelFilter) != "":
			text = "Enter uses \"" + strings.TrimSpace(m.modelFilter) + "\" as the model name"
		case m.modelStatus == "":
			text = "nothing found"
		}
		if text != "" {
			rows = append(rows, fitWidth(fmt.Sprintf("%s%s%s", colorGray, text, colorReset), m.width))
		}
	default:
		action := "load/download"
		switch {
		case m.pickerSetup && m.pickerLocal:
			action = "use it (downloads a missing file)"
		case m.pickerSetup:
			action = "use it"
		case m.remoteMenu():
			action = "switch"
		}
		if m.pickerSetup {
			rows = append(rows, fitWidth(fmt.Sprintf(
				"%s↑/↓ pick, type to filter, %sEnter%s %s, %sEsc%s back to setup%s",
				colorGray, colorYellow, colorReset, action, colorYellow, colorReset, colorReset), m.width))
			break
		}
		hint := fmt.Sprintf("%s↑/↓ pick, type to filter, %sEnter%s %s, %sEsc%s close%s",
			colorGray, colorYellow, colorReset, action, colorYellow, colorReset, colorReset)
		if !m.remoteMenu() {
			hint = fmt.Sprintf("%s↑/↓ pick, type to filter, %sEnter%s %s, %sDel%s remove, %sF5%s verify, %sF6%s prune, %sEsc%s close%s",
				colorGray,
				colorYellow, colorReset, action,
				colorYellow, colorReset,
				colorYellow, colorReset,
				colorYellow, colorReset,
				colorYellow, colorReset, colorReset)
		}
		rows = append(rows, fitWidth(hint, m.width))
	}
	return rows, first
}

func progressBar(pct int) string {
	const total = 20
	filled := 0
	if pct > 0 {
		filled = pct * total / 100
	}
	if filled > total {
		filled = total
	}
	bar := strings.Repeat("█", filled) + strings.Repeat("░", total-filled)
	if pct < 0 {
		return bar + " …"
	}
	return bar + fmt.Sprintf(" %3d%%", pct)
}

func humanSize(b int64) string {
	if b <= 0 {
		return ""
	}
	const gb = 1024 * 1024 * 1024
	if b >= gb {
		return fmt.Sprintf("%.1f GB", float64(b)/gb)
	}
	return fmt.Sprintf("%.0f MB", float64(b)/(1024*1024))
}

// menuCmd продолжает получать прогресс, пока выполняется скачивание/загрузка.
func (m tuiModel) menuCmd() tea.Cmd {
	if m.modelBusy && m.modelCh != nil && m.modelDoneCh != nil {
		return waitForModel(m.modelCh, m.modelDoneCh)
	}
	return nil
}

// handleModelMenuKey обрабатывает клавиши в состоянии меню моделей.
// Печатные клавиши фильтруют список, а не закрывают окно: каталог
// провайдера длинный, и искать его иначе никак.
