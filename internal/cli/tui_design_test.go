package cli

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// The separator used to be a fixed 40 dashes no matter the terminal. It must
// follow the frame, including after a resize.
func TestRuleFollowsTerminalWidth(t *testing.T) {
	m := newTestTui()
	m.height = 10
	for _, width := range []int{40, 80, 120} {
		m.width = width
		m.content = ruleMark + "\n"
		rows := strings.Split(m.render(), "\n")
		got := 0
		for _, row := range rows {
			if w := displayWidth(strings.TrimSpace(ansi.Strip(row))); w > got && strings.Contains(row, "─") {
				got = w
			}
		}
		if got != min(width, 160)-1 {
			t.Fatalf("width=%d: rule is %d wide, want %d", width, got, min(width, 160)-1)
		}
	}
}

func TestWelcomeScreenOnEmptySession(t *testing.T) {
	m := newTestTui()
	m.width, m.height = 90, 24
	frame := ansi.Strip(m.render())
	if !strings.Contains(frame, "direct model shell") || !strings.Contains(frame, "Dry-run is on") {
		t.Fatalf("empty session must explain itself:\n%s", frame)
	}

	m.addLine("first request")
	if strings.Contains(ansi.Strip(m.render()), "direct model shell") {
		t.Fatal("welcome must disappear after the first line")
	}

	small := newTestTui()
	small.width, small.height = 40, 10
	if strings.Contains(ansi.Strip(small.render()), "direct model shell") {
		t.Fatal("a small terminal has no room for the welcome screen")
	}
}

// Hints are dropped as a whole when the terminal is narrow: truncating
// "Shift+…" mid-word was the visible bug.
func TestStatusHintsShrinkInsteadOfTruncating(t *testing.T) {
	m := newTestTui()
	m.height = 24
	m.content = "x\n"

	m.width = 140
	if line := ansi.Strip(m.statusLine()); !strings.Contains(line, "Shift+Tab") {
		t.Fatalf("wide status should keep all hints: %s", line)
	}

	m.width = 70
	line := ansi.Strip(m.statusLine())
	for _, want := range []string{statusDirLabel(), "mode:", "model:", m.proxyLabel()} {
		if !strings.Contains(line, want) {
			t.Fatalf("narrow status lost %q: %s", want, line)
		}
	}
	if strings.Contains(line, "Shift+Tab") && displayWidth(line) > 70 {
		t.Fatalf("status overflows after keeping hints: %s", line)
	}
}

func TestModeChipIsColouredByMode(t *testing.T) {
	m := newTestTui()
	m.modeLabel = "help"
	help := m.modeColor()
	m.modeLabel = "ai"
	ai := m.modeColor()
	m.modeLabel = "shell"
	shell := m.modeColor()
	if help == "" || ai == "" || shell == "" {
		t.Fatal("every mode needs its own chip colour")
	}
	if help == ai || ai == shell || help == shell {
		t.Fatalf("mode colours must differ: help=%q ai=%q shell=%q", help, ai, shell)
	}
}
