package cli

import (
	"testing"

	"charm.land/bubbletea/v2"
)

// Сочетание не должно зависеть от раскладки: Ctrl+З — та же клавиша, что
// Ctrl+P, Alt+К — что Alt+R. Терминалы без Kitty-протокола и без Windows
// BaseCode присылают букву раскладки, а не позицию клавиши.
func TestHotkeyMapsLayout(t *testing.T) {
	cases := []struct {
		name string
		msg  tea.KeyPressMsg
		want string
	}{
		{"ctrl+p on US", tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl}, "ctrl+p"},
		{"ctrl+з on ЙЦУКЕН", tea.KeyPressMsg{Code: 'з', Mod: tea.ModCtrl}, "ctrl+p"},
		{"ctrl+З uppercase", tea.KeyPressMsg{Code: 'З', Mod: tea.ModCtrl | tea.ModShift}, "ctrl+p"},
		{"ctrl+о is ctrl+o not shift", tea.KeyPressMsg{Code: 'о', Mod: tea.ModCtrl}, "ctrl+j"},
		{"ctrl+щ on ЙЦУКЕН", tea.KeyPressMsg{Code: 'щ', Mod: tea.ModCtrl}, "ctrl+o"},
		{"alt+к on ЙЦУКЕН", tea.KeyPressMsg{Code: 'к', Mod: tea.ModAlt}, "alt+r"},
		{"plain н is y", tea.KeyPressMsg{Code: 'н'}, "y"},
		{"plain Н with shift is y", tea.KeyPressMsg{Text: "Н", Code: 'Н', Mod: tea.ModShift}, "y"},
		{"named enter", tea.KeyPressMsg{Code: tea.KeyEnter}, "enter"},
		{"named esc", tea.KeyPressMsg{Code: tea.KeyEscape}, "esc"},
		{"f1 stays a name", tea.KeyPressMsg{Code: tea.KeyF1}, "f1"},
		{"space stays a name", tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}, "space"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := hotkey(c.msg); got != c.want {
				t.Fatalf("hotkey(%q) = %q, want %q", c.msg.Keystroke(), got, c.want)
			}
		})
	}
}

// Окно подтверждения отвечает на «н»/«т» так же, как на y/n: иначе на русской
// раскладке y просто не набрать.
func TestConfirmAcceptsCyrillicLetters(t *testing.T) {
	t.Run("н runs", func(t *testing.T) {
		got := press(confirmTui(t), tea.KeyPressMsg{Text: "н", Code: 'н'})
		if !got.running {
			t.Error("н must run the command, like y")
		}
	})
	t.Run("т cancels", func(t *testing.T) {
		got := press(confirmTui(t), tea.KeyPressMsg{Text: "т", Code: 'т'})
		if got.running || got.state == tuiConfirming {
			t.Error("т must cancel, like n")
		}
	})
}

// Палитра открывается с любой раскладки: подсказка в статусной строке не
// оговаривает язык ввода.
func TestPaletteOpensOnCyrillicCtrlP(t *testing.T) {
	m := newTestTui()
	m.width, m.height = 80, 20
	if got := press(m, tea.KeyPressMsg{Code: 'з', Mod: tea.ModCtrl}); got.state != tuiPalette {
		t.Fatalf("state = %v, want the palette on Ctrl+З", got.state)
	}
}

// Кнопки панели действий обещают Alt+R/E/S, а в русской раскладке это
// Alt+К/У/Ы: физическая клавиша та же, значит и действие то же.
func TestActionBarKeysWorkOnCyrillicLayout(t *testing.T) {
	m := doneCmdTui(t, "ls -la")
	m.s.lastInput = "show me the files"
	got := press(m, tea.KeyPressMsg{Code: 'к', Mod: tea.ModAlt})
	if got.actionCmd != "" {
		t.Error("Alt+К must run retry and retire the panel")
	}
}

// Терминал получает управляющий байт, а не букву: Ctrl+С в русской раскладке
// должен прервать процесс в оболочке, а не вставить «с».
func TestTerminalCtrlCyrillicSendsControlByte(t *testing.T) {
	if got := terminalKeyBytes(tea.KeyPressMsg{Code: 'с', Mod: tea.ModCtrl}); len(got) != 1 || got[0] != 0x03 {
		t.Fatalf("Ctrl+С sent %v, want 0x03", got)
	}
	if got := terminalKeyBytes(tea.KeyPressMsg{Code: 'ф', Mod: tea.ModCtrl}); len(got) != 1 || got[0] != 0x01 {
		t.Fatalf("Ctrl+Ф sent %v, want 0x01", got)
	}
}
