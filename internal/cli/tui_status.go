package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/dedomorozoff/dmsh/internal/config"
	"github.com/dedomorozoff/dmsh/internal/llm"
)

// statusDirLabel — текущая папка в квадратных скобках в начале статусной
// строки. Это же и текст, по которому кликают мышью: отдельная копия пути в
// обработчике клика рано или поздно разошлась бы с нарисованной.
func statusDirLabel() string {
	wd, _ := os.Getwd()
	return "[" + shortPath(wd) + "]"
}

// statusSegments собирает статусную строку из кусочков, у каждого которых
// есть действие клика. Отрисовка и попадание клика идут по одному списку:
// иначе кнопка и её границы рано или поздно разъедутся.
func (m tuiModel) statusSegments() (left, right []statusSegment) {
	return m.leftSegments(), m.hintSegments()
}

// leftSegments — состояние сессии: каталог, режим, модель, прокси и ключ.
// Кликабельные подписи не содержат отступов и значков: прямоугольник клика
// обязан совпадать с текстом, иначе мышь уедет на соседнюю подпись.
func (m tuiModel) leftSegments() []statusSegment {
	segs := []statusSegment{
		{text: colorGray + statusDirLabel() + colorReset, act: clickOpenDir},
		{text: "  "},
		{text: m.modeColor() + "mode:" + m.modeLabel + colorReset, act: clickOpenModeMenu},
		{text: "  "},
		{text: colorGray + "model:" + colorReset + colorChipFg + m.modelLabel() + colorReset, act: clickOpenModelMenu},
		{text: "  "},
		{text: m.proxyDot()},
		{text: colorGray + m.proxyLabel() + colorReset, act: clickOpenSettings},
	}
	// Ключ показывается только когда его не хватает: постоянная подпись «set»
	// занимала бы место в строке, которая и без того теряет подсказки на узком
	// терминале, а «адрес без ключа ответит 401» нужно видеть до запроса.
	if m.missingKey() {
		segs = append(segs, statusSegment{text: "  "}, m.keySegment())
	}
	return segs
}

// needsAPIKey сообщает, что провайдер умеет пользоваться ключом: у Ollama его
// не принимают, локальному GGUF он не нужен вовсе. Обязательным он при этом
// не становится — см. keyRequired.
func needsAPIKey(p config.Provider) bool {
	return p == config.ProviderPollinations
}

// missingKey — провайдер сессии не сможет аутентифицироваться. Смотрится
// конфиг сессии, а не окно setup: строка состояния говорит о следующем
// запросе, а не о несохранённой правке.
func (m tuiModel) missingKey() bool {
	cfg := m.rf.cfg
	if m.s != nil {
		cfg = m.s.cfg
	}
	return keyRequired(cfg, currentProvider(m.s, m.rf.cfg.Provider))
}

// keyRequired — провайдер ответит только с ключом. У Pollinations ключ
// необязателен: без него запрос уходит на анонимный endpoint. «Не хватает»
// значит только одно: адрес задан руками на хост, который ключ требует, и
// тогда запрос упадёт с 401.
func keyRequired(cfg config.Config, provider config.Provider) bool {
	if !needsAPIKey(provider) || cfg.APIKey() != "" {
		return false
	}
	base := strings.TrimSpace(cfg.RemoteBaseURL)
	return base != "" && base != llm.AnonymousPollinationsBaseURL
}

// keySegment — «key:none» рядом с proxy:off: заданный вручную адрес без ключа
// получит 401, и это видно до ошибки, а не после неё. Клик открывает setup —
// там же, где ключ и задаётся.
func (m tuiModel) keySegment() statusSegment {
	return statusSegment{text: colorGray + "key:" + colorReset + colorRed + "none" + colorReset, act: clickOpenSetup}
}

// startupNotice переносит предупреждение о провайдере в транскрипт. В stderr
// оно печатается до входа в alt screen и первым же кадром стирается — то есть
// до этой строки пользователь не видел его вовсе.
func (m tuiModel) startupNotice() []string {
	if m.s == nil || strings.TrimSpace(m.s.notice) == "" {
		return nil
	}
	lines := []string{colorYellow + "[dmsh] " + redactOutput(m.s.cfg, m.s.notice) + colorReset}
	if m.missingKey() {
		lines = append(lines, colorYellow+"       fix: Ctrl+P → setup — provider, model and api key in one place"+colorReset)
	}
	return lines
}

// modeColor matches the chip text to the mode, so the current state is
// readable without parsing the word.
func (m tuiModel) modeColor() string {
	switch config.Mode(m.modeLabel) {
	case config.ModeHelp:
		return colorYellow
	case config.ModeShell:
		return colorGreen
	default:
		return colorAccent
	}
}

// proxyDot adds a coloured dot before the proxy:on|off label: the label says
// what happens, the dot says it at a glance. The dot is its own segment, so
// the clickable label stays exactly "proxy:on|off".
func (m tuiModel) proxyDot() string {
	if m.sessionProxy().Enabled() {
		return colorYellow + "●" + colorReset + " "
	}
	return colorGray + "●" + colorReset + " "
}

// hintSegments returns the keyboard hints. A narrow terminal drops the least
// useful ones first instead of truncating a word in the middle.
func (m tuiModel) hintSegments() []statusSegment {
	full := []statusSegment{
		{text: colorAccent + "F1" + colorReset},
		{text: colorGray + " help" + colorReset, act: clickShowHelp},
		{text: "   "},
		{text: colorAccent + "Ctrl+P" + colorReset},
		{text: colorGray + " palette" + colorReset, act: clickOpenPalette},
		{text: "   "},
		{text: colorAccent + "Shift+Tab" + colorReset},
		{text: colorGray + " mode" + colorReset, act: clickCycleMode},
	}
	if m.width <= 0 {
		return full
	}
	left := m.leftSegments()
	if segmentsWidth(left)+segmentsWidth(full)+1 <= m.width {
		return full
	}
	short := full[:5]
	if segmentsWidth(left)+segmentsWidth(short)+1 <= m.width {
		return short
	}
	return nil
}

// statusLine собирает строку целиком: слева состояние, справа подсказки, между
// ними — пустое место до края терминала.
func (m tuiModel) statusLine() string {
	left, right := m.statusSegments()
	ls, rs := segmentsWidth(left), segmentsWidth(right)
	pad := m.width - ls - rs
	sep := " "
	if pad >= 1 {
		sep = strings.Repeat(" ", pad)
	}
	return segmentsText(left) + sep + segmentsText(right)
}

func (m tuiModel) statusline() string {
	return fitWidth(m.statusLine(), m.width)
}

// proxyLabel показывает, пойдёт ли ближайший сетевой запрос через прокси.
// Молчаливое «прокси есть» обнаруживается уже по отказу соединения, а по
// строке состояния — сразу.
func (m tuiModel) proxyLabel() string {
	if m.sessionProxy().Enabled() {
		return "proxy:on"
	}
	return "proxy:off"
}

// modelLabel показывает удалённую модель с именем провайдера, а для
// локального GGUF — имя файла. Пустая строка на старте — это "none".
func (m tuiModel) modelLabel() string {
	provider := currentProvider(m.s, m.rf.cfg.Provider)
	if showsRemoteProvider(provider, m.localModelPath()) {
		model := ""
		if m.s != nil {
			model = m.s.cfg.RemoteModel
		}
		return string(provider) + ":" + firstNonEmpty(model, config.DefaultModelFor(provider))
	}
	return shortModelName(m.localModelPath())
}

func shortModelName(p string) string {
	if p == "" {
		return "none"
	}
	base := p
	if i := strings.LastIndexAny(base, "/\\"); i >= 0 {
		base = base[i+1:]
	}
	if len(base) > 24 {
		base = "…" + base[len(base)-23:]
	}
	return base
}

func (m tuiModel) buildPrompt() string {
	if m.state == tuiFind {
		return m.findPrompt()
	}
	cwd, _ := os.Getwd()
	short := shortPath(cwd)
	return fmt.Sprintf("%s%s%s %s❯%s ", colorGray, short, colorReset, colorAccent, colorReset)
}

// welcomeRows — стартовый экран: пустой терминал ничего не объясняет, а
// первый запрос — самый дорогой. Показываем, что делает dmsh, что сейчас
// включён dry-run и три примера. Маленький экран обходится без него.
func (m tuiModel) welcomeRows() []string {
	if m.content != "" || m.state != tuiIdle || m.width < 56 || m.height < 14 {
		return nil
	}
	rows := []string{
		"  " + colorAccent + colorBold + "dmsh" + colorReset + colorGray + "  ·  direct model shell" + colorReset,
		"  " + ruleRow(min(m.width-4, 64)),
		"",
		"  " + colorChipFg + "Ask in plain language — dmsh shows the command first." + colorReset,
		"  " + colorGray + "Dry-run is on: nothing runs until you allow it." + colorReset,
		"",
		"  " + colorAccent + "❯" + colorReset + colorGray + "  list the largest files here" + colorReset,
		"  " + colorAccent + "❯" + colorReset + colorGray + "  explain what ./scripts/build.sh does" + colorReset,
		"  " + colorAccent + "❯" + colorReset + colorGray + "  /help  — keys, modes and commands" + colorReset,
	}
	return rows
}
