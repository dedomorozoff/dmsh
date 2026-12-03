package cli

import (
	"fmt"
	"sort"
	"strings"

	"charm.land/bubbletea/v2"
	"github.com/dedomorozoff/dmsh/internal/tools"
)

// Окно плагинов — единственное место, где видно, что реально разрешено:
// allowlist в конфиге, найденные в PATH утилиты, состояние манифеста и
// capabilities. Модель видит только те инструменты, которые прошли проверку.

const (
	pluginsTitle      = "plugins"
	pluginsMaxVisible = 8
)

// pluginItems returns discovered plugins sorted by name for a stable window.
func (m tuiModel) pluginItems() []tools.Plugin {
	if m.s == nil || len(m.s.plugins) == 0 {
		return nil
	}
	items := make([]tools.Plugin, 0, len(m.s.plugins))
	for _, p := range m.s.plugins {
		items = append(items, p)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}

func (m tuiModel) openPluginsMenu() tuiModel {
	m.state = tuiPluginMenu
	m.pluginIdx = 0
	return m
}

func (m tuiModel) closePluginsMenu() tuiModel {
	m.state = tuiIdle
	m.pluginIdx = 0
	return m
}

// pluginsLayout — строки окна и раскладка для курсора и прокрутки.
type pluginsLayout struct {
	rows        []string
	items       []tools.Plugin
	start, end  int
	firstRowIdx int
}

func (m tuiModel) pluginsLayout() pluginsLayout {
	items := m.pluginItems()
	start, end := scrollWindow(m.pluginIdx, len(items), pluginsMaxVisible)

	rows := make([]string, 0, end-start+3)
	rows = append(rows, fitWidth(m.pluginsHeader(items), m.width))
	first := len(rows)
	if len(items) == 0 {
		rows = append(rows, fitWidth(colorGray+"no plugins discovered — set plugin_allowlist and put dmsh-<name> in PATH"+colorReset, m.width))
	}
	for i := start; i < end; i++ {
		p := items[i]
		marker, style := "  ", colorReset
		if i == m.pluginIdx {
			marker, style = "> ", colorYellow+colorBold
		}
		rows = append(rows, fitWidth(marker+m.pluginLine(p, style), m.width))
	}
	rows = append(rows, fitWidth(fmt.Sprintf("%s↑/↓ scroll · Esc close%s", colorGray, colorReset), m.width))
	return pluginsLayout{rows: rows, items: items, start: start, end: end, firstRowIdx: first}
}

func (m tuiModel) pluginsHeader(items []tools.Plugin) string {
	allowlist := ""
	if m.s != nil {
		allowlist = strings.Join(m.s.cfg.PluginAllowlist, ", ")
	}
	if allowlist == "" {
		return colorGray + "plugin_allowlist is empty: no plugins are enabled" + colorReset
	}
	advertised := 0
	for _, p := range items {
		if p.Advertised() {
			advertised++
		}
	}
	return fmt.Sprintf("%s%d discovered · %d advertised%s  %sallowlist: %s%s",
		colorCyan, len(items), advertised, colorReset, colorGray, allowlist, colorReset)
}

// pluginLine renders one plugin: tool name, manifest state, capabilities.
func (m tuiModel) pluginLine(p tools.Plugin, style string) string {
	line := fmt.Sprintf("%s%s%s  %s%s%s", style, tools.PluginToolName(p.Name), colorReset, colorGray, tools.PluginPrefix+p.Name, colorReset)
	switch {
	case p.ManifestErr != "":
		line += colorRed + "  manifest invalid: " + p.ManifestErr + colorReset
	case p.Manifest != nil:
		caps := strings.Join(p.Capabilities(), ",")
		if caps == "" {
			caps = "none"
		}
		line += fmt.Sprintf("  %smanifest ok · caps: %s%s", colorGray, caps, colorReset)
	default:
		line += colorGray + "  legacy args" + colorReset
	}
	return line
}

func (m tuiModel) pluginsModal() modalBox {
	l := m.pluginsLayout()
	cursorY := len(l.rows) - 1
	if l.end > l.start {
		cursorY = l.firstRowIdx + m.pluginIdx - l.start
	}
	return modalBox{title: pluginsTitle, rows: l.rows, cursorX: 2, cursorY: max(0, cursorY)}
}

func (m tuiModel) handlePluginsMenuKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	items := m.pluginItems()
	switch {
	case msg.Code == tea.KeyEscape || msg.Keystroke() == "ctrl+c" || msg.Code == tea.KeyEnter:
		return m.closePluginsMenu(), nil
	case msg.Code == tea.KeyUp || msg.Keystroke() == "ctrl+p":
		m.pluginMove(-1, len(items))
		return m, nil
	case msg.Code == tea.KeyDown || msg.Code == tea.KeyTab || msg.Keystroke() == "ctrl+n":
		m.pluginMove(1, len(items))
		return m, nil
	}
	return m, nil
}

func (m *tuiModel) pluginMove(dir, n int) {
	if n <= 0 {
		m.pluginIdx = 0
		return
	}
	m.pluginIdx = ((m.pluginIdx+dir)%n + n) % n
}
