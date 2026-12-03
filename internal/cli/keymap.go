package cli

import (
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
)

// cyrillicToLatin переводит клавиши ЙЦУКЕН в латинские по физической позиции:
// Ctrl+З — это Ctrl+P, Alt+К — Alt+R, «н» — «y». Терминал без Kitty-протокола
// и без Windows BaseCode сообщает букву активной раскладки, и сырой keystroke
// тогда не совпадает с "ctrl+p": сочетание молча не срабатывает.
var cyrillicToLatin = map[rune]rune{
	'й': 'q', 'ц': 'w', 'у': 'e', 'к': 'r', 'е': 't', 'н': 'y', 'г': 'u',
	'ш': 'i', 'щ': 'o', 'з': 'p', 'х': '[', 'ъ': ']', 'ё': '`',
	'ф': 'a', 'ы': 's', 'в': 'd', 'а': 'f', 'п': 'g', 'р': 'h', 'о': 'j',
	'л': 'k', 'д': 'l', 'ж': ';', 'э': '\'',
	'я': 'z', 'ч': 'x', 'с': 'c', 'м': 'v', 'и': 'b', 'т': 'n', 'ь': 'm',
	'б': ',', 'ю': '.',
}

// layoutRune возвращает клавишу той же физической позиции на PC-101.
func layoutRune(r rune) rune {
	if r >= 'A' && r <= 'Z' {
		return r + ('a' - 'A')
	}
	if latin, ok := cyrillicToLatin[unicode.ToLower(r)]; ok {
		return latin
	}
	return r
}

// hotkey приводит нажатие к строке, в которой записаны сочетания интерфейса:
// базовая клавиша в раскладке PC-101, модификаторы в каноническом порядке.
// Shift отбрасывается: на нелатинской раскладке он меняет саму букву, а
// сочетаний с ним в интерфейсе нет — Shift+Tab и Shift+F3 разбираются по коду
// клавиши. Именованные клавиши ("enter", "esc", "f1") не трогаются: маппинг
// касается только однобуквенных клавиш.
func hotkey(msg tea.KeyPressMsg) string {
	parts := strings.Split(strings.ToLower(msg.Keystroke()), "+")
	base := parts[len(parts)-1]
	if rs := []rune(base); len(rs) == 1 {
		base = string(layoutRune(rs[0]))
	}
	mods := make([]string, 0, len(parts)-1)
	for _, mod := range parts[:len(parts)-1] {
		if mod != "shift" {
			mods = append(mods, mod)
		}
	}
	if len(mods) == 0 {
		return base
	}
	return strings.Join(mods, "+") + "+" + base
}
