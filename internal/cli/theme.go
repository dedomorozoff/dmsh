package cli

import (
	"os"
	"strings"
)

// The TUI uses truecolor SGR codes with a plain fallback. NO_COLOR (any
// non-empty value), DMSH_PLAIN=1 or TERM=dumb turn styling off: the same
// transcript must stay readable in a pipe, a log file or a test diff.
//
// Palette: a muted dark-terminal set. Accent is used sparingly (brand, prompt
// glyph), the semantic colors (ok/warn/error) only carry state, and dim is
// reserved for metadata so the answer text keeps the highest contrast.
var (
	styleOn     = styleEnabled()
	colorReset  = paint("\x1b[0m")
	colorBold   = paint("\x1b[1m")
	colorCyan   = paint(fg(0x7D, 0xCF, 0xFF)) // agent text and commands
	colorGreen  = paint(fg(0x9E, 0xCE, 0x6A)) // success, ready-to-run
	colorYellow = paint(fg(0xE0, 0xAF, 0x68)) // warnings, questions
	colorRed    = paint(fg(0xF7, 0x76, 0x8E)) // errors, refusals
	colorGray   = paint(fg(0x6E, 0x76, 0x91)) // metadata, hints
	colorAccent = paint(fg(0x7A, 0xA2, 0xF7)) // brand: prompt glyph, labels
	colorUser   = paint(fg(0xBB, 0x9A, 0xF7)) // what the user typed
	colorRule   = paint(fg(0x3B, 0x42, 0x61)) // separators
	colorChipBg = paint(bg(0x2A, 0x2F, 0x45))
	colorChipFg = paint(fg(0xC0, 0xCA, 0xF5))
)

// styleEnabled reports whether ANSI styling may be emitted. It runs during
// package variable initialization, so every color above is final before the
// legacy aliases (reset, cyan, ...) copy it.
func styleEnabled() bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("DMSH_PLAIN") == "1" {
		return false
	}
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("TERM")), "dumb")
}

func paint(code string) string {
	if !styleOn {
		return ""
	}
	return code
}

func fg(r, g, b int) string { return sgr("38", r, g, b) }
func bg(r, g, b int) string { return sgr("48", r, g, b) }

func sgr(kind string, r, g, b int) string {
	return "\x1b[" + kind + ";2;" + itoa(r) + ";" + itoa(g) + ";" + itoa(b) + "m"
}

// itoa avoids pulling strconv into every formatting call in this file.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [3]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
